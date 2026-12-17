package httpserver

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/Sma-Das/synthient-mcp/go/internal/config"
	"github.com/Sma-Das/synthient-mcp/go/internal/mcpserver"
)

// Query parameters a caller may add to the /mcp URL to narrow its own tool
// surface. They can only hide tools, never expose more than the server
// configuration and the caller's OAuth scopes allow.
const (
	queryReadOnly = "read_only"
	queryToolsets = "toolsets"
)

const supportedQueryParameters = queryReadOnly + ", " + queryToolsets

// queryNarrowing is a caller's validated /mcp query narrowing. A nil
// toolsets slice leaves toolsets unrestricted.
type queryNarrowing struct {
	toolsets []mcpserver.Toolset
	readOnly bool
}

type queryNarrowingKey struct{}

// narrowFromQuery validates the /mcp query string once and stores the result
// in the request context. Unknown, duplicate, or malformed parameters fail
// with 400 before the request reaches MCP or Synthient, so a typo such as
// ?readonly=true is never silently ignored.
func narrowFromQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		narrowing, err := parseQueryNarrowing(request.URL.RawQuery)
		if err != nil {
			writeError(response, http.StatusBadRequest, err.Error())
			return
		}
		ctx := context.WithValue(request.Context(), queryNarrowingKey{}, narrowing)
		next.ServeHTTP(response, request.WithContext(ctx))
	})
}

type queryError string

func (err queryError) Error() string { return string(err) }

func parseQueryNarrowing(rawQuery string) (queryNarrowing, error) {
	var narrowing queryNarrowing
	if rawQuery == "" {
		return narrowing, nil
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return narrowing, queryError("The /mcp query string is malformed; supported query parameters: " + supportedQueryParameters + ".")
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		entries := values[key]
		if key != queryReadOnly && key != queryToolsets {
			return narrowing, queryError("Unsupported query parameter " + quoteBounded(key) + "; supported query parameters: " + supportedQueryParameters + ".")
		}
		if len(entries) != 1 {
			return narrowing, queryError("Query parameter " + key + " must appear at most once.")
		}
	}
	if entries, ok := values[queryReadOnly]; ok {
		switch {
		case strings.EqualFold(entries[0], "true"):
			narrowing.readOnly = true
		case strings.EqualFold(entries[0], "false"):
		default:
			return narrowing, queryError("Query parameter read_only must be true or false.")
		}
	}
	if entries, ok := values[queryToolsets]; ok {
		toolsets, err := mcpserver.ParseToolsets(entries[0])
		if err != nil {
			return narrowing, queryError("Query parameter toolsets is invalid: " + boundedText(err.Error()) + ".")
		}
		narrowing.toolsets = toolsets
	}
	return narrowing, nil
}

// callerOptions composes the server configuration, the caller's OAuth
// scopes, and the caller's query narrowing. Each layer can only narrow.
func callerOptions(cfg config.Config, request *http.Request) mcpserver.Options {
	toolsets := cfg.EnabledToolsets
	readOnly := cfg.ReadOnly
	feedScopes := cfg.AllowedFeedScopes

	if cfg.AuthMode == "oauth" {
		if token := auth.TokenInfoFromContext(request.Context()); token != nil {
			tokenToolsets, tokenReadOnly, tokenFeedScopes := mcpserver.ScopeFromOAuthScopes(token.Scopes)
			toolsets = mcpserver.NarrowToolsets(toolsets, tokenToolsets)
			readOnly = readOnly || tokenReadOnly
			feedScopes = mcpserver.NarrowFeedScopes(feedScopes, tokenFeedScopes)
		}
	}

	if narrowing, ok := request.Context().Value(queryNarrowingKey{}).(queryNarrowing); ok {
		toolsets = mcpserver.NarrowToolsets(toolsets, narrowing.toolsets)
		readOnly = readOnly || narrowing.readOnly
	}

	return mcpserver.Options{
		LegacyToolNames:   cfg.LegacyToolNames,
		SampleTimeout:     cfg.StreamTimeout,
		ReadOnly:          readOnly,
		Toolsets:          toolsets,
		AllowedFeedScopes: feedScopes,
	}
}

// quoteBounded quotes caller-supplied text for an error message, truncating
// it so a long query cannot inflate the response.
func quoteBounded(value string) string {
	const limit = 64
	if len(value) > limit {
		value = value[:limit] + "..."
	}
	return `"` + strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' {
			return '?'
		}
		return r
	}, value) + `"`
}

func boundedText(value string) string {
	const limit = 256
	if len(value) > limit {
		return value[:limit] + "..."
	}
	return value
}
