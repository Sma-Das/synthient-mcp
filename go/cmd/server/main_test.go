package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Sma-Das/synthient-mcp/go/internal/config"
	"github.com/Sma-Das/synthient-mcp/go/internal/mcpserver"
)

func TestServeWaitsForInflightRequestDuringShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		response.WriteHeader(http.StatusNoContent)
	})}
	ctx, cancel := context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	serveResult := make(chan error, 1)
	go func() {
		serveResult <- serve(ctx, server, listener, time.Second, logger)
	}()

	requestResult := make(chan error, 1)
	go func() {
		response, err := http.Get("http://" + listener.Addr().String())
		if err == nil {
			response.Body.Close()
		}
		requestResult <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-serveResult:
		t.Fatalf("serve returned before request drained: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-requestResult; err != nil {
		t.Fatal(err)
	}
	if err := <-serveResult; err != nil {
		t.Fatal(err)
	}
}

func TestStdioRequiresAPIKey(t *testing.T) {
	t.Setenv("SYNTHIENT_API_KEY", "")
	if err := runStdioCommand(nil); err == nil || !strings.Contains(err.Error(), "SYNTHIENT_API_KEY") {
		t.Fatalf("error = %v", err)
	}
}

func TestStdioRejectsInvalidFlagsBeforeReadingConfiguration(t *testing.T) {
	t.Setenv("SYNTHIENT_API_KEY", "")
	if err := runStdioCommand([]string{"--toolsets=bogus"}); err == nil || !strings.Contains(err.Error(), "unknown toolset") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseStdioFlags(t *testing.T) {
	parsed, err := parseStdioFlags(nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.readOnly || parsed.toolsets != nil || parsed.feedScopes != nil {
		t.Fatalf("defaults = %+v", parsed)
	}

	parsed, err = parseStdioFlags([]string{"--read-only", "--toolsets=Feeds, account", "--feed-scopes", "proxy_feeds,HONEYPOT_DNS_FEED"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.readOnly ||
		!reflect.DeepEqual(parsed.toolsets, []mcpserver.Toolset{mcpserver.ToolsetFeeds, mcpserver.ToolsetAccount}) ||
		!reflect.DeepEqual(parsed.feedScopes, []string{"PROXY_FEEDS", "HONEYPOT_DNS_FEED"}) {
		t.Fatalf("parsed = %+v", parsed)
	}

	if parsed, err = parseStdioFlags([]string{"--read-only=false"}, io.Discard); err != nil || parsed.readOnly {
		t.Fatalf("parsed=%+v error=%v", parsed, err)
	}
}

func TestParseStdioFlagsFailsClosed(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--readonly"}, "not defined"},
		{[]string{"--toolset=lookup"}, "not defined"},
		{[]string{"--toolsets=bogus"}, "unknown toolset"},
		{[]string{"--toolsets="}, "must not be empty"},
		{[]string{"--toolsets=account,,feeds"}, "empty entries"},
		{[]string{"--toolsets"}, "needs an argument"},
		{[]string{"--feed-scopes=proxies"}, "unknown feed scope"},
		{[]string{"--feed-scopes="}, "must not be empty"},
		{[]string{"--toolsets=account", "--toolsets=feeds"}, "only once"},
		{[]string{"--feed-scopes=PROXY_FEEDS", "--feed-scopes=TORRENTS_FEED"}, "only once"},
		{[]string{"--read-only=maybe"}, "invalid boolean"},
		{[]string{"extra"}, "unexpected argument"},
		{[]string{"--read-only", "extra"}, "unexpected argument"},
	} {
		var output strings.Builder
		_, err := parseStdioFlags(test.args, &output)
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: error = %v; want %q", test.args, err, test.want)
		}
	}
	var output strings.Builder
	if _, err := parseStdioFlags([]string{"--help"}, &output); !errors.Is(err, flag.ErrHelp) || !strings.Contains(output.String(), "--feed-scopes") {
		t.Fatalf("help error=%v output=%q", err, output.String())
	}
}

func TestStdioFlagsOnlyNarrowConfiguration(t *testing.T) {
	for _, test := range []struct {
		name string
		cfg  config.Config
		args []string
		want mcpserver.Options
	}{
		{
			name: "no flags keep configuration",
			cfg:  config.Config{EnabledToolsets: []mcpserver.Toolset{mcpserver.ToolsetAccount}, ReadOnly: true, AllowedFeedScopes: []string{"PROXY_FEEDS"}, LegacyToolNames: true, StreamTimeout: 5 * time.Second},
			want: mcpserver.Options{Toolsets: []mcpserver.Toolset{mcpserver.ToolsetAccount}, ReadOnly: true, AllowedFeedScopes: []string{"PROXY_FEEDS"}, LegacyToolNames: true, SampleTimeout: 5 * time.Second},
		},
		{
			name: "flags narrow unrestricted configuration",
			args: []string{"--read-only", "--toolsets=feeds,lookup", "--feed-scopes=HONEYPOT_DNS_FEED"},
			want: mcpserver.Options{Toolsets: []mcpserver.Toolset{mcpserver.ToolsetFeeds, mcpserver.ToolsetLookup}, ReadOnly: true, AllowedFeedScopes: []string{"HONEYPOT_DNS_FEED"}},
		},
		{
			name: "flags cannot widen configuration",
			cfg:  config.Config{EnabledToolsets: []mcpserver.Toolset{mcpserver.ToolsetFeeds}, ReadOnly: true, AllowedFeedScopes: []string{"PROXY_FEEDS"}},
			args: []string{"--read-only=false", "--toolsets=account,lookup,feeds,grpc", "--feed-scopes=PROXY_FEEDS,TORRENTS_FEED"},
			want: mcpserver.Options{Toolsets: []mcpserver.Toolset{mcpserver.ToolsetFeeds}, ReadOnly: true, AllowedFeedScopes: []string{"PROXY_FEEDS"}},
		},
		{
			name: "disjoint flags expose nothing",
			cfg:  config.Config{EnabledToolsets: []mcpserver.Toolset{mcpserver.ToolsetAccount}, AllowedFeedScopes: []string{"PROXY_FEEDS"}},
			args: []string{"--toolsets=grpc", "--feed-scopes=TORRENTS_FEED"},
			want: mcpserver.Options{Toolsets: []mcpserver.Toolset{}, AllowedFeedScopes: []string{}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			parsed, err := parseStdioFlags(test.args, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if got := stdioOptions(parsed.narrow(test.cfg)); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("options = %+v; want %+v", got, test.want)
			}
		})
	}
}

func TestHealthcheckHostFollowsBindAddress(t *testing.T) {
	for bind, want := range map[string]string{
		"":          "127.0.0.1",
		"0.0.0.0":   "127.0.0.1",
		"localhost": "localhost",
		"::":        "::1",
		"[::]":      "::1",
		"::1":       "::1",
		"10.1.2.3":  "10.1.2.3",
	} {
		if got := healthcheckHost(bind); got != want {
			t.Errorf("healthcheckHost(%q) = %q; want %q", bind, got, want)
		}
	}
}
