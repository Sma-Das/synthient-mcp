package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type LegacyIPInput struct {
	IP string `json:"ip"`
}

type LegacyIPsInput struct {
	IPs []string `json:"ips"`
}

type LegacyIPsOutput struct {
	Results   []IPOutput `json:"results"`
	Total     int        `json:"total,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
}

// registerLegacyTools adds the v0.1 tool names that the scope permits. Their
// handlers return a nil result so the SDK serializes the structured output
// as JSON text, matching the v0.1 wire format that legacy clients parse.
// Each alias belongs to its canonical tool's toolset, so every canonical
// name a description mentions is registered too.
func registerLegacyTools(server *mcp.Server, client API, scope surface) {
	if scope.account() {
		mcp.AddTool(server, tool("synthient_account", "Get Synthient account (legacy)",
			"Legacy v0.1 alias of get_account that returns the same compact account data as JSON text. Prefer get_account.",
			hintsRead, emptyInputSchema()),
			func(ctx context.Context, _ *mcp.CallToolRequest, _ EmptyInput) (*mcp.CallToolResult, AccountOutput, error) {
				account, err := client.Account(ctx)
				if err != nil {
					return nil, AccountOutput{}, err
				}
				output := toAccountOutput(account)
				if err := fitAccount(&output); err != nil {
					return nil, AccountOutput{}, err
				}
				return nil, output, nil
			})
	}
	if !scope.lookup() {
		return
	}

	mcp.AddTool(server, tool("synthient_lookup_ip", "Look up one IP (legacy)",
		"Legacy v0.1 single-address alias that returns JSON text. Metered like lookup_ip: consumes lookup credits. Prefer lookup_ip with an ips array.",
		hintsMetered, ipInputSchema()),
		func(ctx context.Context, _ *mcp.CallToolRequest, input LegacyIPInput) (*mcp.CallToolResult, IPOutput, error) {
			values, err := lookupIPs(ctx, client, []string{input.IP})
			if err != nil {
				return nil, IPOutput{}, err
			}
			output := toIPOutput(values[0])
			if err := fitIP(&output, maxToolOutputBytes); err != nil {
				return nil, IPOutput{}, err
			}
			return nil, output, nil
		})

	mcp.AddTool(server, tool("synthient_lookup_ips", "Look up multiple IPs (legacy)",
		"Legacy v0.1 batch alias that returns results as JSON text. Metered like lookup_ip: consumes lookup credits. Prefer lookup_ip.",
		hintsMetered, ipsInputSchema()),
		func(ctx context.Context, _ *mcp.CallToolRequest, input LegacyIPsInput) (*mcp.CallToolResult, LegacyIPsOutput, error) {
			// v0.1 always used the batch endpoint, even for one address.
			ips, err := normalizeIPs(input.IPs)
			if err != nil {
				return nil, LegacyIPsOutput{}, err
			}
			values, err := client.LookupIPs(ctx, ips)
			if err != nil {
				return nil, LegacyIPsOutput{}, err
			}
			results, total, truncated, err := toIPOutputs(values, maxToolOutputBytes)
			if err != nil {
				return nil, LegacyIPsOutput{}, err
			}
			return nil, LegacyIPsOutput{Results: results, Total: total, Truncated: truncated}, nil
		})

	mcp.AddTool(server, tool("synthient_lookup_domain", "Look up a domain (legacy)",
		"Legacy v0.1 alias of lookup_domain that returns JSON text. Metered: consumes lookup credits. Prefer lookup_domain.",
		hintsMetered, domainInputSchema()),
		func(ctx context.Context, _ *mcp.CallToolRequest, input DomainInput) (*mcp.CallToolResult, DomainOutput, error) {
			output, _, err := lookupDomain(ctx, client, input.Domain)
			if err != nil {
				return nil, DomainOutput{}, err
			}
			return nil, output, nil
		})
}
