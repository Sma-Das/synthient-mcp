package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	synthientsdk "github.com/synthient/go-synthient/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	defaultSnapshotLimit = 100
	maxSnapshotLimit     = 500
	maxCursorLength      = 2048
	defaultSampleCount   = 10
	maxSampleCount       = 50
	maxSampleFilters     = 10
	defaultSampleTimeout = 10
	// defaultMaxSampleTimeout caps timeout_seconds when Options.SampleTimeout
	// is unset; maxSampleTimeoutLimit bounds any configured cap.
	defaultMaxSampleTimeout = 15
	maxSampleTimeoutLimit   = 30
	maxSchemaFiles          = 1000
	maxSchemaServices       = 500
	maxSchemaMethods        = 5000
)

// FeedStream describes a Synthient feed. Aliases are accepted for backwards
// compatibility by normalizeFeedStream; tool schemas list canonical names.
type FeedStream struct {
	Name          string
	Aliases       []string
	Description   string
	RequiredScope string
	Live          bool
}

var feedStreams = []FeedStream{
	{Name: "proxies", Aliases: []string{"proxy"}, Description: "Proxy IP observations across residential, datacenter, and mobile networks.", RequiredScope: "PROXY_FEEDS", Live: true},
	{Name: "anonymizers", Aliases: []string{"anonymizer"}, Description: "VPN, Tor, private relay, and other anonymizer ranges.", RequiredScope: "ANONYMIZERS_FEED", Live: true},
	{Name: "torrents", Aliases: []string{"torrent"}, Description: "DHT and tracker peer sightings with metadata and observed peers.", RequiredScope: "TORRENTS_FEED", Live: true},
	{Name: "honeypot_http", Aliases: []string{"helios_http", "http"}, Description: "HTTP request captures from Helios honeypot sensors.", RequiredScope: "HONEYPOT_HTTP_FEED", Live: true},
	{Name: "honeypot_https", Aliases: []string{"helios_https", "https", "tls"}, Description: "TLS ClientHello captures from Helios honeypot sensors.", RequiredScope: "HONEYPOT_HTTPS_FEED", Live: true},
	{Name: "honeypot_dns", Aliases: []string{"helios_dns", "dns"}, Description: "DNS resolution observations from Helios honeypot tunnels.", RequiredScope: "HONEYPOT_DNS_FEED", Live: false},
	{Name: "honeypot_adb", Aliases: []string{"helios_adb", "adb"}, Description: "Android Debug Bridge shell commands captured by Helios sensors.", RequiredScope: "HONEYPOT_ADB_FEED", Live: false},
}

type FeedStreamItem struct {
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	RequiredScope string `json:"required_scope"`
	Live          bool   `json:"live"`
}

type ListFeedStreamsOutput struct {
	Streams []FeedStreamItem `json:"streams"`
}

type ListFeedSnapshotsInput struct {
	Stream string `json:"stream"`
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

type FeedSnapshotMetaInput struct {
	Stream string `json:"stream"`
	Date   string `json:"date"`
}

type SampleStreamInput struct {
	Stream         string            `json:"stream"`
	Count          int               `json:"count,omitempty"`
	TimeoutSeconds int               `json:"timeout_seconds,omitempty"`
	Filters        map[string]string `json:"filters,omitempty"`
}

type SampleStreamOutput struct {
	Stream    string           `json:"stream"`
	Count     int              `json:"count"`
	Events    []map[string]any `json:"events,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
}

type GRPCSchemaInput struct {
	Symbols           []string `json:"symbols,omitempty"`
	IncludeDescriptor bool     `json:"include_descriptor,omitempty"`
}

type GRPCFile struct {
	Name    string `json:"name"`
	Package string `json:"package,omitempty"`
}

type GRPCMethod struct {
	Name   string `json:"name"`
	Input  string `json:"input"`
	Output string `json:"output"`
}

type GRPCService struct {
	Name    string       `json:"name"`
	Methods []GRPCMethod `json:"methods,omitempty"`
}

type GRPCSchemaOutput struct {
	Endpoint       string        `json:"endpoint,omitempty"`
	Symbols        []string      `json:"symbols,omitempty"`
	Files          []GRPCFile    `json:"files,omitempty"`
	Services       []GRPCService `json:"services,omitempty"`
	DescriptorJSON string        `json:"descriptor_json,omitempty"`
}

// effectiveSampleTimeout converts the configured sample timeout to the
// timeout_seconds cap, between 1 and maxSampleTimeoutLimit.
func effectiveSampleTimeout(configured time.Duration) int {
	if configured <= 0 {
		return defaultMaxSampleTimeout
	}
	return min(max(int(configured/time.Second), 1), maxSampleTimeoutLimit)
}

func registerFeedTools(server *mcp.Server, client API, scope surface) {
	streams := scope.streams
	mcp.AddTool(server, tool(toolListFeedStreams, "List Synthient feeds",
		"List the feed streams this caller may use, with descriptions, required Synthient API scopes, and whether each supports live sampling. Served from a local catalog without a network call.",
		hintsLocal, emptyInputSchema()),
		func(context.Context, *mcp.CallToolRequest, EmptyInput) (*mcp.CallToolResult, ListFeedStreamsOutput, error) {
			output := ListFeedStreamsOutput{Streams: []FeedStreamItem{}}
			for _, stream := range streams.streams() {
				output.Streams = append(output.Streams, FeedStreamItem{Name: stream.Name, Description: stream.Description, RequiredScope: stream.RequiredScope, Live: stream.Live})
			}
			return successResult(fmt.Sprintf("%d feed streams are available; %d support live sampling.", len(output.Streams), len(streams.live().streams()))), output, nil
		})

	mcp.AddTool(server, tool(toolListFeedSnapshots, "List feed snapshots",
		"List a feed stream's daily and hourly Parquet snapshots, newest first, 100 per page by default; pass next_cursor to page. Use get_feed_snapshot_meta for one snapshot's schema and checksum.",
		hintsRead, feedInputSchema(feedSchemaSnapshots, streams, 0)),
		func(ctx context.Context, _ *mcp.CallToolRequest, input ListFeedSnapshotsInput) (*mcp.CallToolResult, FeedSnapshotsOutput, error) {
			stream, err := resolveFeedStream(input.Stream, streams, false)
			if err != nil {
				return nil, FeedSnapshotsOutput{}, err
			}
			limit := input.Limit
			if limit == 0 {
				limit = defaultSnapshotLimit
			}
			if limit < 1 || limit > maxSnapshotLimit {
				return nil, FeedSnapshotsOutput{}, fmt.Errorf("limit must be between 1 and %d", maxSnapshotLimit)
			}
			if len(input.Cursor) > maxCursorLength {
				return nil, FeedSnapshotsOutput{}, fmt.Errorf("cursor must not exceed %d characters", maxCursorLength)
			}
			page, err := client.FeedSnapshots(ctx, stream.Name, limit, input.Cursor)
			if err != nil {
				return nil, FeedSnapshotsOutput{}, err
			}
			output := toFeedSnapshotsOutput(page, stream.Name)
			if err := fitFeedSnapshots(&output); err != nil {
				return nil, FeedSnapshotsOutput{}, err
			}
			summary := fmt.Sprintf("Found %d %s snapshots; next cursor present: %t.", len(page.Feeds), stream.Name, page.NextCursor != "")
			if output.Truncated {
				summary += fmt.Sprintf(" Output truncated to %d snapshots to fit 64 KiB; repeat with limit %d to page without gaps.", len(output.Feeds), max(len(output.Feeds), 1))
			}
			return successResult(summary), output, nil
		})

	mcp.AddTool(server, tool(toolGetFeedSnapshotMeta, "Get feed snapshot metadata",
		"Get one Parquet snapshot's checksum, byte size, row count, column schema, and canonical time. date \"latest\" selects the newest hourly snapshot; use list_feed_snapshots to find other dates.",
		hintsRead, feedInputSchema(feedSchemaMeta, streams, 0)),
		func(ctx context.Context, _ *mcp.CallToolRequest, input FeedSnapshotMetaInput) (*mcp.CallToolResult, FeedSnapshotMetaOutput, error) {
			stream, err := resolveFeedStream(input.Stream, streams, false)
			if err != nil {
				return nil, FeedSnapshotMetaOutput{}, err
			}
			segments, err := snapshotSegments(input.Date)
			if err != nil {
				return nil, FeedSnapshotMetaOutput{}, err
			}
			meta, err := client.FeedSnapshotMeta(ctx, stream.Name, segments)
			if err != nil {
				return nil, FeedSnapshotMetaOutput{}, err
			}
			output := toFeedSnapshotMetaOutput(meta, stream.Name)
			if err := fitFeedSnapshotMeta(&output); err != nil {
				return nil, FeedSnapshotMetaOutput{}, err
			}
			summary := fmt.Sprintf("%s snapshot %s: %d rows, %d bytes, checksum %s.", stream.Name, fallback(meta.ID, "unknown"), meta.Rows, meta.Size, fallback(meta.Checksum, "unknown"))
			if output.Truncated {
				summary += " Schema fields truncated to fit 64 KiB."
			}
			return successResult(summary), output, nil
		})

	if !scope.sample() {
		return
	}
	live := streams.live()
	maximumTimeout := scope.sampleLimit
	mcp.AddTool(server, tool(toolSampleStream, "Sample a live feed",
		"Collect a small, time-bounded sample of real-time events from a live feed, optionally filtered by exact field values. Defaults to 10 events within 10 s. Use list_feed_snapshots for historical data.",
		hintsRead, feedInputSchema(feedSchemaSample, live, maximumTimeout)),
		func(ctx context.Context, _ *mcp.CallToolRequest, input SampleStreamInput) (*mcp.CallToolResult, SampleStreamOutput, error) {
			stream, err := resolveFeedStream(input.Stream, live, true)
			if err != nil {
				return nil, SampleStreamOutput{}, err
			}
			count := input.Count
			if count == 0 {
				count = defaultSampleCount
			}
			if count < 1 || count > maxSampleCount {
				return nil, SampleStreamOutput{}, fmt.Errorf("count must be between 1 and %d", maxSampleCount)
			}
			timeout := input.TimeoutSeconds
			if timeout == 0 {
				timeout = min(defaultSampleTimeout, maximumTimeout)
			}
			if timeout < 1 || timeout > maximumTimeout {
				return nil, SampleStreamOutput{}, fmt.Errorf("timeout_seconds must be between 1 and %d", maximumTimeout)
			}
			if err := validateFilters(input.Filters); err != nil {
				return nil, SampleStreamOutput{}, err
			}
			sampleCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
			defer cancel()
			events, truncated, err := client.SampleStream(sampleCtx, stream.Name, count, maxToolOutputBytes-sampleEnvelopeBytes, input.Filters)
			if err != nil {
				return nil, SampleStreamOutput{}, err
			}
			output := SampleStreamOutput{Stream: stream.Name, Events: compactEvents(events), Truncated: truncated}
			output.Count = len(output.Events)
			if err := fitSample(&output); err != nil {
				return nil, SampleStreamOutput{}, err
			}
			return successResult(fmt.Sprintf("Collected %d matching %s events; truncated: %t.", output.Count, stream.Name, output.Truncated)), output, nil
		})
}

func registerGRPCTool(server *mcp.Server, client API) {
	mcp.AddTool(server, tool(toolGetGRPCSchema, "Inspect Synthient gRPC schema",
		"Summarize Synthient's protobuf services and methods through TLS gRPC reflection. Omit symbols to list every exposed service; set include_descriptor only when you need the full descriptor JSON.",
		hintsRead, grpcInputSchema()),
		func(ctx context.Context, _ *mcp.CallToolRequest, input GRPCSchemaInput) (*mcp.CallToolResult, GRPCSchemaOutput, error) {
			if err := validateSymbols(input.Symbols); err != nil {
				return nil, GRPCSchemaOutput{}, err
			}
			schemaCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			result, err := client.GRPCSchema(schemaCtx, input.Symbols)
			if err != nil {
				return nil, GRPCSchemaOutput{}, safeGRPCError(err)
			}
			output, err := grpcSchemaOutput(result, input.IncludeDescriptor)
			if err != nil {
				return nil, GRPCSchemaOutput{}, err
			}
			return successResult(fmt.Sprintf("Synthient gRPC reflection returned %d services across %d files.", len(output.Services), len(output.Files))), output, nil
		})
}

// resolveFeedStream normalizes a stream name and checks it against the
// streams this server exposes. The input schema already restricts the name;
// this check keeps the handler safe on its own.
func resolveFeedStream(value string, allowed streamSet, requireLive bool) (FeedStream, error) {
	stream, err := normalizeFeedStream(value, requireLive)
	if err != nil {
		return FeedStream{}, err
	}
	if !allowed.contains(stream.Name) {
		return FeedStream{}, fmt.Errorf("feed stream %q is not available for the current scope", stream.Name)
	}
	return stream, nil
}

func normalizeFeedStream(value string, requireLive bool) (FeedStream, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, stream := range feedStreams {
		if value == stream.Name || contains(stream.Aliases, value) {
			if requireLive && !stream.Live {
				return FeedStream{}, fmt.Errorf("stream %q supports snapshots but not live sampling", stream.Name)
			}
			return stream, nil
		}
	}
	return FeedStream{}, fmt.Errorf("unknown feed stream %q", value)
}

func snapshotSegments(value string) ([]string, error) {
	value = strings.TrimSpace(value)
	if value == "latest" {
		return []string{"latest"}, nil
	}
	date, hour, hasHour := strings.Cut(value, "/")
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return nil, fmt.Errorf("date must be latest, YYYY-MM-DD, or YYYY-MM-DD/HH")
	}
	if !hasHour {
		return []string{date}, nil
	}
	parsedHour, err := strconv.Atoi(hour)
	if err != nil || parsedHour < 0 || parsedHour > 23 || strconv.Itoa(parsedHour) != hour {
		return nil, fmt.Errorf("snapshot hour must be an integer from 0 to 23 without padding")
	}
	return []string{date, hour}, nil
}

func validateFilters(filters map[string]string) error {
	if len(filters) > 10 {
		return fmt.Errorf("filters must contain at most 10 entries")
	}
	for key, value := range filters {
		if key == "" || len(key) > 128 || len(value) > 256 {
			return fmt.Errorf("filter names must be 1-128 characters and values at most 256 characters")
		}
		for _, r := range key {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
				return fmt.Errorf("filter name %q contains unsupported characters", key)
			}
		}
	}
	return nil
}

func validateSymbols(symbols []string) error {
	if len(symbols) > 25 {
		return fmt.Errorf("symbols must contain at most 25 entries")
	}
	for index, symbol := range symbols {
		if symbol == "" || len(symbol) > 256 || strings.HasPrefix(symbol, ".") || strings.HasSuffix(symbol, ".") {
			return fmt.Errorf("symbols[%d] must be a fully-qualified protobuf name up to 256 characters", index)
		}
		for _, r := range symbol {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.') {
				return fmt.Errorf("symbols[%d] contains unsupported characters", index)
			}
		}
	}
	return nil
}

func grpcSchemaOutput(result synthientsdk.GRPCSchemaResult, includeDescriptor bool) (GRPCSchemaOutput, error) {
	if result.DescriptorSet == nil {
		return GRPCSchemaOutput{}, fmt.Errorf("synthient gRPC reflection returned no descriptor set")
	}
	files := result.DescriptorSet.GetFile()
	if len(files) > maxSchemaFiles {
		return GRPCSchemaOutput{}, fmt.Errorf("schema contains %d files, above the %d-file limit; request specific symbols", len(files), maxSchemaFiles)
	}
	services, err := summarizeServices(result.DescriptorSet)
	if err != nil {
		return GRPCSchemaOutput{}, err
	}
	output := GRPCSchemaOutput{Endpoint: result.Endpoint, Symbols: nonEmptyStrings(result.Symbols), Services: services}
	for _, file := range files {
		output.Files = append(output.Files, GRPCFile{Name: file.GetName(), Package: file.GetPackage()})
	}
	// Names and reflected symbols have no individual caps, so bound the
	// serialized summary as a whole.
	if summary, err := json.Marshal(output); err != nil {
		return GRPCSchemaOutput{}, fmt.Errorf("encode schema summary: %w", err)
	} else if len(summary) > maxToolOutputBytes {
		return GRPCSchemaOutput{}, fmt.Errorf("schema summary exceeds the 64 KiB tool output limit; request specific symbols")
	}
	if includeDescriptor {
		descriptor, err := protojson.Marshal(result.DescriptorSet)
		if err != nil {
			return GRPCSchemaOutput{}, fmt.Errorf("encode descriptor set: %w", err)
		}
		output.DescriptorJSON = string(descriptor)
		if len(descriptor) > maxToolOutputBytes || jsonSize(output) > maxToolOutputBytes {
			return GRPCSchemaOutput{}, fmt.Errorf("descriptor JSON exceeds the 64 KiB tool output limit; request specific symbols or omit include_descriptor")
		}
	}
	return output, nil
}

// safeGRPCError maps reflection failures to messages that never echo upstream
// status text, which is not guaranteed to be free of request details.
func safeGRPCError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("synthient gRPC reflection timed out")
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("synthient gRPC reflection was canceled")
	}
	if code := status.Code(err); code != codes.Unknown {
		return fmt.Errorf("synthient gRPC reflection failed: %s", code)
	}
	return fmt.Errorf("synthient gRPC reflection failed")
}

// summarizeServices lists services and methods, failing as soon as the
// service or method budget is exceeded rather than after building it all.
func summarizeServices(set *descriptorpb.FileDescriptorSet) ([]GRPCService, error) {
	errTooLarge := fmt.Errorf("schema exceeds the %d-service or %d-method summary limit; request specific symbols", maxSchemaServices, maxSchemaMethods)
	services := []GRPCService{}
	methods := 0
	for _, file := range set.GetFile() {
		for _, service := range file.GetService() {
			if len(services) >= maxSchemaServices {
				return nil, errTooLarge
			}
			methods += len(service.GetMethod())
			if methods > maxSchemaMethods {
				return nil, errTooLarge
			}
			name := service.GetName()
			if file.GetPackage() != "" {
				name = file.GetPackage() + "." + name
			}
			summary := GRPCService{Name: name, Methods: make([]GRPCMethod, 0, len(service.GetMethod()))}
			for _, method := range service.GetMethod() {
				summary.Methods = append(summary.Methods, GRPCMethod{Name: method.GetName(), Input: strings.TrimPrefix(method.GetInputType(), "."), Output: strings.TrimPrefix(method.GetOutputType(), ".")})
			}
			services = append(services, summary)
		}
	}
	sort.Slice(services, func(i, j int) bool { return services[i].Name < services[j].Name })
	return services, nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
