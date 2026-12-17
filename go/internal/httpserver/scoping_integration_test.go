package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Sma-Das/synthient-mcp/go/internal/config"
	"github.com/Sma-Das/synthient-mcp/go/internal/mcpserver"
)

var everyCanonicalTool = []string{
	"get_account",
	"get_feed_snapshot_meta",
	"get_grpc_schema",
	"list_feed_snapshots",
	"list_feed_streams",
	"lookup_domain",
	"lookup_ip",
	"sample_stream",
}

const noToolsInstructions = "No tools are enabled for the current scope and filters."

// countingUpstream is a Synthient stand-in that records how many requests
// reached it.
func countingUpstream(t *testing.T) (*url.URL, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		response.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(response).Encode(map[string]any{"ip": "8.8.8.8"})
	}))
	t.Cleanup(upstream.Close)
	baseURL, err := url.Parse(upstream.URL + "/api/v4/")
	if err != nil {
		t.Fatal(err)
	}
	return baseURL, &calls
}

func apiKeyConfig(baseURL *url.URL) config.Config {
	return config.Config{
		AllowedHosts:          []string{"127.0.0.1"},
		SynthientBaseURL:      baseURL,
		SynthientGRPCEndpoint: "grpc.synthient.com:443",
		RequestTimeout:        time.Second,
		StreamTimeout:         15 * time.Second,
		MaxConcurrentRequests: 8,
		MaxConcurrentPerUser:  2,
		MaxRequestBody:        1 << 20,
	}
}

func connectMCP(t *testing.T, endpoint string, transport http.RoundTripper) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "scoping-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             endpoint,
		HTTPClient:           &http.Client{Transport: transport},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connect %s: %v", endpoint, err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// sessionToolNames lists a session's tool names in order; a server without
// tools may not advertise the tools capability, which counts as none.
func sessionToolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	names := []string{}
	if session.InitializeResult().Capabilities.Tools == nil {
		return names
	}
	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// assertInstructionsMatchTools checks that the server instructions mention
// exactly the tools the session lists, and lookup metering only when a
// lookup tool is listed.
func assertInstructionsMatchTools(t *testing.T, session *mcp.ClientSession, names []string) {
	t.Helper()
	instructions := session.InitializeResult().Instructions
	if len(names) == 0 {
		if instructions != noToolsInstructions {
			t.Fatalf("instructions = %q; want %q", instructions, noToolsInstructions)
		}
		return
	}
	for _, name := range everyCanonicalTool {
		if mentioned, listed := strings.Contains(instructions, name), slices.Contains(names, name); mentioned != listed {
			t.Errorf("%s: mentioned=%t listed=%t in instructions %q", name, mentioned, listed, instructions)
		}
	}
	metered := slices.Contains(names, "lookup_ip") || slices.Contains(names, "lookup_domain")
	if mentioned := strings.Contains(strings.ToLower(instructions), "metered"); mentioned != metered {
		t.Errorf("metering mentioned=%t; lookup tools listed=%t in %q", mentioned, metered, instructions)
	}
}

func without(names []string, removed ...string) []string {
	var kept []string
	for _, name := range names {
		if !slices.Contains(removed, name) {
			kept = append(kept, name)
		}
	}
	return kept
}

func assertHiddenCallFails(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any) {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err == nil && !result.IsError {
		t.Fatalf("hidden tool %s succeeded: %#v", name, result)
	}
}

func TestQueryReadOnlyHidesMeteredLookups(t *testing.T) {
	baseURL, calls := countingUpstream(t)
	mcpHTTP := httptest.NewServer(NewHandler(apiKeyConfig(baseURL)))
	defer mcpHTTP.Close()

	session := connectMCP(t, mcpHTTP.URL+"/mcp?read_only=true", headerTransport{base: http.DefaultTransport})
	names := sessionToolNames(t, session)
	if want := without(everyCanonicalTool, "lookup_ip", "lookup_domain"); !reflect.DeepEqual(names, want) {
		t.Fatalf("tools = %#v; want %#v", names, want)
	}
	assertInstructionsMatchTools(t, session, names)
	assertHiddenCallFails(t, session, "lookup_ip", map[string]any{"ips": []string{"8.8.8.8"}})
	assertHiddenCallFails(t, session, "lookup_domain", map[string]any{"domain": "example.com"})
	if got := calls.Load(); got != 0 {
		t.Fatalf("hidden lookups reached upstream %d times", got)
	}

	// read_only=false is accepted and leaves the default surface intact.
	session = connectMCP(t, mcpHTTP.URL+"/mcp?read_only=FALSE", headerTransport{base: http.DefaultTransport})
	if names := sessionToolNames(t, session); !reflect.DeepEqual(names, everyCanonicalTool) {
		t.Fatalf("read_only=false tools = %#v", names)
	}
}

func TestQueryToolsetsNarrowTheSurface(t *testing.T) {
	baseURL, calls := countingUpstream(t)
	mcpHTTP := httptest.NewServer(NewHandler(apiKeyConfig(baseURL)))
	defer mcpHTTP.Close()

	session := connectMCP(t, mcpHTTP.URL+"/mcp?toolsets=account,feeds", headerTransport{base: http.DefaultTransport})
	names := sessionToolNames(t, session)
	if want := without(everyCanonicalTool, "lookup_ip", "lookup_domain", "get_grpc_schema"); !reflect.DeepEqual(names, want) {
		t.Fatalf("tools = %#v; want %#v", names, want)
	}
	assertInstructionsMatchTools(t, session, names)
	assertHiddenCallFails(t, session, "lookup_ip", map[string]any{"ips": []string{"8.8.8.8"}})
	assertHiddenCallFails(t, session, "get_grpc_schema", map[string]any{})

	session = connectMCP(t, mcpHTTP.URL+"/mcp?toolsets=lookup&read_only=true", headerTransport{base: http.DefaultTransport})
	names = sessionToolNames(t, session)
	if len(names) != 0 {
		t.Fatalf("lookup+read_only tools = %#v; want none", names)
	}
	assertInstructionsMatchTools(t, session, names)
	assertHiddenCallFails(t, session, "lookup_ip", map[string]any{"ips": []string{"8.8.8.8"}})
	if got := calls.Load(); got != 0 {
		t.Fatalf("hidden tools reached upstream %d times", got)
	}
}

func TestQueryCannotWidenServerConfiguration(t *testing.T) {
	baseURL, calls := countingUpstream(t)
	for _, test := range []struct {
		name   string
		mutate func(*config.Config)
		query  string
		want   []string
		feeds  []string
	}{
		{
			name:   "toolsets",
			mutate: func(cfg *config.Config) { cfg.EnabledToolsets = []mcpserver.Toolset{mcpserver.ToolsetAccount} },
			query:  "toolsets=account,lookup,feeds,grpc",
			want:   []string{"get_account"},
		},
		{
			name:   "read only",
			mutate: func(cfg *config.Config) { cfg.ReadOnly = true },
			query:  "read_only=false",
			want:   without(everyCanonicalTool, "lookup_ip", "lookup_domain"),
		},
		{
			name:   "read only lookup",
			mutate: func(cfg *config.Config) { cfg.ReadOnly = true },
			query:  "toolsets=lookup&read_only=false",
			want:   []string{},
		},
		{
			name: "feed scopes",
			mutate: func(cfg *config.Config) {
				cfg.EnabledToolsets = []mcpserver.Toolset{mcpserver.ToolsetFeeds}
				cfg.AllowedFeedScopes = []string{"HONEYPOT_DNS_FEED"}
			},
			query: "toolsets=feeds,lookup,grpc",
			want:  []string{"get_feed_snapshot_meta", "list_feed_snapshots", "list_feed_streams"},
			feeds: []string{"honeypot_dns"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := apiKeyConfig(baseURL)
			test.mutate(&cfg)
			mcpHTTP := httptest.NewServer(NewHandler(cfg))
			defer mcpHTTP.Close()

			session := connectMCP(t, mcpHTTP.URL+"/mcp?"+test.query, headerTransport{base: http.DefaultTransport})
			names := sessionToolNames(t, session)
			if !reflect.DeepEqual(names, test.want) {
				t.Fatalf("tools = %#v; want %#v", names, test.want)
			}
			assertInstructionsMatchTools(t, session, names)
			if test.feeds != nil {
				if got := listedFeedStreams(t, session); !reflect.DeepEqual(got, test.feeds) {
					t.Fatalf("feed streams = %#v; want %#v", got, test.feeds)
				}
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("upstream called %d times", got)
	}
}

func listedFeedStreams(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_feed_streams"})
	if err != nil || result.IsError {
		t.Fatalf("list_feed_streams result=%#v error=%v", result, err)
	}
	output, _ := result.StructuredContent.(map[string]any)
	streams, _ := output["streams"].([]any)
	names := []string{}
	for _, stream := range streams {
		entry, _ := stream.(map[string]any)
		name, _ := entry["name"].(string)
		names = append(names, name)
	}
	return names
}

func TestInvalidQueryNarrowingIsRejectedBeforeMCP(t *testing.T) {
	baseURL, calls := countingUpstream(t)
	handler := NewHandler(apiKeyConfig(baseURL))
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"lookup_ip","arguments":{"ips":["8.8.8.8"]}}}`
	for _, test := range []struct {
		query, want string
	}{
		{"readonly=true", "supported query parameters: read_only, toolsets"},
		{"toolset=lookup", "supported query parameters: read_only, toolsets"},
		{"read_only=true&extra=1", "supported query parameters: read_only, toolsets"},
		{"toolsets=bogus", "unknown toolset"},
		{"toolsets=", "must not be empty"},
		{"toolsets=account,,feeds", "empty entries"},
		{"read_only=maybe", "read_only must be true or false"},
		{"read_only=1", "read_only must be true or false"},
		{"read_only=yes", "read_only must be true or false"},
		{"read_only=", "read_only must be true or false"},
		{"read_only", "read_only must be true or false"},
		{"read_only=true&read_only=false", "at most once"},
		{"read_only=true&read_only=true", "at most once"},
		{"toolsets=account&toolsets=feeds", "at most once"},
		{"read_only=%zz", "malformed"},
		{"read_only=true;toolsets=lookup", "malformed"},
	} {
		t.Run(test.query, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/mcp?"+test.query, strings.NewReader(body))
			request.Header.Set("X-API-Key", "caller-key")
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json, text/event-stream")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d; body = %s", response.Code, response.Body.String())
			}
			var payload struct {
				JSONRPC string `json:"jsonrpc"`
				Error   struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
				t.Fatalf("body is not JSON-RPC: %v: %s", err, response.Body.String())
			}
			if payload.JSONRPC != "2.0" || payload.Error.Code != -32000 || !strings.Contains(payload.Error.Message, test.want) {
				t.Fatalf("error = %+v; want message containing %q", payload, test.want)
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("invalid queries reached upstream %d times", got)
	}
}

func TestQueryValidationBoundsEchoedParameterNames(t *testing.T) {
	_, err := parseQueryNarrowing(strings.Repeat("k", 1000) + "=1")
	if err == nil || len(err.Error()) > 200 {
		t.Fatalf("error = %v", err)
	}
}

type tokenTransport struct {
	base  http.RoundTripper
	token string
}

func (transport tokenTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	clone := request.Clone(request.Context())
	clone.Header.Set("Authorization", "Bearer "+transport.token)
	return transport.base.RoundTrip(clone)
}

func oauthScopingServer(t *testing.T, mutate func(*config.Config)) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	baseURL, calls := countingUpstream(t)
	cfg := apiKeyConfig(baseURL)
	cfg.AuthMode = "oauth"
	cfg.SynthientAPIKey = "server-synthient-key"
	cfg.OAuthIssuerURL = "https://id.example.com/"
	cfg.OAuthJWKSURL = "https://id.example.com/jwks.json"
	cfg.OAuthAudience = "http://127.0.0.1/mcp"
	cfg.MCPResourceURL = "http://127.0.0.1/mcp"
	cfg.OAuthRequiredScopes = []string{"mcp:tools"}
	if mutate != nil {
		mutate(&cfg)
	}
	tokens := map[string][]string{
		"base":   {"mcp:tools"},
		"read":   {"mcp:tools", "synthient:read"},
		"proxy":  {"mcp:tools", "PROXY_FEEDS"},
		"dns":    {"mcp:tools", "HONEYPOT_DNS_FEED"},
		"lookup": {"mcp:tools", "synthient:lookup"},
		"wide":   {"mcp:tools", "synthient:account", "synthient:lookup", "synthient:feeds", "synthient:grpc"},
	}
	verifier := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		scopes, ok := tokens[token]
		if !ok {
			return nil, fmt.Errorf("%w: unexpected token", auth.ErrInvalidToken)
		}
		return &auth.TokenInfo{UserID: "user-" + token, Scopes: scopes, Expiration: time.Now().Add(time.Hour)}, nil
	}
	server := httptest.NewServer(newHandler(cfg, nil, verifier))
	t.Cleanup(server.Close)
	return server, calls
}

func TestOAuthScopesNarrowTheSurface(t *testing.T) {
	mcpHTTP, calls := oauthScopingServer(t, nil)
	feedTools := []string{"get_feed_snapshot_meta", "list_feed_snapshots", "list_feed_streams", "sample_stream"}
	for _, test := range []struct {
		token, query string
		want         []string
		feeds        []string
		hidden       string
	}{
		{token: "base", want: everyCanonicalTool},
		{token: "read", want: without(everyCanonicalTool, "lookup_ip", "lookup_domain"), hidden: "lookup_ip"},
		{token: "proxy", want: feedTools, feeds: []string{"proxies"}, hidden: "get_account"},
		{token: "dns", want: without(feedTools, "sample_stream"), feeds: []string{"honeypot_dns"}, hidden: "sample_stream"},
		{token: "lookup", want: []string{"lookup_domain", "lookup_ip"}, hidden: "get_account"},
		{token: "lookup", query: "read_only=true", want: []string{}, hidden: "lookup_ip"},
		{token: "proxy", query: "toolsets=feeds,lookup&read_only=true", want: feedTools, feeds: []string{"proxies"}},
		{token: "read", query: "toolsets=account,lookup", want: []string{"get_account"}, hidden: "lookup_ip"},
	} {
		t.Run(test.token+"?"+test.query, func(t *testing.T) {
			endpoint := mcpHTTP.URL + "/mcp"
			if test.query != "" {
				endpoint += "?" + test.query
			}
			session := connectMCP(t, endpoint, tokenTransport{base: http.DefaultTransport, token: test.token})
			names := sessionToolNames(t, session)
			if !reflect.DeepEqual(names, test.want) {
				t.Fatalf("tools = %#v; want %#v", names, test.want)
			}
			assertInstructionsMatchTools(t, session, names)
			if test.feeds != nil {
				if got := listedFeedStreams(t, session); !reflect.DeepEqual(got, test.feeds) {
					t.Fatalf("feed streams = %#v; want %#v", got, test.feeds)
				}
			}
			if test.hidden != "" {
				arguments := map[string]any{}
				switch test.hidden {
				case "lookup_ip":
					arguments["ips"] = []string{"8.8.8.8"}
				case "sample_stream":
					arguments["stream"] = "honeypot_dns"
				}
				assertHiddenCallFails(t, session, test.hidden, arguments)
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("upstream called %d times", got)
	}
}

func TestOAuthScopesCannotWidenServerConfiguration(t *testing.T) {
	mcpHTTP, _ := oauthScopingServer(t, func(cfg *config.Config) {
		cfg.EnabledToolsets = []mcpserver.Toolset{mcpserver.ToolsetAccount, mcpserver.ToolsetFeeds}
		cfg.ReadOnly = true
		cfg.AllowedFeedScopes = []string{"PROXY_FEEDS", "HONEYPOT_DNS_FEED"}
	})
	for _, test := range []struct {
		token string
		want  []string
		feeds []string
	}{
		{token: "wide", want: []string{"get_account", "get_feed_snapshot_meta", "list_feed_snapshots", "list_feed_streams", "sample_stream"}, feeds: []string{"proxies", "honeypot_dns"}},
		{token: "lookup", want: []string{}},
		{token: "dns", want: []string{"get_feed_snapshot_meta", "list_feed_snapshots", "list_feed_streams"}, feeds: []string{"honeypot_dns"}},
	} {
		t.Run(test.token, func(t *testing.T) {
			session := connectMCP(t, mcpHTTP.URL+"/mcp?read_only=false", tokenTransport{base: http.DefaultTransport, token: test.token})
			names := sessionToolNames(t, session)
			if !reflect.DeepEqual(names, test.want) {
				t.Fatalf("tools = %#v; want %#v", names, test.want)
			}
			assertInstructionsMatchTools(t, session, names)
			if test.feeds != nil {
				if got := listedFeedStreams(t, session); !reflect.DeepEqual(got, test.feeds) {
					t.Fatalf("feed streams = %#v; want %#v", got, test.feeds)
				}
			}
		})
	}
}

func TestProtectedResourceMetadataAdvertisesGranularScopes(t *testing.T) {
	mcpHTTP, _ := oauthScopingServer(t, func(cfg *config.Config) {
		cfg.OAuthRequiredScopes = []string{"mcp:tools", "synthient:read"}
	})
	response, err := http.Get(mcpHTTP.URL + "/.well-known/oauth-protected-resource/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var metadata struct {
		ScopesSupported []string `json:"scopes_supported"`
	}
	if err := json.NewDecoder(response.Body).Decode(&metadata); err != nil {
		t.Fatal(err)
	}
	want := []string{"mcp:tools", "synthient:read", "synthient:account", "synthient:lookup", "synthient:feeds", "synthient:grpc"}
	if !reflect.DeepEqual(metadata.ScopesSupported, want) {
		t.Fatalf("scopes_supported = %#v; want %#v", metadata.ScopesSupported, want)
	}
}
