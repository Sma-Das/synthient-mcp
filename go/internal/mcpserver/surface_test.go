package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	synthientsdk "github.com/synthient/go-synthient/v2"
	"google.golang.org/protobuf/types/descriptorpb"
)

var canonicalToolNames = []string{"get_account", "get_feed_snapshot_meta", "get_grpc_schema", "list_feed_snapshots", "list_feed_streams", "lookup_domain", "lookup_ip", "sample_stream"}

var allToolNames = []string{"get_account", "get_feed_snapshot_meta", "get_grpc_schema", "list_feed_snapshots", "list_feed_streams", "lookup_domain", "lookup_ip", "sample_stream", "synthient_account", "synthient_lookup_domain", "synthient_lookup_ip", "synthient_lookup_ips"}

// validArguments holds minimal schema-valid arguments for every tool.
var validArguments = map[string]map[string]any{
	"get_account":             {},
	"lookup_ip":               {"ips": []string{"192.0.2.1"}},
	"lookup_domain":           {"domain": "example.com"},
	"list_feed_streams":       {},
	"list_feed_snapshots":     {"stream": "proxies"},
	"get_feed_snapshot_meta":  {"stream": "proxies", "date": "latest"},
	"sample_stream":           {"stream": "proxies"},
	"get_grpc_schema":         {},
	"synthient_account":       {},
	"synthient_lookup_ip":     {"ip": "192.0.2.1"},
	"synthient_lookup_ips":    {"ips": []string{"192.0.2.1", "192.0.2.2"}},
	"synthient_lookup_domain": {"domain": "example.com"},
}

func connect(t *testing.T, api API, options ...Options) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := New(api, mcp.NewSchemaCache(), options...).Connect(ctx, serverTransport, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// listTools lists a session's tools; a server without tools may not
// advertise the tools capability, which counts as an empty list.
func listTools(t *testing.T, session *mcp.ClientSession) []*mcp.Tool {
	t.Helper()
	if session.InitializeResult().Capabilities.Tools == nil {
		return nil
	}
	result, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return result.Tools
}

func toolNames(tools []*mcp.Tool) []string {
	names := []string{}
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func findTool(t *testing.T, tools []*mcp.Tool, name string) *mcp.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("tool %s not listed", name)
	return nil
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any) *mcp.CallToolResult {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return result
}

func structured(t *testing.T, result *mcp.CallToolResult) map[string]any {
	t.Helper()
	if result.IsError {
		t.Fatalf("tool error: %s", resultText(result))
	}
	output, ok := result.StructuredContent.(map[string]any)
	if !ok {
		t.Fatalf("structured content = %#v", result.StructuredContent)
	}
	return output
}

func resultText(result *mcp.CallToolResult) string {
	var texts []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			texts = append(texts, text.Text)
		}
	}
	return strings.Join(texts, "\n")
}

func inputSchema(t *testing.T, tool *mcp.Tool) map[string]any {
	t.Helper()
	schema, ok := tool.InputSchema.(map[string]any)
	if !ok {
		t.Fatalf("%s: input schema = %#v", tool.Name, tool.InputSchema)
	}
	return schema
}

func property(t *testing.T, tool *mcp.Tool, name string) map[string]any {
	t.Helper()
	properties, _ := inputSchema(t, tool)["properties"].(map[string]any)
	value, ok := properties[name].(map[string]any)
	if !ok {
		t.Fatalf("%s: property %s missing", tool.Name, name)
	}
	return value
}

func encodedSize(t *testing.T, value any) int {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return len(encoded)
}

// assertCompact fails when a JSON value contains null, an empty string, an
// empty array or an empty object below the root.
func assertCompact(t *testing.T, path string, value any) {
	t.Helper()
	switch typed := value.(type) {
	case nil:
		t.Errorf("%s is null", path)
	case string:
		if typed == "" {
			t.Errorf("%s is an empty string", path)
		}
	case []any:
		if len(typed) == 0 {
			t.Errorf("%s is an empty array", path)
		}
		for index, item := range typed {
			assertCompact(t, path+"["+strconv.Itoa(index)+"]", item)
		}
	case map[string]any:
		if len(typed) == 0 && path != "$" {
			t.Errorf("%s is an empty object", path)
		}
		for key, item := range typed {
			assertCompact(t, path+"."+key, item)
		}
	}
}

// spyAPI fails the test whenever the backend is touched.
type spyAPI struct {
	t     *testing.T
	calls atomic.Int32
}

func (s *spyAPI) touched(method string) {
	s.calls.Add(1)
	s.t.Errorf("backend %s was called", method)
}

func (s *spyAPI) Account(context.Context) (synthientsdk.Account, error) {
	s.touched("Account")
	return synthientsdk.Account{}, nil
}
func (s *spyAPI) LookupIP(context.Context, string) (synthientsdk.IP, error) {
	s.touched("LookupIP")
	return synthientsdk.IP{}, nil
}
func (s *spyAPI) LookupIPs(context.Context, []string) ([]synthientsdk.IP, error) {
	s.touched("LookupIPs")
	return nil, nil
}
func (s *spyAPI) LookupDomain(context.Context, string) (synthientsdk.Domain, error) {
	s.touched("LookupDomain")
	return synthientsdk.Domain{}, nil
}
func (s *spyAPI) FeedSnapshots(context.Context, string, int, string) (synthientsdk.FeedSnapshotsPage, error) {
	s.touched("FeedSnapshots")
	return synthientsdk.FeedSnapshotsPage{}, nil
}
func (s *spyAPI) FeedSnapshotMeta(context.Context, string, []string) (synthientsdk.FeedSnapshotMeta, error) {
	s.touched("FeedSnapshotMeta")
	return synthientsdk.FeedSnapshotMeta{}, nil
}
func (s *spyAPI) SampleStream(context.Context, string, int, int, map[string]string) ([]map[string]any, bool, error) {
	s.touched("SampleStream")
	return nil, false, nil
}
func (s *spyAPI) GRPCSchema(context.Context, []string) (synthientsdk.GRPCSchemaResult, error) {
	s.touched("GRPCSchema")
	return synthientsdk.GRPCSchemaResult{}, nil
}

// fakeAPI returns canned responses.
type fakeAPI struct {
	account synthientsdk.Account
	ip      synthientsdk.IP
	domain  synthientsdk.Domain
	page    synthientsdk.FeedSnapshotsPage
	meta    synthientsdk.FeedSnapshotMeta
	events  []map[string]any
	schema  synthientsdk.GRPCSchemaResult

	mu          sync.Mutex
	sampleLimit int
}

func (f *fakeAPI) Account(context.Context) (synthientsdk.Account, error) { return f.account, nil }
func (f *fakeAPI) LookupIP(_ context.Context, address string) (synthientsdk.IP, error) {
	ip := f.ip
	ip.IP = address
	return ip, nil
}
func (f *fakeAPI) LookupIPs(ctx context.Context, addresses []string) ([]synthientsdk.IP, error) {
	values := make([]synthientsdk.IP, len(addresses))
	for index, address := range addresses {
		values[index], _ = f.LookupIP(ctx, address)
	}
	return values, nil
}
func (f *fakeAPI) LookupDomain(context.Context, string) (synthientsdk.Domain, error) {
	return f.domain, nil
}
func (f *fakeAPI) FeedSnapshots(context.Context, string, int, string) (synthientsdk.FeedSnapshotsPage, error) {
	return f.page, nil
}
func (f *fakeAPI) FeedSnapshotMeta(context.Context, string, []string) (synthientsdk.FeedSnapshotMeta, error) {
	return f.meta, nil
}
func (f *fakeAPI) SampleStream(_ context.Context, _ string, _ int, maxBytes int, _ map[string]string) ([]map[string]any, bool, error) {
	f.mu.Lock()
	f.sampleLimit = maxBytes
	f.mu.Unlock()
	return f.events, false, nil
}
func (f *fakeAPI) GRPCSchema(context.Context, []string) (synthientsdk.GRPCSchemaResult, error) {
	if f.schema.DescriptorSet == nil {
		return smallGRPCSchema(), nil
	}
	return f.schema, nil
}

func smallGRPCSchema() synthientsdk.GRPCSchemaResult {
	file := &descriptorpb.FileDescriptorProto{
		Name:    stringPointer("synthient.proto"),
		Package: stringPointer("synthient.v1"),
		Service: []*descriptorpb.ServiceDescriptorProto{{
			Name:   stringPointer("SynthientService"),
			Method: []*descriptorpb.MethodDescriptorProto{{Name: stringPointer("Stream"), InputType: stringPointer(".synthient.v1.Request"), OutputType: stringPointer(".synthient.v1.Event")}},
		}},
	}
	return synthientsdk.GRPCSchemaResult{Endpoint: "grpc.synthient.com:443", DescriptorSet: &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{file}}}
}

func TestToolSurfaceBudget(t *testing.T) {
	verbNoun := regexp.MustCompile(`^[a-z]+_[a-z_]+$`)
	for _, options := range []Options{{}, {LegacyToolNames: true}} {
		session := connect(t, stubAPI{}, options)
		result, err := session.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Tools) >= 25 {
			t.Errorf("%d tools; want fewer than 25", len(result.Tools))
		}
		// Roughly four bytes per token.
		if size := encodedSize(t, result); size/4 >= 6000 {
			t.Errorf("tools/list is %d bytes (~%d tokens); want under 6000 tokens", size, size/4)
		}
		for _, tool := range result.Tools {
			if !verbNoun.MatchString(tool.Name) {
				t.Errorf("tool name %q is not verb_noun", tool.Name)
			}
			if length := len(tool.Description); length >= 250 || length < 80 {
				t.Errorf("%s description is %d characters: %q", tool.Name, length, tool.Description)
			}
		}
	}
	for _, name := range canonicalToolNames {
		verb, _, _ := strings.Cut(name, "_")
		if !slices.Contains([]string{"get", "list", "lookup", "sample"}, verb) {
			t.Errorf("canonical tool %q does not start with a verb", name)
		}
	}
}

func TestEveryInputSchemaIsFlatStrictAndSecretFree(t *testing.T) {
	secret := regexp.MustCompile(`(?i)(api_?key|token|secret|password|credential|auth|bearer)`)
	tools := listTools(t, connect(t, stubAPI{}, Options{LegacyToolNames: true}))
	if !reflect.DeepEqual(toolNames(tools), allToolNames) {
		t.Fatalf("tools = %v", toolNames(tools))
	}
	for _, tool := range tools {
		schema := inputSchema(t, tool)
		if schema["type"] != "object" {
			t.Errorf("%s: type = %#v", tool.Name, schema["type"])
		}
		if schema["additionalProperties"] != false {
			t.Errorf("%s: additionalProperties = %#v", tool.Name, schema["additionalProperties"])
		}
		for _, keyword := range []string{"anyOf", "oneOf", "allOf", "not", "$ref"} {
			if _, ok := schema[keyword]; ok {
				t.Errorf("%s: root uses %s", tool.Name, keyword)
			}
		}
		properties, _ := schema["properties"].(map[string]any)
		if properties == nil {
			t.Errorf("%s: properties missing", tool.Name)
		}
		for name, raw := range properties {
			if secret.MatchString(name) {
				t.Errorf("%s: secret-like property %q", tool.Name, name)
			}
			property, _ := raw.(map[string]any)
			if _, ok := property["type"].(string); !ok {
				t.Errorf("%s.%s: type = %#v; want a single type", tool.Name, name, property["type"])
			}
			if items, ok := property["items"].(map[string]any); ok {
				if _, ok := items["type"].(string); !ok {
					t.Errorf("%s.%s items: type = %#v", tool.Name, name, items["type"])
				}
			}
		}
	}
}

func TestFeedAndGRPCInputSchemasCarryBounds(t *testing.T) {
	tools := listTools(t, connect(t, stubAPI{}, Options{LegacyToolNames: true}))
	want := map[string]map[string]any{
		"list_feed_snapshots.stream": {"type": "string", "enum": []any{"proxies", "anonymizers", "torrents", "honeypot_http", "honeypot_https", "honeypot_dns", "honeypot_adb"}},
		"list_feed_snapshots.limit":  {"type": "integer", "minimum": 1.0, "maximum": 500.0},
		"list_feed_snapshots.cursor": {"type": "string", "minLength": 1.0, "maxLength": 2048.0},
		"get_feed_snapshot_meta.date": {"type": "string", "minLength": 6.0, "maxLength": 13.0,
			"pattern": `^(latest|[0-9]{4}-[0-9]{2}-[0-9]{2}(/([0-9]|1[0-9]|2[0-3]))?)$`},
		"sample_stream.stream":          {"type": "string", "enum": []any{"proxies", "anonymizers", "torrents", "honeypot_http", "honeypot_https"}},
		"sample_stream.count":           {"type": "integer", "minimum": 1.0, "maximum": 50.0},
		"sample_stream.timeout_seconds": {"type": "integer", "minimum": 1.0, "maximum": 15.0},
		"sample_stream.filters":         {"type": "object", "maxProperties": 10.0, "additionalProperties": map[string]any{"type": "string", "maxLength": 256.0}},
		"get_grpc_schema.symbols": {"type": "array", "maxItems": 25.0, "items": map[string]any{
			"type": "string", "minLength": 1.0, "maxLength": 256.0, "pattern": `^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`}},
		"get_grpc_schema.include_descriptor": {"type": "boolean"},
		"synthient_lookup_ip.ip":             {"type": "string", "pattern": `^[0-9A-Fa-f:.]+$`},
		"synthient_lookup_ips.ips":           {"type": "array", "minItems": 1.0, "maxItems": 1000.0},
		"synthient_lookup_domain.domain":     {"type": "string", "maxLength": 254.0},
	}
	for path, keywords := range want {
		toolName, propertyName, _ := strings.Cut(path, ".")
		got := property(t, findTool(t, tools, toolName), propertyName)
		for keyword, value := range keywords {
			if !reflect.DeepEqual(got[keyword], value) {
				t.Errorf("%s %s = %#v; want %#v", path, keyword, got[keyword], value)
			}
		}
	}
	for name, required := range map[string][]any{
		"list_feed_snapshots":    {"stream"},
		"get_feed_snapshot_meta": {"stream", "date"},
		"sample_stream":          {"stream"},
	} {
		if got := inputSchema(t, findTool(t, tools, name))["required"]; !reflect.DeepEqual(got, required) {
			t.Errorf("%s required = %#v", name, got)
		}
	}
}

func TestUnknownArgumentsAreRejectedBeforeTheBackend(t *testing.T) {
	spy := &spyAPI{t: t}
	session := connect(t, spy, Options{LegacyToolNames: true})
	tools := listTools(t, session)
	for _, tool := range tools {
		valid, ok := validArguments[tool.Name]
		if !ok {
			t.Fatalf("no valid arguments for %s", tool.Name)
		}
		for _, extra := range []string{"api_key", "token", "extra"} {
			arguments := map[string]any{extra: "x"}
			for key, value := range valid {
				arguments[key] = value
			}
			if result := callTool(t, session, tool.Name, arguments); !result.IsError {
				t.Errorf("%s accepted unknown argument %q", tool.Name, extra)
			}
		}
	}
	if calls := spy.calls.Load(); calls != 0 {
		t.Fatalf("backend was called %d times", calls)
	}

	// The same arguments without the unknown key succeed.
	session = connect(t, &fakeAPI{}, Options{LegacyToolNames: true})
	for name, arguments := range validArguments {
		if result := callTool(t, session, name, arguments); result.IsError {
			t.Errorf("%s rejected valid arguments: %s", name, resultText(result))
		}
	}
}

func TestOutOfRangeArgumentsAreRejectedBeforeTheBackend(t *testing.T) {
	spy := &spyAPI{t: t}
	session := connect(t, spy, Options{SampleTimeout: 5 * time.Second})
	for name, arguments := range map[string]map[string]any{
		"list_feed_snapshots":    {"stream": "proxies", "limit": 501},
		"get_feed_snapshot_meta": {"stream": "proxies", "date": "2026-08-14/24"},
		"sample_stream":          {"stream": "proxies", "timeout_seconds": 6},
		"get_grpc_schema":        {"symbols": []string{"https://attacker.example"}},
		"lookup_ip":              {"ips": []string{}},
		"lookup_domain":          {"domain": "example.com/path"},
	} {
		if result := callTool(t, session, name, arguments); !result.IsError {
			t.Errorf("%s accepted %v", name, arguments)
		}
	}
	if result := callTool(t, session, "sample_stream", map[string]any{"stream": "honeypot_dns"}); !result.IsError {
		t.Error("sample_stream accepted a snapshot-only stream")
	}
	if spy.calls.Load() != 0 {
		t.Fatal("backend was called")
	}
}

func TestScopingFiltersTools(t *testing.T) {
	for _, test := range []struct {
		name    string
		options Options
		want    []string
	}{
		{name: "default", want: canonicalToolNames},
		{name: "read-only", options: Options{ReadOnly: true, LegacyToolNames: true}, want: []string{"get_account", "get_feed_snapshot_meta", "get_grpc_schema", "list_feed_snapshots", "list_feed_streams", "sample_stream", "synthient_account"}},
		{name: "lookup only with legacy", options: Options{Toolsets: []Toolset{ToolsetLookup}, LegacyToolNames: true}, want: []string{"lookup_domain", "lookup_ip", "synthient_lookup_domain", "synthient_lookup_ip", "synthient_lookup_ips"}},
		{name: "read-only lookup", options: Options{Toolsets: []Toolset{ToolsetLookup}, ReadOnly: true, LegacyToolNames: true}, want: []string{}},
		{name: "account and grpc", options: Options{Toolsets: []Toolset{ToolsetGRPC, ToolsetAccount}}, want: []string{"get_account", "get_grpc_schema"}},
		{name: "no toolsets", options: Options{Toolsets: []Toolset{}, LegacyToolNames: true}, want: []string{}},
		{name: "no feed scopes", options: Options{AllowedFeedScopes: []string{}}, want: []string{"get_account", "get_grpc_schema", "lookup_domain", "lookup_ip"}},
		{name: "snapshot-only feed scopes", options: Options{Toolsets: []Toolset{ToolsetFeeds}, AllowedFeedScopes: []string{"HONEYPOT_DNS_FEED", "honeypot_adb_feed"}}, want: []string{"get_feed_snapshot_meta", "list_feed_snapshots", "list_feed_streams"}},
		{name: "unknown feed scope", options: Options{Toolsets: []Toolset{ToolsetFeeds}, AllowedFeedScopes: []string{"NOT_A_FEED"}}, want: []string{}},
		{name: "live feed scope", options: Options{Toolsets: []Toolset{ToolsetFeeds}, AllowedFeedScopes: []string{"proxy_feeds"}}, want: []string{"get_feed_snapshot_meta", "list_feed_snapshots", "list_feed_streams", "sample_stream"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := toolNames(listTools(t, connect(t, stubAPI{}, test.options)))
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("tools = %v; want %v", got, test.want)
			}
		})
	}
}

func TestFeedScopesNarrowStreamsAndSchemas(t *testing.T) {
	spy := &spyAPI{t: t}
	options := Options{AllowedFeedScopes: []string{"proxy_feeds", "HONEYPOT_ADB_FEED"}}
	session := connect(t, &fakeAPI{}, options)
	tools := listTools(t, session)
	if got := property(t, findTool(t, tools, "list_feed_snapshots"), "stream")["enum"]; !reflect.DeepEqual(got, []any{"proxies", "honeypot_adb"}) {
		t.Errorf("snapshot enum = %#v", got)
	}
	if got := property(t, findTool(t, tools, "get_feed_snapshot_meta"), "stream")["enum"]; !reflect.DeepEqual(got, []any{"proxies", "honeypot_adb"}) {
		t.Errorf("meta enum = %#v", got)
	}
	if got := property(t, findTool(t, tools, "sample_stream"), "stream")["enum"]; !reflect.DeepEqual(got, []any{"proxies"}) {
		t.Errorf("sample enum = %#v", got)
	}

	output := structured(t, callTool(t, session, "list_feed_streams", nil))
	streams, _ := output["streams"].([]any)
	var names []string
	for _, stream := range streams {
		names = append(names, stream.(map[string]any)["name"].(string))
	}
	if !reflect.DeepEqual(names, []string{"proxies", "honeypot_adb"}) {
		t.Fatalf("list_feed_streams = %v", names)
	}

	spySession := connect(t, spy, options)
	for name, arguments := range map[string]map[string]any{
		"list_feed_snapshots":    {"stream": "anonymizers"},
		"get_feed_snapshot_meta": {"stream": "dns", "date": "latest"},
		"sample_stream":          {"stream": "honeypot_adb"},
	} {
		if result := callTool(t, spySession, name, arguments); !result.IsError {
			t.Errorf("%s accepted out-of-scope arguments %v", name, arguments)
		}
	}
	if spy.calls.Load() != 0 {
		t.Fatal("backend was called")
	}

	// Handlers recheck the stream even if a name gets past the schema.
	allowed := allowedStreams(options.AllowedFeedScopes)
	for _, name := range []string{"anonymizers", "torrent", "dns"} {
		if _, err := resolveFeedStream(name, allowed, false); err == nil {
			t.Errorf("resolveFeedStream(%q) succeeded outside the scope", name)
		}
	}
	if _, err := resolveFeedStream("adb", allowed, true); err == nil {
		t.Error("resolveFeedStream allowed live sampling of a snapshot-only stream")
	}
	if stream, err := resolveFeedStream("proxy", allowed, true); err != nil || stream.Name != "proxies" {
		t.Errorf("resolveFeedStream(proxy) = %v, %v", stream.Name, err)
	}
}

func TestSampleTimeoutCapIsBounded(t *testing.T) {
	for configured, want := range map[time.Duration]float64{0: 15, 3 * time.Second: 3, 500 * time.Millisecond: 1, time.Minute: 30} {
		tools := listTools(t, connect(t, stubAPI{}, Options{SampleTimeout: configured}))
		if got := property(t, findTool(t, tools, "sample_stream"), "timeout_seconds")["maximum"]; got != want {
			t.Errorf("SampleTimeout %v: maximum = %v; want %v", configured, got, want)
		}
	}
}

func TestHiddenToolsCannotBeCalled(t *testing.T) {
	spy := &spyAPI{t: t}
	for _, test := range []struct {
		options Options
		calls   []string
	}{
		{options: Options{ReadOnly: true, LegacyToolNames: true}, calls: []string{"lookup_ip", "lookup_domain", "synthient_lookup_ip", "synthient_lookup_ips", "synthient_lookup_domain"}},
		{options: Options{Toolsets: []Toolset{ToolsetFeeds}, AllowedFeedScopes: []string{"HONEYPOT_DNS_FEED"}}, calls: []string{"sample_stream", "get_account", "get_grpc_schema"}},
		{options: Options{Toolsets: []Toolset{}}, calls: allToolNames},
		{options: Options{AllowedFeedScopes: []string{}}, calls: []string{"list_feed_streams", "list_feed_snapshots", "get_feed_snapshot_meta", "sample_stream"}},
	} {
		session := connect(t, spy, test.options)
		for _, name := range test.calls {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: validArguments[name]})
			if err == nil && !result.IsError {
				t.Errorf("%+v: hidden tool %s succeeded", test.options, name)
			}
		}
	}
	if spy.calls.Load() != 0 {
		t.Fatal("backend was called")
	}
}

func TestInstructionsMentionOnlyExposedTools(t *testing.T) {
	for _, test := range []struct {
		name    string
		options Options
	}{
		{name: "default"},
		{name: "read-only", options: Options{ReadOnly: true}},
		{name: "lookup only", options: Options{Toolsets: []Toolset{ToolsetLookup}}},
		{name: "feeds only", options: Options{Toolsets: []Toolset{ToolsetFeeds}}},
		{name: "snapshot-only feeds", options: Options{Toolsets: []Toolset{ToolsetFeeds}, AllowedFeedScopes: []string{"HONEYPOT_DNS_FEED"}}},
		{name: "grpc only", options: Options{Toolsets: []Toolset{ToolsetGRPC}}},
		{name: "account only", options: Options{Toolsets: []Toolset{ToolsetAccount}, LegacyToolNames: true}},
		{name: "empty", options: Options{Toolsets: []Toolset{}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			session := connect(t, stubAPI{}, test.options)
			instructions := session.InitializeResult().Instructions
			exposed := toolNames(listTools(t, session))
			if len(exposed) == 0 {
				if instructions != "No tools are enabled for the current scope and filters." {
					t.Fatalf("instructions = %q", instructions)
				}
				return
			}
			for _, name := range canonicalToolNames {
				if mentioned, listed := strings.Contains(instructions, name), slices.Contains(exposed, name); mentioned != listed {
					t.Errorf("%s: mentioned=%t listed=%t in %q", name, mentioned, listed, instructions)
				}
			}
			for _, name := range allToolNames {
				if strings.HasPrefix(name, "synthient_") && strings.Contains(instructions, name) {
					t.Errorf("instructions mention legacy alias %s", name)
				}
			}
			capabilities := map[string][]string{
				"lookup_ip":       {"credit", "metered", "Metered", "lookup"},
				"sample_stream":   {"sample", "real-time", "live"},
				"get_grpc_schema": {"gRPC", "protobuf"},
				"get_account":     {"account", "quota"},
			}
			for tool, words := range capabilities {
				if slices.Contains(exposed, tool) {
					continue
				}
				for _, word := range words {
					if strings.Contains(instructions, word) {
						t.Errorf("instructions mention %q although %s is hidden: %q", word, tool, instructions)
					}
				}
			}
		})
	}
}

func TestParseToolsets(t *testing.T) {
	got, err := ParseToolsets(" Feeds, account,feeds ,GRPC")
	if err != nil || !reflect.DeepEqual(got, []Toolset{ToolsetFeeds, ToolsetAccount, ToolsetGRPC}) {
		t.Fatalf("ParseToolsets = %v, %v", got, err)
	}
	for _, raw := range []string{"", "  ", "account,,feeds", "account,", "bogus", "account,lookups"} {
		if _, err := ParseToolsets(raw); err == nil || !strings.Contains(err.Error(), "account, lookup, feeds, grpc") {
			t.Errorf("ParseToolsets(%q) error = %v", raw, err)
		}
	}
}

func TestNarrowToolsetsNeverWidens(t *testing.T) {
	if NarrowToolsets(nil, nil) != nil {
		t.Fatal("NarrowToolsets(nil, nil) is not nil")
	}
	if got := NarrowToolsets([]Toolset{}, nil); got == nil || len(got) != 0 {
		t.Fatalf("empty base widened to %v", got)
	}
	if got := NarrowToolsets(nil, []Toolset{}); got == nil || len(got) != 0 {
		t.Fatalf("empty filter widened to %v", got)
	}
	subsets := [][]Toolset{nil}
	for mask := range 1 << len(AllToolsets) {
		subset := []Toolset{}
		for index, toolset := range AllToolsets {
			if mask&(1<<index) != 0 {
				subset = append(subset, toolset)
			}
		}
		subsets = append(subsets, subset)
	}
	within := func(got, bound []Toolset) bool {
		if bound == nil {
			return true
		}
		for _, toolset := range got {
			if !slices.Contains(bound, toolset) {
				return false
			}
		}
		return true
	}
	for _, base := range subsets {
		for _, filter := range subsets {
			got := NarrowToolsets(base, filter)
			if !within(got, base) || !within(got, filter) {
				t.Errorf("NarrowToolsets(%v, %v) = %v widens", base, filter, got)
			}
			if (base != nil || filter != nil) && got == nil {
				t.Errorf("NarrowToolsets(%v, %v) = nil, meaning unrestricted", base, filter)
			}
		}
	}
	if got := NarrowToolsets([]Toolset{ToolsetFeeds, ToolsetAccount, ToolsetLookup}, []Toolset{ToolsetLookup, ToolsetFeeds}); !reflect.DeepEqual(got, []Toolset{ToolsetFeeds, ToolsetLookup}) {
		t.Fatalf("intersection = %v", got)
	}
}

func TestParseFeedScopes(t *testing.T) {
	got, err := ParseFeedScopes("proxy_feeds, HONEYPOT_DNS_FEED,PROXY_FEEDS")
	if err != nil || !reflect.DeepEqual(got, []string{"PROXY_FEEDS", "HONEYPOT_DNS_FEED"}) {
		t.Fatalf("ParseFeedScopes = %v, %v", got, err)
	}
	for _, raw := range []string{"", "PROXY_FEEDS,", "NOT_A_FEED", "synthient:feeds"} {
		if _, err := ParseFeedScopes(raw); err == nil || !strings.Contains(err.Error(), "PROXY_FEEDS, ANONYMIZERS_FEED") {
			t.Errorf("ParseFeedScopes(%q) error = %v", raw, err)
		}
	}
	if got := SupportedFeedScopes(); len(got) != len(feedStreams) || got[0] != "PROXY_FEEDS" {
		t.Fatalf("SupportedFeedScopes = %v", got)
	}
	if got := SupportedOAuthScopes(); !reflect.DeepEqual(got, []string{"synthient:read", "synthient:account", "synthient:lookup", "synthient:feeds", "synthient:grpc"}) {
		t.Fatalf("SupportedOAuthScopes = %v", got)
	}
	if got := NarrowFeedScopes([]string{"PROXY_FEEDS", "TORRENTS_FEED"}, []string{"torrents_feed"}); !reflect.DeepEqual(got, []string{"TORRENTS_FEED"}) {
		t.Fatalf("NarrowFeedScopes = %v", got)
	}
	if got := NarrowFeedScopes(nil, nil); got != nil {
		t.Fatalf("NarrowFeedScopes(nil, nil) = %v", got)
	}
}

func TestScopeFromOAuthScopes(t *testing.T) {
	for _, test := range []struct {
		scopes   []string
		toolsets []Toolset
		readOnly bool
		feeds    []string
	}{
		{scopes: nil},
		{scopes: []string{"mcp:tools", "openid"}},
		{scopes: []string{"synthient:read"}, toolsets: []Toolset{ToolsetAccount, ToolsetFeeds, ToolsetGRPC}, readOnly: true},
		{scopes: []string{"mcp:tools:read", "synthient:lookup"}, toolsets: []Toolset{ToolsetAccount, ToolsetLookup, ToolsetFeeds, ToolsetGRPC}},
		{scopes: []string{"mcp:tools:lookup"}, toolsets: []Toolset{ToolsetLookup}, feeds: []string{}},
		{scopes: []string{"synthient:account", "mcp:tools"}, toolsets: []Toolset{ToolsetAccount}, feeds: []string{}},
		{scopes: []string{"mcp:tools:grpc"}, toolsets: []Toolset{ToolsetGRPC}, feeds: []string{}},
		{scopes: []string{"proxy_feeds", "HONEYPOT_DNS_FEED", "PROXY_FEEDS"}, toolsets: []Toolset{ToolsetFeeds}, feeds: []string{"PROXY_FEEDS", "HONEYPOT_DNS_FEED"}},
		{scopes: []string{"PROXY_FEEDS", "synthient:feeds"}, toolsets: []Toolset{ToolsetFeeds}},
		{scopes: []string{"mcp:tools:feeds"}, toolsets: []Toolset{ToolsetFeeds}},
		{scopes: []string{"synthient:read", "TORRENTS_FEED"}, toolsets: []Toolset{ToolsetAccount, ToolsetFeeds, ToolsetGRPC}, readOnly: true},
		{scopes: []string{"synthient:lookup", "ANONYMIZERS_FEED"}, toolsets: []Toolset{ToolsetLookup, ToolsetFeeds}, feeds: []string{"ANONYMIZERS_FEED"}},
	} {
		toolsets, readOnly, feeds := ScopeFromOAuthScopes(test.scopes)
		if !reflect.DeepEqual(toolsets, test.toolsets) || readOnly != test.readOnly || !reflect.DeepEqual(feeds, test.feeds) {
			t.Errorf("ScopeFromOAuthScopes(%v) = %#v, %t, %#v; want %#v, %t, %#v", test.scopes, toolsets, readOnly, feeds, test.toolsets, test.readOnly, test.feeds)
		}
	}
}

func TestOAuthScopesDriveTheToolSurface(t *testing.T) {
	toolsets, readOnly, feeds := ScopeFromOAuthScopes([]string{"synthient:read"})
	got := toolNames(listTools(t, connect(t, stubAPI{}, Options{Toolsets: toolsets, ReadOnly: readOnly, AllowedFeedScopes: feeds})))
	want := []string{"get_account", "get_feed_snapshot_meta", "get_grpc_schema", "list_feed_snapshots", "list_feed_streams", "sample_stream"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tools = %v", got)
	}
	toolsets, readOnly, feeds = ScopeFromOAuthScopes([]string{"HONEYPOT_ADB_FEED"})
	got = toolNames(listTools(t, connect(t, stubAPI{}, Options{Toolsets: NarrowToolsets([]Toolset{ToolsetFeeds, ToolsetGRPC}, toolsets), ReadOnly: readOnly, AllowedFeedScopes: feeds})))
	if !reflect.DeepEqual(got, []string{"get_feed_snapshot_meta", "list_feed_snapshots", "list_feed_streams"}) {
		t.Fatalf("tools = %v", got)
	}
}

func TestSchemasAreSharedAcrossServers(t *testing.T) {
	for name, build := range map[string]func() *jsonschema.Schema{
		"empty":  emptyInputSchema,
		"ips":    ipsInputSchema,
		"domain": domainInputSchema,
		"grpc":   grpcInputSchema,
	} {
		if first, second := build(), build(); first != second {
			t.Fatalf("static %s schema is reallocated", name)
		}
	}
	streams := allowedStreams([]string{"PROXY_FEEDS"})
	if first, second := feedInputSchema(feedSchemaSample, streams, 7), feedInputSchema(feedSchemaSample, streams, 7); first != second {
		t.Fatal("feed schemas are reallocated")
	}
	if feedInputSchema(feedSchemaSnapshots, streams, 7) != feedInputSchema(feedSchemaSnapshots, streams, 9) {
		t.Fatal("snapshot schemas depend on the sample timeout")
	}

	cache := mcp.NewSchemaCache()
	build := func() {
		for _, options := range []Options{
			{LegacyToolNames: true},
			{AllowedFeedScopes: []string{"PROXY_FEEDS"}, SampleTimeout: 5 * time.Second},
			{ReadOnly: true, Toolsets: []Toolset{ToolsetFeeds}},
		} {
			New(stubAPI{}, cache, options)
		}
	}
	build()
	feedEntries, cacheEntries := syncMapLen(&feedSchemaCache), schemaCacheLen(t, cache)
	for range 50 {
		build()
	}
	if got := syncMapLen(&feedSchemaCache); got != feedEntries {
		t.Fatalf("feed schema cache grew from %d to %d", feedEntries, got)
	}
	if got := schemaCacheLen(t, cache); got != cacheEntries {
		t.Fatalf("mcp.SchemaCache grew from %d to %d entries", cacheEntries, got)
	}
}

func syncMapLen(values *sync.Map) int {
	count := 0
	values.Range(func(any, any) bool { count++; return true })
	return count
}

// schemaCacheLen counts the cache's pointer-keyed entries through its
// unexported field; it skips when the SDK layout changes.
func schemaCacheLen(t *testing.T, cache *mcp.SchemaCache) int {
	t.Helper()
	field := reflect.ValueOf(cache).Elem().FieldByName("bySchema")
	if !field.IsValid() || field.Type() != reflect.TypeFor[sync.Map]() {
		t.Skip("mcp.SchemaCache layout changed")
	}
	return syncMapLen((*sync.Map)(unsafe.Pointer(field.UnsafeAddr())))
}

func TestLookupIPOutputIsCompactAndCapped(t *testing.T) {
	var ip synthientsdk.IP
	ip.Network.Asn = 64500
	ip.Network.Isp = strings.Repeat("isp ", 20)
	ip.Location.Country = "US"
	ip.Location.GeoHash = "9q8yy"
	ip.Intelligence.RiskScore = 80
	ip.Intelligence.Behavior = []string{}
	ip.Intelligence.Categories = []string{"proxy", ""}
	api := &fakeAPI{ip: ip}
	session := connect(t, api)

	output := structured(t, callTool(t, session, "lookup_ip", map[string]any{"ips": []string{"8.8.8.8"}}))
	assertCompact(t, "$", output)
	ips := output["ips"].([]any)
	first := ips[0].(map[string]any)
	if first["ip"] != "8.8.8.8" {
		t.Fatalf("ip = %#v", first["ip"])
	}
	if location := first["location"].(map[string]any); location["geo_hash"] != nil {
		t.Fatal("geo_hash was not stripped")
	}
	if _, ok := output["truncated"]; ok {
		t.Fatal("truncated set on a small response")
	}

	addresses := make([]string, maxLookupIPs)
	for index := range addresses {
		addresses[index] = "10.0." + strconv.Itoa(index/256) + "." + strconv.Itoa(index%256)
	}
	result := callTool(t, session, "lookup_ip", map[string]any{"ips": addresses})
	output = structured(t, result)
	if size := encodedSize(t, output); size > maxToolOutputBytes {
		t.Fatalf("output is %d bytes", size)
	}
	if output["truncated"] != true || output["total"] != float64(maxLookupIPs) || len(output["ips"].([]any)) >= maxLookupIPs {
		t.Fatalf("truncated=%v total=%v ips=%d", output["truncated"], output["total"], len(output["ips"].([]any)))
	}
	if !strings.Contains(resultText(result), "truncated") {
		t.Fatalf("summary does not note truncation: %q", resultText(result))
	}
}

func TestSingleOversizedIPIsTrimmedInternally(t *testing.T) {
	var ip synthientsdk.IP
	ip.Intelligence.RiskScore = 10
	for range 5000 {
		ip.Intelligence.Providers = append(ip.Intelligence.Providers, struct {
			Provider string `json:"provider"`
			Type     string `json:"type"`
			LastSeen int64  `json:"last_seen"`
		}{Provider: "provider-name", Type: "residential", LastSeen: 1700000000})
	}
	session := connect(t, &fakeAPI{ip: ip}, Options{LegacyToolNames: true})
	output := structured(t, callTool(t, session, "lookup_ip", map[string]any{"ips": []string{"192.0.2.1"}}))
	if size := encodedSize(t, output); size > maxToolOutputBytes {
		t.Fatalf("output is %d bytes", size)
	}
	first := output["ips"].([]any)[0].(map[string]any)
	if first["truncated"] != true || len(first["intelligence"].(map[string]any)["providers"].([]any)) == 0 {
		t.Fatalf("oversized address was not trimmed in place: %v", first["truncated"])
	}
	legacy := callTool(t, session, "synthient_lookup_ip", map[string]any{"ip": "192.0.2.1"})
	if size := len(resultText(legacy)); size > maxToolOutputBytes {
		t.Fatalf("legacy output is %d bytes", size)
	}
}

func TestLookupDomainOutputStripsUIDataAndIsCapped(t *testing.T) {
	var domain synthientsdk.Domain
	domain.Domain = "example.com"
	domain.Status = "active"
	domain.Stats.Events24H = 12
	domain.UniqueIPs.Value24H = 3
	domain.UniqueIPs.Sparkline24H = make([]int, 24)
	domain.HourDowHeatmap = make([][]int, 7)
	for index := range domain.HourDowHeatmap {
		domain.HourDowHeatmap[index] = make([]int, 24)
	}
	domain.TopSubdomains = append(domain.TopSubdomains, struct {
		Subdomain string `json:"subdomain"`
		Count     int    `json:"count"`
	}{Subdomain: "www", Count: 4})
	session := connect(t, &fakeAPI{domain: domain}, Options{LegacyToolNames: true})

	output := structured(t, callTool(t, session, "lookup_domain", map[string]any{"domain": "example.com"}))
	assertCompact(t, "$", output)
	if _, ok := output["hour_dow_heatmap"]; ok {
		t.Fatal("heatmap was not stripped")
	}
	if uniqueIPs := output["unique_ips"].(map[string]any); uniqueIPs["sparkline_24h"] != nil || uniqueIPs["value_24h"] != float64(3) {
		t.Fatalf("unique_ips = %#v", uniqueIPs)
	}
	for _, absent := range []string{"time_series", "geo_distribution", "recent_events", "top_ports", "activity_stats", "top_asn", "truncated"} {
		if _, ok := output[absent]; ok {
			t.Errorf("empty %s was emitted", absent)
		}
	}

	for index := range 20000 {
		domain.RecentEvents = append(domain.RecentEvents, struct {
			Timestamp       int    `json:"timestamp"`
			SourceIPMasked  string `json:"source_ip_masked"`
			TargetSubdomain string `json:"target_subdomain"`
			Port            int    `json:"port"`
			CountryCode     string `json:"country_code"`
		}{Timestamp: 1700000000 + index, SourceIPMasked: "203.0.113.x", TargetSubdomain: "api", Port: 443, CountryCode: "US"})
		domain.TimeSeries = append(domain.TimeSeries, struct {
			Date      int `json:"date"`
			Events    int `json:"events"`
			UniqueIPs int `json:"unique_ips"`
		}{Date: 1700000000 + index, Events: 1, UniqueIPs: 1})
	}
	session = connect(t, &fakeAPI{domain: domain}, Options{LegacyToolNames: true})
	output = structured(t, callTool(t, session, "lookup_domain", map[string]any{"domain": "example.com"}))
	if size := encodedSize(t, output); size > maxToolOutputBytes {
		t.Fatalf("output is %d bytes", size)
	}
	if output["truncated"] != true || output["domain"] != "example.com" || output["top_subdomains"] == nil {
		t.Fatalf("truncated=%v domain=%v top_subdomains=%v", output["truncated"], output["domain"], output["top_subdomains"])
	}
	if _, ok := output["time_series"]; !ok {
		t.Error("time_series was trimmed before recent_events was exhausted")
	}
	legacy := callTool(t, session, "synthient_lookup_domain", map[string]any{"domain": "example.com"})
	if size := len(resultText(legacy)); legacy.IsError || size > maxToolOutputBytes {
		t.Fatalf("legacy output is %d bytes (error %t)", size, legacy.IsError)
	}
}

func TestAccountOutputStripsInternalIDsAndIsCapped(t *testing.T) {
	var account synthientsdk.Account
	account.Email = "caller@example.com"
	account.Organization.ID = "org_internal"
	account.Organization.Name = "Example Org"
	account.LookupQuota.Credits = 42
	session := connect(t, &fakeAPI{account: account})

	output := structured(t, callTool(t, session, "get_account", nil))
	assertCompact(t, "$", output)
	organization := output["organization"].(map[string]any)
	if organization["id"] != nil || organization["name"] != "Example Org" {
		t.Fatalf("organization = %#v", organization)
	}
	if quota := output["lookup_quota"].(map[string]any); quota["credits"] != float64(42) || quota["resets_in"] != float64(0) {
		t.Fatalf("lookup_quota = %#v", quota)
	}
	for _, absent := range []string{"first_name", "last_name", "scopes", "truncated"} {
		if _, ok := output[absent]; ok {
			t.Errorf("empty %s was emitted", absent)
		}
	}

	for index := range 10000 {
		account.Scopes = append(account.Scopes, "SCOPE_"+strconv.Itoa(index))
	}
	output = structured(t, callTool(t, connect(t, &fakeAPI{account: account}), "get_account", nil))
	if size := encodedSize(t, output); size > maxToolOutputBytes || output["truncated"] != true {
		t.Fatalf("output is %d bytes; truncated=%v", size, output["truncated"])
	}
}

func TestFeedSnapshotOutputsAreCompactAndCapped(t *testing.T) {
	hour := 0
	page := synthientsdk.FeedSnapshotsPage{Stream: "proxies", NextCursor: "next"}
	for index := range 500 {
		page.Feeds = append(page.Feeds, synthientsdk.FeedSnapshot{
			Kind: "hourly", Date: "2026-08-14", Hour: &hour, SizeBytes: int64(index), RowCount: 10,
			Checksum: strings.Repeat("a", 64), ID: "snapshot-" + strconv.Itoa(index), DownloadPath: "/feeds/proxies/2026-08-14/" + strconv.Itoa(index) + strings.Repeat("x", 80),
		})
	}
	meta := synthientsdk.FeedSnapshotMeta{Stream: "proxies", Kind: "hourly", ID: "snapshot", Format: "parquet", Rows: 10, Size: 100}
	for index := range 5000 {
		meta.Schema.Fields = append(meta.Schema.Fields, struct {
			Name string `json:"name"`
			Type string `json:"type"`
		}{Name: "field_" + strconv.Itoa(index), Type: "string"})
	}
	session := connect(t, &fakeAPI{page: page, meta: meta})

	result := callTool(t, session, "list_feed_snapshots", map[string]any{"stream": "proxies", "limit": 500})
	output := structured(t, result)
	assertCompact(t, "$", output)
	if size := encodedSize(t, output); size > maxToolOutputBytes || output["truncated"] != true || len(output["feeds"].([]any)) >= 500 {
		t.Fatalf("output is %d bytes; truncated=%v", size, output["truncated"])
	}
	if !strings.Contains(resultText(result), "truncated") {
		t.Fatalf("summary = %q", resultText(result))
	}

	output = structured(t, callTool(t, session, "get_feed_snapshot_meta", map[string]any{"stream": "proxies", "date": "2026-08-14/3"}))
	assertCompact(t, "$", output)
	if size := encodedSize(t, output); size > maxToolOutputBytes || output["truncated"] != true {
		t.Fatalf("output is %d bytes; truncated=%v", size, output["truncated"])
	}
	if output["created_at"] != nil || output["checksum"] != nil {
		t.Fatal("empty metadata was emitted")
	}

	output = structured(t, callTool(t, connect(t, &fakeAPI{}), "list_feed_snapshots", map[string]any{"stream": "proxies"}))
	if feeds, ok := output["feeds"].([]any); !ok || len(feeds) != 0 || output["next_cursor"] != nil {
		t.Fatalf("empty page = %#v", output)
	}
}

func TestSampleStreamCompactsEventsAndIsCapped(t *testing.T) {
	events := []map[string]any{
		{"ip": "192.0.2.1", "empty": "", "none": nil, "list": []any{}, "nested": map[string]any{"gone": nil, "kept": 1.0, "deeper": map[string]any{"x": ""}}, "array": []any{map[string]any{"a": nil, "b": "c"}}},
		{"none": nil},
	}
	api := &fakeAPI{events: events}
	output := structured(t, callTool(t, connect(t, api), "sample_stream", map[string]any{"stream": "proxies"}))
	assertCompact(t, "$", output)
	got := output["events"].([]any)
	want := []any{map[string]any{"ip": "192.0.2.1", "nested": map[string]any{"kept": 1.0}, "array": []any{map[string]any{"b": "c"}}}}
	if !reflect.DeepEqual(got, want) || output["count"] != float64(1) {
		t.Fatalf("events = %#v; count = %v", got, output["count"])
	}
	if api.sampleLimit != maxToolOutputBytes-sampleEnvelopeBytes {
		t.Fatalf("backend budget = %d", api.sampleLimit)
	}

	var large []map[string]any
	for index := range 50 {
		large = append(large, map[string]any{"index": float64(index), "payload": strings.Repeat("p", 4096)})
	}
	output = structured(t, callTool(t, connect(t, &fakeAPI{events: large}), "sample_stream", map[string]any{"stream": "proxies", "count": 50}))
	if size := encodedSize(t, output); size > maxToolOutputBytes-sampleEnvelopeBytes || output["truncated"] != true {
		t.Fatalf("output is %d bytes; truncated=%v", size, output["truncated"])
	}
	if count := output["count"].(float64); int(count) != len(output["events"].([]any)) {
		t.Fatalf("count %v does not match events", count)
	}
}

func TestGRPCSchemaOutputIsCompact(t *testing.T) {
	output := structured(t, callTool(t, connect(t, &fakeAPI{}), "get_grpc_schema", nil))
	assertCompact(t, "$", output)
	if _, ok := output["descriptor_json"]; ok {
		t.Fatal("descriptor_json emitted without include_descriptor")
	}
	if _, ok := output["symbols"]; ok {
		t.Fatal("empty symbols emitted")
	}

	huge := &descriptorpb.FileDescriptorProto{Name: stringPointer(strings.Repeat("n", maxToolOutputBytes/2))}
	api := &fakeAPI{schema: synthientsdk.GRPCSchemaResult{DescriptorSet: &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{huge}}}}
	result := callTool(t, connect(t, api), "get_grpc_schema", map[string]any{"include_descriptor": true})
	if !result.IsError || !strings.Contains(resultText(result), "64 KiB") {
		t.Fatalf("oversized descriptor result = %q", resultText(result))
	}
}

func TestCompactEventValue(t *testing.T) {
	for _, test := range []struct {
		in   any
		want any
		keep bool
	}{
		{in: nil, keep: false},
		{in: "", want: "", keep: false},
		{in: 0.0, want: 0.0, keep: true},
		{in: false, want: false, keep: true},
		{in: []any{}, want: []any{}, keep: false},
		{in: map[string]any{"a": map[string]any{"b": nil}}, want: map[string]any{}, keep: false},
		{in: []any{nil, "x"}, want: []any{nil, "x"}, keep: true},
	} {
		got, keep := compactEventValue(test.in)
		if keep != test.keep || (keep && !reflect.DeepEqual(got, test.want)) {
			t.Errorf("compactEventValue(%#v) = %#v, %t", test.in, got, keep)
		}
	}
}
