package mcpserver

import (
	"fmt"
	"slices"
	"strings"
)

// Toolset names a group of tools that can be enabled or hidden together.
type Toolset string

const (
	ToolsetAccount Toolset = "account"
	ToolsetLookup  Toolset = "lookup"
	ToolsetFeeds   Toolset = "feeds"
	ToolsetGRPC    Toolset = "grpc"
)

// AllToolsets lists every toolset in canonical order.
var AllToolsets = []Toolset{ToolsetAccount, ToolsetLookup, ToolsetFeeds, ToolsetGRPC}

// OAuth scopes that narrow the tool surface for a caller.
const (
	OAuthScopeRead    = "synthient:read"
	OAuthScopeAccount = "synthient:account"
	OAuthScopeLookup  = "synthient:lookup"
	OAuthScopeFeeds   = "synthient:feeds"
	OAuthScopeGRPC    = "synthient:grpc"
)

// SupportedOAuthScopes returns the Synthient OAuth scopes that narrow tools.
func SupportedOAuthScopes() []string {
	return []string{OAuthScopeRead, OAuthScopeAccount, OAuthScopeLookup, OAuthScopeFeeds, OAuthScopeGRPC}
}

// SupportedFeedScopes returns the Synthient API scope each feed stream
// requires, in catalog order.
func SupportedFeedScopes() []string {
	scopes := make([]string, len(feedStreams))
	for index, stream := range feedStreams {
		scopes[index] = stream.RequiredScope
	}
	return scopes
}

// ParseToolsets parses a comma-separated toolset list such as
// "account,feeds". Names are trimmed, case-insensitive and deduplicated in
// input order.
func ParseToolsets(raw string) ([]Toolset, error) {
	valid := joinToolsets(AllToolsets)
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("toolsets must not be empty; valid toolsets: %s", valid)
	}
	var toolsets []Toolset
	for _, part := range strings.Split(raw, ",") {
		name := Toolset(strings.ToLower(strings.TrimSpace(part)))
		if name == "" {
			return nil, fmt.Errorf("toolsets must not contain empty entries; valid toolsets: %s", valid)
		}
		if !slices.Contains(AllToolsets, name) {
			return nil, fmt.Errorf("unknown toolset %q; valid toolsets: %s", name, valid)
		}
		if !slices.Contains(toolsets, name) {
			toolsets = append(toolsets, name)
		}
	}
	return toolsets, nil
}

// NarrowToolsets intersects base with filter. A nil slice means
// unrestricted (all toolsets) and a non-nil empty slice means none, so the
// result is never wider than either argument. It returns nil only when both
// arguments are nil.
func NarrowToolsets(base, filter []Toolset) []Toolset {
	switch {
	case base == nil && filter == nil:
		return nil
	case base == nil:
		return dedupe(filter)
	case filter == nil:
		return dedupe(base)
	}
	narrowed := []Toolset{}
	for _, toolset := range base {
		if slices.Contains(filter, toolset) && !slices.Contains(narrowed, toolset) {
			narrowed = append(narrowed, toolset)
		}
	}
	return narrowed
}

// ParseFeedScopes parses a comma-separated list of Synthient feed scopes
// such as "PROXY_FEEDS,HONEYPOT_DNS_FEED". Scopes are case-insensitive,
// returned in uppercase and deduplicated in input order.
func ParseFeedScopes(raw string) ([]string, error) {
	valid := strings.Join(SupportedFeedScopes(), ", ")
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("feed scopes must not be empty; valid feed scopes: %s", valid)
	}
	var scopes []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("feed scopes must not contain empty entries; valid feed scopes: %s", valid)
		}
		scope, ok := canonicalFeedScope(part)
		if !ok {
			return nil, fmt.Errorf("unknown feed scope %q; valid feed scopes: %s", part, valid)
		}
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	return scopes, nil
}

// NarrowFeedScopes intersects two feed scope lists with the same nil
// semantics as NarrowToolsets: nil is unrestricted, non-nil empty is none.
func NarrowFeedScopes(base, filter []string) []string {
	switch {
	case base == nil && filter == nil:
		return nil
	case base == nil:
		return canonicalFeedScopes(filter)
	case filter == nil:
		return canonicalFeedScopes(base)
	}
	allowed := canonicalFeedScopes(filter)
	narrowed := []string{}
	for _, scope := range canonicalFeedScopes(base) {
		if slices.Contains(allowed, scope) {
			narrowed = append(narrowed, scope)
		}
	}
	return narrowed
}

// ScopeFromOAuthScopes derives a caller's tool surface from OAuth scopes.
//
// Recognized scopes are synthient:{account,lookup,feeds,grpc,read}, their
// mcp:tools:* equivalents, and individual Synthient feed scopes such as
// PROXY_FEEDS, which grant the feeds toolset for those streams only.
// synthient:read grants account, feeds and grpc and makes the caller
// read-only unless lookup is granted too.
//
// When no recognized scope is present it returns (nil, false, nil), so
// tokens that carry only coarse scopes keep the server defaults. Otherwise
// it returns the exact union of the grants: non-nil toolsets, and feed
// scopes that are nil only when every feed is granted.
func ScopeFromOAuthScopes(scopes []string) (toolsets []Toolset, readOnly bool, feedScopes []string) {
	granted := map[Toolset]bool{}
	var read, lookup, allFeeds bool
	specificFeeds := []string{}
	for _, raw := range scopes {
		scope := strings.ToLower(strings.TrimSpace(raw))
		switch scope {
		case OAuthScopeAccount, "mcp:tools:account":
			granted[ToolsetAccount] = true
		case OAuthScopeLookup, "mcp:tools:lookup":
			granted[ToolsetLookup] = true
			lookup = true
		case OAuthScopeFeeds, "mcp:tools:feeds":
			granted[ToolsetFeeds] = true
			allFeeds = true
		case OAuthScopeGRPC, "mcp:tools:grpc":
			granted[ToolsetGRPC] = true
		case OAuthScopeRead, "mcp:tools:read":
			granted[ToolsetAccount], granted[ToolsetFeeds], granted[ToolsetGRPC] = true, true, true
			read, allFeeds = true, true
		default:
			if feedScope, ok := canonicalFeedScope(scope); ok {
				granted[ToolsetFeeds] = true
				if !slices.Contains(specificFeeds, feedScope) {
					specificFeeds = append(specificFeeds, feedScope)
				}
			}
		}
	}
	if len(granted) == 0 {
		return nil, false, nil
	}
	toolsets = []Toolset{}
	for _, toolset := range AllToolsets {
		if granted[toolset] {
			toolsets = append(toolsets, toolset)
		}
	}
	if allFeeds {
		specificFeeds = nil
	}
	return toolsets, read && !lookup, specificFeeds
}

func canonicalFeedScope(value string) (string, bool) {
	for _, stream := range feedStreams {
		if strings.EqualFold(strings.TrimSpace(value), stream.RequiredScope) {
			return stream.RequiredScope, true
		}
	}
	return "", false
}

// canonicalFeedScopes uppercases and deduplicates known scopes, dropping
// unknown ones; the result is non-nil.
func canonicalFeedScopes(values []string) []string {
	scopes := []string{}
	for _, value := range values {
		if scope, ok := canonicalFeedScope(value); ok && !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

func dedupe(toolsets []Toolset) []Toolset {
	result := make([]Toolset, 0, len(toolsets))
	for _, toolset := range toolsets {
		if !slices.Contains(result, toolset) {
			result = append(result, toolset)
		}
	}
	return result
}

func joinToolsets(toolsets []Toolset) string {
	names := make([]string, len(toolsets))
	for index, toolset := range toolsets {
		names[index] = string(toolset)
	}
	return strings.Join(names, ", ")
}

// streamSet is a bitmask over feedStreams indexes.
type streamSet uint8

func init() {
	if len(feedStreams) > 8 {
		panic("mcpserver: streamSet holds at most 8 feed streams")
	}
}

// allowedStreams returns the streams permitted by feed scopes, where nil
// permits every stream.
func allowedStreams(feedScopes []string) streamSet {
	var set streamSet
	for index, stream := range feedStreams {
		if feedScopes == nil || slices.ContainsFunc(feedScopes, func(scope string) bool {
			return strings.EqualFold(strings.TrimSpace(scope), stream.RequiredScope)
		}) {
			set |= 1 << index
		}
	}
	return set
}

func (set streamSet) has(index int) bool { return set&(1<<index) != 0 }

func (set streamSet) live() streamSet {
	var live streamSet
	for index, stream := range feedStreams {
		if set.has(index) && stream.Live {
			live |= 1 << index
		}
	}
	return live
}

func (set streamSet) streams() []FeedStream {
	var streams []FeedStream
	for index, stream := range feedStreams {
		if set.has(index) {
			streams = append(streams, stream)
		}
	}
	return streams
}

func (set streamSet) names() []string {
	var names []string
	for index, stream := range feedStreams {
		if set.has(index) {
			names = append(names, stream.Name)
		}
	}
	return names
}

func (set streamSet) contains(name string) bool {
	for index, stream := range feedStreams {
		if stream.Name == name {
			return set.has(index)
		}
	}
	return false
}

// surface records which tools a server exposes for its options.
type surface struct {
	toolsets    []Toolset
	readOnly    bool
	streams     streamSet
	sampleLimit int
}

func newSurface(options Options) surface {
	return surface{
		toolsets:    options.Toolsets,
		readOnly:    options.ReadOnly,
		streams:     allowedStreams(options.AllowedFeedScopes),
		sampleLimit: effectiveSampleTimeout(options.SampleTimeout),
	}
}

func (s surface) toolsetEnabled(toolset Toolset) bool {
	return s.toolsets == nil || slices.Contains(s.toolsets, toolset)
}

func (s surface) account() bool { return s.toolsetEnabled(ToolsetAccount) }
func (s surface) lookup() bool  { return s.toolsetEnabled(ToolsetLookup) && !s.readOnly }
func (s surface) feeds() bool   { return s.toolsetEnabled(ToolsetFeeds) && s.streams != 0 }
func (s surface) sample() bool  { return s.feeds() && s.streams.live() != 0 }
func (s surface) grpc() bool    { return s.toolsetEnabled(ToolsetGRPC) }

// canonicalTools lists the canonical tool names the surface exposes.
func (s surface) canonicalTools() []string {
	var names []string
	if s.account() {
		names = append(names, toolGetAccount)
	}
	if s.lookup() {
		names = append(names, toolLookupIP, toolLookupDomain)
	}
	if s.feeds() {
		names = append(names, toolListFeedStreams, toolListFeedSnapshots, toolGetFeedSnapshotMeta)
	}
	if s.sample() {
		names = append(names, toolSampleStream)
	}
	if s.grpc() {
		names = append(names, toolGetGRPCSchema)
	}
	return names
}

// instructionClauses describes each canonical tool without naming any other
// tool, so instructions mention only what the caller can use.
var instructionClauses = map[string]string{
	toolGetAccount:          "get_account shows the caller's account, organization, granted API scopes, and quota.",
	toolLookupIP:            "lookup_ip enriches IPv4 and IPv6 addresses with network, location, and risk intelligence.",
	toolLookupDomain:        "lookup_domain reports Helios honeypot activity for a domain.",
	toolListFeedStreams:     "list_feed_streams lists the feed streams available to this caller.",
	toolListFeedSnapshots:   "list_feed_snapshots pages through a stream's daily and hourly Parquet snapshots.",
	toolGetFeedSnapshotMeta: "get_feed_snapshot_meta returns one snapshot's checksum, size, row count, and schema.",
	toolSampleStream:        "sample_stream collects a small, time-bounded sample of real-time events.",
	toolGetGRPCSchema:       "get_grpc_schema summarizes Synthient's protobuf services through gRPC reflection.",
}

// instructions builds server instructions from the exposed canonical tools.
func (s surface) instructions() string {
	tools := s.canonicalTools()
	if len(tools) == 0 {
		return "No tools are enabled for the current scope and filters."
	}
	parts := []string{"Synthient threat-intelligence tools."}
	for _, name := range tools {
		parts = append(parts, instructionClauses[name])
	}
	if s.lookup() {
		parts = append(parts, "Lookups are metered: each successful lookup consumes lookup credits.")
	}
	parts = append(parts, "Results omit empty fields and are capped at 64 KiB; truncated: true marks trimmed output.")
	return strings.Join(parts, " ")
}
