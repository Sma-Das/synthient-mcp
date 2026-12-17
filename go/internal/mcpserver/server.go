package mcpserver

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	synthientsdk "github.com/synthient/go-synthient/v2"

	"github.com/Sma-Das/synthient-mcp/go/internal/buildinfo"
)

type EmptyInput struct{}

type IPLookupInput struct {
	IPs []string `json:"ips"`
}

type DomainInput struct {
	Domain string `json:"domain"`
}

type API interface {
	Account(context.Context) (synthientsdk.Account, error)
	LookupIP(context.Context, string) (synthientsdk.IP, error)
	LookupIPs(context.Context, []string) ([]synthientsdk.IP, error)
	LookupDomain(context.Context, string) (synthientsdk.Domain, error)
	FeedSnapshots(context.Context, string, int, string) (synthientsdk.FeedSnapshotsPage, error)
	FeedSnapshotMeta(context.Context, string, []string) (synthientsdk.FeedSnapshotMeta, error)
	SampleStream(context.Context, string, int, int, map[string]string) ([]map[string]any, bool, error)
	GRPCSchema(context.Context, []string) (synthientsdk.GRPCSchemaResult, error)
}

// Options configures which tools a server exposes and how they behave.
type Options struct {
	// LegacyToolNames also registers the v0.1 tool aliases.
	LegacyToolNames bool
	// SampleTimeout caps sample_stream's timeout_seconds; zero means 15 s.
	SampleTimeout time.Duration
	// ReadOnly hides tools that are not read-only, such as metered lookups.
	ReadOnly bool
	// Toolsets limits the exposed toolsets: nil exposes all of them and a
	// non-nil empty slice exposes none.
	Toolsets []Toolset
	// AllowedFeedScopes limits feed tools to streams whose required scope is
	// listed: nil allows every stream and a non-nil empty slice allows none.
	AllowedFeedScopes []string
}

const (
	toolGetAccount          = "get_account"
	toolLookupIP            = "lookup_ip"
	toolLookupDomain        = "lookup_domain"
	toolListFeedStreams     = "list_feed_streams"
	toolListFeedSnapshots   = "list_feed_snapshots"
	toolGetFeedSnapshotMeta = "get_feed_snapshot_meta"
	toolSampleStream        = "sample_stream"
	toolGetGRPCSchema       = "get_grpc_schema"

	maxLookupIPs = 1000
)

// New builds an MCP server exposing the tools that options permit. Its
// instructions describe only those tools.
func New(client API, schemaCache *mcp.SchemaCache, optionValues ...Options) *mcp.Server {
	var options Options
	if len(optionValues) > 0 {
		options = optionValues[0]
	}
	scope := newSurface(options)
	server := mcp.NewServer(
		&mcp.Implementation{
			Name:    "synthient-mcp-go",
			Title:   "Synthient Intelligence",
			Version: buildinfo.Version,
		},
		&mcp.ServerOptions{
			Instructions: scope.instructions(),
			Capabilities: &mcp.ServerCapabilities{},
			SchemaCache:  schemaCache,
		},
	)

	if scope.account() {
		registerAccountTool(server, client)
	}
	if scope.lookup() {
		registerLookupTools(server, client)
	}
	if scope.feeds() {
		registerFeedTools(server, client, scope)
	}
	if scope.grpc() {
		registerGRPCTool(server, client)
	}
	if options.LegacyToolNames {
		registerLegacyTools(server, client, scope)
	}
	return server
}

func registerAccountTool(server *mcp.Server, client API) {
	mcp.AddTool(server, tool(toolGetAccount, "Get Synthient account",
		"Get the caller's Synthient account: identity, organization, granted API scopes, remaining lookup credits, and quota reset time. Free: does not consume lookup credits.",
		hintsRead, emptyInputSchema()),
		func(ctx context.Context, _ *mcp.CallToolRequest, _ EmptyInput) (*mcp.CallToolResult, AccountOutput, error) {
			value, err := client.Account(ctx)
			if err != nil {
				return nil, AccountOutput{}, err
			}
			output := toAccountOutput(value)
			if err := fitAccount(&output); err != nil {
				return nil, AccountOutput{}, err
			}
			return successResult(accountSummary(value)), output, nil
		})
}

func registerLookupTools(server *mcp.Server, client API) {
	mcp.AddTool(server, tool(toolLookupIP, "Look up IP intelligence",
		"Enrich IPv4/IPv6 addresses with network, location, risk score, behavior, and proxy or VPN provider intelligence. Metered: consumes lookup credits; batches bill at a discount. Use lookup_domain for domains.",
		hintsMetered, ipsInputSchema()),
		func(ctx context.Context, _ *mcp.CallToolRequest, input IPLookupInput) (*mcp.CallToolResult, IPLookupOutput, error) {
			values, err := lookupIPs(ctx, client, input.IPs)
			if err != nil {
				return nil, IPLookupOutput{}, err
			}
			ips, total, truncated, err := toIPOutputs(values, maxToolOutputBytes)
			if err != nil {
				return nil, IPLookupOutput{}, err
			}
			summary := ipSummary(values)
			if truncated {
				summary += fmt.Sprintf(" Output truncated to %d of %d addresses to fit 64 KiB; look up the rest in smaller batches.", len(ips), total)
			}
			return successResult(summary), IPLookupOutput{IPs: ips, Total: total, Truncated: truncated}, nil
		})

	mcp.AddTool(server, tool(toolLookupDomain, "Look up domain intelligence",
		"Get Helios honeypot activity for one domain: event and unique-IP counts, top ASN, subdomains, ports, countries, hourly series, and recent events. Metered: consumes lookup credits. Use lookup_ip for addresses.",
		hintsMetered, domainInputSchema()),
		func(ctx context.Context, _ *mcp.CallToolRequest, input DomainInput) (*mcp.CallToolResult, DomainOutput, error) {
			output, value, err := lookupDomain(ctx, client, input.Domain)
			if err != nil {
				return nil, DomainOutput{}, err
			}
			return successResult(domainSummary(value)), output, nil
		})
}

// lookupIPs validates and normalizes addresses, then looks them up with
// the single-address endpoint when there is one and the batch otherwise.
func lookupIPs(ctx context.Context, client API, raw []string) ([]synthientsdk.IP, error) {
	ips, err := normalizeIPs(raw)
	if err != nil {
		return nil, err
	}
	if len(ips) == 1 {
		value, err := client.LookupIP(ctx, ips[0])
		if err != nil {
			return nil, err
		}
		return []synthientsdk.IP{value}, nil
	}
	return client.LookupIPs(ctx, ips)
}

func normalizeIPs(raw []string) ([]string, error) {
	if len(raw) < 1 || len(raw) > maxLookupIPs {
		return nil, fmt.Errorf("ips must contain between 1 and %d entries", maxLookupIPs)
	}
	ips := make([]string, len(raw))
	for index, item := range raw {
		ip, err := normalizeIP(item)
		if err != nil {
			return nil, fmt.Errorf("ips[%d]: %w", index, err)
		}
		ips[index] = ip
	}
	return ips, nil
}

func lookupDomain(ctx context.Context, client API, raw string) (DomainOutput, synthientsdk.Domain, error) {
	domain, err := normalizeDomain(raw)
	if err != nil {
		return DomainOutput{}, synthientsdk.Domain{}, err
	}
	value, err := client.LookupDomain(ctx, domain)
	if err != nil {
		return DomainOutput{}, synthientsdk.Domain{}, err
	}
	output := toDomainOutput(value)
	if err := fitDomain(&output); err != nil {
		return DomainOutput{}, synthientsdk.Domain{}, err
	}
	return output, value, nil
}

// toolHints holds a tool's behavior annotations. Every tool states all four
// hints explicitly; none of them deletes or overwrites anything, so
// destructiveHint is always false.
type toolHints struct {
	readOnly   bool
	idempotent bool
	openWorld  bool
}

var (
	// hintsRead marks free reads from the Synthient API.
	hintsRead = toolHints{readOnly: true, idempotent: true, openWorld: true}
	// hintsLocal marks reads served from the server's static catalog.
	hintsLocal = toolHints{readOnly: true, idempotent: true, openWorld: false}
	// hintsMetered marks lookups that consume account credit on each call:
	// not read-only or idempotent, but not destructive either.
	hintsMetered = toolHints{readOnly: false, idempotent: false, openWorld: true}
)

func tool(name, title, description string, hints toolHints, inputSchema *jsonschema.Schema) *mcp.Tool {
	destructive, openWorld := false, hints.openWorld
	return &mcp.Tool{
		Name:        name,
		Title:       title,
		Description: description,
		InputSchema: inputSchema,
		Annotations: &mcp.ToolAnnotations{
			ReadOnlyHint:    hints.readOnly,
			DestructiveHint: &destructive,
			IdempotentHint:  hints.idempotent,
			OpenWorldHint:   &openWorld,
		},
	}
}

func accountSummary(account synthientsdk.Account) string {
	identity := strings.TrimSpace(strings.Join([]string{account.FirstName, account.LastName}, " "))
	if identity == "" {
		identity = account.Email
	}
	organization := account.Organization.Name
	if organization == "" {
		organization = "no organization"
	}
	return fmt.Sprintf("Synthient account %s (%s): %d lookup credits remain; quota resets in %d seconds.", identity, organization, account.LookupQuota.Credits, account.LookupQuota.ResetsIn)
}

func ipSummary(ips []synthientsdk.IP) string {
	if len(ips) != 1 {
		return fmt.Sprintf("Retrieved Synthient intelligence for %d IP addresses.", len(ips))
	}
	ip := ips[0]
	return fmt.Sprintf("%s: risk score %d, ASN %d, country %s.", ip.IP, ip.Intelligence.RiskScore, ip.Network.Asn, fallback(ip.Location.Country, "unknown"))
}

func domainSummary(domain synthientsdk.Domain) string {
	return fmt.Sprintf("%s: status %s, %d events in the last 24 hours, %d unique IPs in the last 24 hours.", domain.Domain, fallback(domain.Status, "unknown"), domain.Stats.Events24H, domain.UniqueIPs.Value24H)
}

func fallback(value, replacement string) string {
	if strings.TrimSpace(value) == "" {
		return replacement
	}
	return value
}

func successResult(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}

func normalizeIP(value string) (string, error) {
	value = strings.TrimSpace(value)
	address, err := netip.ParseAddr(value)
	if err != nil || address.Zone() != "" {
		return "", fmt.Errorf("ip must contain an IPv4 or IPv6 address")
	}
	return address.Unmap().String(), nil
}

func normalizeDomain(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.TrimSuffix(value, ".")
	if value == "" || len(value) > 253 {
		return "", fmt.Errorf("domain must contain an ASCII or punycode domain name up to 253 characters")
	}
	for _, label := range strings.Split(value, ".") {
		if len(label) < 1 || len(label) > 63 || !asciiLetterOrDigit(label[0]) || !asciiLetterOrDigit(label[len(label)-1]) {
			return "", fmt.Errorf("domain must contain valid DNS labels")
		}
		for index := 1; index < len(label)-1; index++ {
			if !asciiLetterOrDigit(label[index]) && label[index] != '-' {
				return "", fmt.Errorf("domain must contain valid DNS labels")
			}
		}
	}
	return value, nil
}

func asciiLetterOrDigit(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9'
}
