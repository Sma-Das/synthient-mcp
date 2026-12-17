package mcpserver

import (
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
)

// Input schemas are package-level singletons. mcp.SchemaCache keys provided
// schemas by pointer identity, and the HTTP transport builds a fresh server
// per request, so allocating a schema per request would grow the cache
// without bound. Schemas that depend on per-caller options live in
// feedSchemaCache, whose key space is finite.
var (
	schemaEmpty  = objectInputSchema(nil, nil)
	schemaIPs    = buildIPsInputSchema()
	schemaIP     = objectInputSchema(map[string]*jsonschema.Schema{"ip": ipStringSchema()}, []string{"ip"})
	schemaDomain = buildDomainInputSchema()
	schemaGRPC   = buildGRPCSchemaInputSchema()
)

func emptyInputSchema() *jsonschema.Schema  { return schemaEmpty }
func ipsInputSchema() *jsonschema.Schema    { return schemaIPs }
func ipInputSchema() *jsonschema.Schema     { return schemaIP }
func domainInputSchema() *jsonschema.Schema { return schemaDomain }
func grpcInputSchema() *jsonschema.Schema   { return schemaGRPC }

func buildIPsInputSchema() *jsonschema.Schema {
	return objectInputSchema(map[string]*jsonschema.Schema{
		"ips": {Type: "array", Items: ipStringSchema(), MinItems: intPointer(1), MaxItems: intPointer(maxLookupIPs), Description: "IPv4 or IPv6 addresses to enrich"},
	}, []string{"ips"})
}

func buildDomainInputSchema() *jsonschema.Schema {
	return objectInputSchema(map[string]*jsonschema.Schema{
		"domain": {Type: "string", MinLength: intPointer(1), MaxLength: intPointer(254), Pattern: `^[A-Za-z0-9.-]+$`, Description: "ASCII or punycode domain name, such as example.com"},
	}, []string{"domain"})
}

func buildGRPCSchemaInputSchema() *jsonschema.Schema {
	return objectInputSchema(map[string]*jsonschema.Schema{
		"symbols": {
			Type:        "array",
			MaxItems:    intPointer(25),
			Description: "Fully-qualified service or message names; omit to list exposed services",
			Items:       &jsonschema.Schema{Type: "string", MinLength: intPointer(1), MaxLength: intPointer(256), Pattern: `^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`},
		},
		"include_descriptor": {Type: "boolean", Description: "Also return the descriptor set as protobuf JSON"},
	}, nil)
}

func ipStringSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", MinLength: intPointer(2), MaxLength: intPointer(45), Pattern: `^[0-9A-Fa-f:.]+$`, Description: "IPv4 or IPv6 address"}
}

func objectInputSchema(properties map[string]*jsonschema.Schema, required []string) *jsonschema.Schema {
	if properties == nil {
		properties = map[string]*jsonschema.Schema{}
	}
	return &jsonschema.Schema{Type: "object", Properties: properties, Required: required, AdditionalProperties: rejectSchema()}
}

// rejectSchema is the JSON Schema false value; jsonschema-go marshals it as
// false, so additionalProperties renders as false.
func rejectSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Not: &jsonschema.Schema{}}
}

func intPointer(value int) *int { return &value }

type feedSchemaKind uint8

const (
	feedSchemaSnapshots feedSchemaKind = iota
	feedSchemaMeta
	feedSchemaSample
)

// feedSchemaKey identifies a feed input schema. streams is a bitmask over
// feedStreams and maxTimeout is the effective sample timeout cap (zero for
// the snapshot tools), so the key space, and therefore the cache, is bounded
// by 3 × 2^len(feedStreams) × maxSampleTimeoutLimit entries.
type feedSchemaKey struct {
	kind       feedSchemaKind
	streams    streamSet
	maxTimeout int
}

var feedSchemaCache sync.Map // feedSchemaKey -> *jsonschema.Schema

func feedInputSchema(kind feedSchemaKind, streams streamSet, maxTimeout int) *jsonschema.Schema {
	if kind != feedSchemaSample {
		maxTimeout = 0
	}
	key := feedSchemaKey{kind: kind, streams: streams, maxTimeout: maxTimeout}
	if cached, ok := feedSchemaCache.Load(key); ok {
		return cached.(*jsonschema.Schema)
	}
	var schema *jsonschema.Schema
	switch kind {
	case feedSchemaSnapshots:
		schema = objectInputSchema(map[string]*jsonschema.Schema{
			"stream": streamEnumSchema(streams, "Feed stream name"),
			"limit":  {Type: "integer", Minimum: floatPointer(1), Maximum: floatPointer(maxSnapshotLimit), Description: "Page size; defaults to 100"},
			"cursor": {Type: "string", MinLength: intPointer(1), MaxLength: intPointer(maxCursorLength), Description: "next_cursor from the previous page"},
		}, []string{"stream"})
	case feedSchemaMeta:
		schema = objectInputSchema(map[string]*jsonschema.Schema{
			"stream": streamEnumSchema(streams, "Feed stream name"),
			"date": {
				Type:        "string",
				MinLength:   intPointer(6),
				MaxLength:   intPointer(13),
				Pattern:     `^(latest|[0-9]{4}-[0-9]{2}-[0-9]{2}(/([0-9]|1[0-9]|2[0-3]))?)$`,
				Description: "latest, YYYY-MM-DD for a daily rollup, or YYYY-MM-DD/H for an hourly snapshot (hour 0-23, unpadded)",
			},
		}, []string{"stream", "date"})
	case feedSchemaSample:
		schema = objectInputSchema(map[string]*jsonschema.Schema{
			"stream":          streamEnumSchema(streams, "Live feed stream name"),
			"count":           {Type: "integer", Minimum: floatPointer(1), Maximum: floatPointer(maxSampleCount), Description: "Matching events to collect; defaults to 10"},
			"timeout_seconds": {Type: "integer", Minimum: floatPointer(1), Maximum: floatPointer(float64(maxTimeout)), Description: "Collection deadline; defaults to 10 or the cap, whichever is lower"},
			"filters": {
				Type:                 "object",
				MaxProperties:        intPointer(maxSampleFilters),
				PropertyNames:        &jsonschema.Schema{Type: "string", MinLength: intPointer(1), MaxLength: intPointer(128), Pattern: `^[A-Za-z0-9_.-]+$`},
				AdditionalProperties: &jsonschema.Schema{Type: "string", MaxLength: intPointer(256)},
				Description:          "Exact-match field filters; nested fields use dot notation",
			},
		}, []string{"stream"})
	default:
		panic("mcpserver: unknown feed schema kind")
	}
	actual, _ := feedSchemaCache.LoadOrStore(key, schema)
	return actual.(*jsonschema.Schema)
}

func streamEnumSchema(streams streamSet, description string) *jsonschema.Schema {
	names := streams.names()
	enum := make([]any, len(names))
	for index, name := range names {
		enum[index] = name
	}
	return &jsonschema.Schema{Type: "string", Enum: enum, Description: description}
}

func floatPointer(value float64) *float64 { return &value }
