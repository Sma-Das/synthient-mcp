# Synthient MCP Server in Go — IP, Domain, and Threat Intelligence

[![Go](https://img.shields.io/badge/Go-1.26.11%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Model Context Protocol](https://img.shields.io/badge/MCP-2026--07--28-6f42c1)](https://modelcontextprotocol.io/)
[![CI](https://github.com/Sma-Das/synthient-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/Sma-Das/synthient-mcp/actions/workflows/ci.yml)
[![Docker pulls](https://img.shields.io/docker/pulls/smadas/synthient-mcp?logo=docker)](https://hub.docker.com/r/smadas/synthient-mcp)
[![GitHub release](https://img.shields.io/github/v/release/Sma-Das/synthient-mcp?sort=semver)](https://github.com/Sma-Das/synthient-mcp/releases/latest)
[![License: Apache-2.0](https://img.shields.io/badge/License-Apache--2.0-yellow.svg)](LICENSE)

A production-oriented, Dockerized **Synthient MCP server written in Go**. Connect an MCP-compatible AI assistant or security automation workflow to the [Synthient](https://synthient.com/) intelligence API for account usage, IPv4 and IPv6 enrichment, domain honeypot intelligence, historical feed snapshots, bounded live threat-feed samples, and gRPC schema discovery.

This is an independent, community-maintained project. It is not an official Synthient product and is not affiliated with or endorsed by Synthient.

Release container images are published on [Docker Hub as `smadas/synthient-mcp`](https://hub.docker.com/r/smadas/synthient-mcp).

The server uses the official MCP Go SDK and currently negotiates protocol `2026-07-28`. It supports local stdio, per-caller API keys over HTTP, and standards-based OAuth protection for managed remote deployments.

## Why use this Synthient MCP server?

- **Broad intelligence coverage:** account quota, batch IP enrichment, domain intelligence, snapshot catalogs, live-feed samples, and protobuf schema inspection.
- **Native Go binary:** fast startup, low runtime overhead, and checksummed releases for Linux, macOS, and Windows.
- **Current MCP transports:** local stdio and stateless Streamable HTTP through the official MCP Go SDK.
- **IPv4 and IPv6 batching:** enrich up to 1,000 validated addresses in one tool call with discounted batch billing.
- **Security-focused deployment:** bounded requests and streams, credential redaction, strict origin handling, non-root containers, OAuth support, and per-principal limits.
- **LLM-friendly results:** typed structured content plus concise text summaries, with optional legacy tool aliases for client migrations.

## Security model

- In API-key mode, the service forwards the caller's `x-api-key` only to the configured Synthient origin and refuses upstream redirects.
- In OAuth mode, MCP access tokens are audience-validated and never passed through; the server uses a separate Synthient credential.
- The gRPC reflection endpoint is fixed by server configuration, uses TLS, and cannot be overridden by MCP callers.
- IP and domain path inputs are validated, canonicalized, and escaped before upstream requests.
- Credential-shaped fields and the literal caller key are removed from upstream results and errors.
- Host and browser-Origin checks protect the MCP endpoint. Caller-IP forwarding is disabled by default and trusts proxy headers only when explicitly enabled with configured proxy CIDRs.
- Request bodies, headers, upstream duration, live-stream duration, response size, request rate, and concurrent work are bounded.
- The image runs as a non-root user from a `scratch` base. The Compose file and the quick-start command also drop all capabilities and mount the root filesystem read-only.
- JSON-RPC batch requests are rejected, so every tool call consumes its own concurrency slot and rate-limit unit.

API-key mode is intended for loopback and controlled self-hosting. Public deployments should use OAuth mode or an authenticated gateway, TLS, network restrictions, and an edge rate limit in addition to the server's per-principal limit. Host validation is not network access control.

## Docker Hub quick start

Run the published [`smadas/synthient-mcp` Docker image](https://hub.docker.com/r/smadas/synthient-mcp) on loopback only:

```bash
docker pull smadas/synthient-mcp:latest
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  -p 127.0.0.1:3000:3000 smadas/synthient-mcp:latest
```

The image already runs as a non-root user; the flags above add the read-only root filesystem, dropped capabilities, and no-new-privileges settings that `compose.yaml` applies.

For reproducible production deployment, pin the image digest shown by the release workflow rather than relying on a mutable tag.

Build from source:

```bash
docker compose up --build
```

The Compose configuration publishes on `127.0.0.1:3000` by default. Once running:

| URL | Purpose |
| --- | --- |
| `http://localhost:3000/mcp` | MCP Streamable HTTP endpoint |
| `http://localhost:3000/healthz` | Liveness and build identity |
| `http://localhost:3000/metrics` | Optional low-cardinality metrics |

## HTTP client configuration

Store the Synthient key in the MCP client's environment or secret store:

```bash
export SYNTHIENT_API_KEY='your-synthient-api-key'
```

Then configure the client to send it with every MCP request:

```json
{
  "mcpServers": {
    "synthient": {
      "type": "http",
      "url": "http://localhost:3000/mcp",
      "headers": {
        "x-api-key": "${SYNTHIENT_API_KEY}"
      }
    }
  }
}
```

Environment-variable expansion is performed by the MCP client. If the client does not support this syntax, use its native secret store. In the default `AUTH_MODE=api_key`, the server deliberately ignores a server-side `SYNTHIENT_API_KEY`.

## Local stdio

Build the binary, store the key in the launcher's environment, and run:

```bash
make binary
SYNTHIENT_API_KEY='your-synthient-api-key' ./go/synthient-mcp stdio
```

Example MCP configuration:

```json
{
  "mcpServers": {
    "synthient": {
      "command": "/absolute/path/to/synthient-mcp",
      "args": ["stdio"],
      "env": { "SYNTHIENT_API_KEY": "${SYNTHIENT_API_KEY}" }
    }
  }
}
```

Add `--read-only`, `--toolsets=<csv>`, or `--feed-scopes=<csv>` after `stdio` to narrow the tools; see [Per-caller scoping and narrowing](#per-caller-scoping-and-narrowing).

The stdio transport reads credentials from the environment, writes only MCP protocol messages to stdout, and uses the same tools, validation, timeouts, and endpoint restrictions as HTTP.

## OAuth-protected HTTP

Set `AUTH_MODE=oauth` for a managed remote deployment. The server validates JWT signatures through the configured JWKS endpoint, issuer, audience, expiration, subject, and required scopes. It publishes RFC 9728 Protected Resource Metadata and returns its URL in `WWW-Authenticate` challenges so compatible MCP clients can discover the authorization server.

Access tokens must be JWTs signed with an asymmetric algorithm (`RS256`/`384`/`512`, `PS256`/`384`/`512`, `ES256`/`384`/`512`, or `EdDSA`). Set `OAUTH_AUDIENCE` to a value that only access tokens for this resource carry, normally `MCP_RESOURCE_URL`. The verifier does not inspect the token type, so an audience shared with ID tokens or other APIs would let those tokens through. Opaque tokens that require introspection are not supported.

JWKS fetches have their own 10-second deadline and a 1 MiB response cap, and each token verification is bounded to 5 seconds. A stalled identity provider therefore fails requests quickly and does not hold MCP request slots.

OAuth access tokens and Synthient credentials are deliberately separate. `SYNTHIENT_API_KEY` is a server-side downstream credential only in this mode and is never derived from or replaced by the inbound bearer token.

## Tools and metering

| Tool | Synthient endpoint | Behavior |
| --- | --- | --- |
| `get_account` | `GET /api/v4/account/me` | Reads account ownership, scopes, credits, and reset timing; credential fields are omitted |
| `lookup_ip` | `GET /api/v4/lookup/ip/{ip}` or `POST /api/v4/lookup/ips` | Enriches 1–1,000 validated addresses, using discounted batch billing for multiple addresses |
| `lookup_domain` | `GET /api/v4/lookup/domain/{domain}` | Retrieves Helios domain intelligence and consumes lookup credit |
| `list_feed_streams` | local catalog | Lists the feed streams the caller may use, with live availability and required scopes; no network call |
| `list_feed_snapshots` | `GET /api/v4/feeds/.../export` | Lists daily and hourly Parquet snapshots with bounded cursor pagination |
| `get_feed_snapshot_meta` | `GET /api/v4/feeds/.../export/{date}/meta` | Reads checksum, size, rows, and Parquet schema for one validated snapshot |
| `sample_stream` | `GET /api/v4/feeds/.../stream` | Returns at most 50 filtered events, 64 KiB of output, or `STREAM_TIMEOUT_MS` (15 s by default) of live data |
| `get_grpc_schema` | Synthient gRPC reflection | Returns a bounded service summary; descriptor JSON is optional and counts toward the 64 KiB cap |

Every tool declares all four MCP annotations, and none is destructive (`destructiveHint: false`). `lookup_ip` and `lookup_domain` are metered, so they are marked `readOnlyHint: false` and `idempotentHint: false`; every other tool is `readOnlyHint: true` and `idempotentHint: true`. `list_feed_streams` reads a local catalog and is the only tool with `openWorldHint: false`.

Tool names and response shapes follow Synthient's official MCP contract. Lookup tools are advertised conservatively as metered, non-idempotent operations so MCP clients do not assume that automatic retries are cost-free. The server never retries a lookup itself. Go's HTTP client may resend a single-address or domain `GET` once, if a reused upstream connection drops before any response arrives, so in that rare case Synthient could meter one lookup twice. Results use the official typed Synthient SDK models and include structured content plus a useful short text summary.

Existing clients that used this project's pre-contract names can set `LEGACY_TOOL_NAMES=true` temporarily. This adds `synthient_account`, `synthient_lookup_ip`, `synthient_lookup_ips`, and `synthient_lookup_domain` as aliases; it does not replace the canonical tools. As in v0.1, the aliases return the JSON payload as their text content, so clients that parse the text keep working. Leave it disabled for new installations because duplicate tools add model-selection ambiguity. Remove the flag after migrating client prompts and allowlists.

Structured results omit null, empty, internal-identifier, and UI-only fields, and every tool's output is capped at 64 KiB. Output that would exceed the cap is trimmed and marked `truncated: true`; output that cannot be trimmed to fit returns a tool error instead of an oversized result.

The server deliberately does not expose snapshot downloads as MCP results. Parquet files are too large for model context; use Synthient's official CLI for download and checksum verification.

## Per-caller scoping and narrowing

The tool surface can be narrowed at three layers. Each layer can only hide tools, never expose a tool that an earlier layer hid, and hidden tools are not registered at all, so calling one fails without reaching Synthient.

1. **Server configuration** sets the widest surface for every caller: `ENABLED_TOOLSETS` (comma-separated `account`, `lookup`, `feeds`, `grpc`), `READ_ONLY=true` to hide the metered lookups, and `SYNTHIENT_FEED_SCOPES` (for example `PROXY_FEEDS,HONEYPOT_DNS_FEED`) to limit feed tools to those streams. Empty values mean unrestricted; invalid names stop the server at startup.
2. **OAuth scopes** (in `AUTH_MODE=oauth`) narrow per token. `synthient:account`, `synthient:lookup`, `synthient:feeds`, and `synthient:grpc` each grant one toolset; `synthient:read` grants account, feeds, and gRPC without lookups. Individual Synthient feed scopes such as `PROXY_FEEDS` or `HONEYPOT_DNS_FEED` grant the feed tools for those streams only. A token with none of these scopes, for example only `mcp:tools`, keeps the server-configured surface. Protected Resource Metadata advertises these scopes in `scopes_supported` alongside `OAUTH_REQUIRED_SCOPES`.
3. **Request query parameters** on the HTTP endpoint narrow one connection: `/mcp?read_only=true` hides lookups and `/mcp?toolsets=account,feeds` keeps only those toolsets. `read_only` accepts only `true` or `false`. Unknown parameters (such as `?readonly=true`), repeated parameters, and invalid or empty values return HTTP 400 before any MCP or Synthient work happens, so a typo never silently leaves tools exposed.

Stdio sessions accept the same narrowing as flags, applied on top of the environment configuration:

```bash
SYNTHIENT_API_KEY='your-synthient-api-key' ./go/synthient-mcp stdio --read-only --toolsets=account,feeds --feed-scopes=PROXY_FEEDS
```

Unknown flags, repeated list flags, invalid values, and extra arguments are rejected.

Feed tools appear only when at least one allowed stream remains, and `sample_stream` only when an allowed stream supports live sampling, so `HONEYPOT_DNS_FEED` alone exposes the snapshot tools without `sample_stream`. The server `instructions` returned at initialization describe only the tools this caller can use, and mention lookup metering only when a lookup tool is exposed.

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `HOST` | `127.0.0.1` (`0.0.0.0` in the image) | Application listen address |
| `PORT` | `3000` | Application listen port |
| `ALLOWED_HOSTS` | `localhost,127.0.0.1,[::1]` | Comma-separated Host-header names |
| `ALLOWED_ORIGINS` | empty | Exact trusted cross-origins, including scheme and optional port; same-origin requests remain allowed |
| `TRUST_PROXY_HOPS` | `0` | Number of trusted hops removed from the right of the forwarding chain |
| `TRUSTED_PROXY_CIDRS` | empty | Required CIDRs for every trusted hop when `TRUST_PROXY_HOPS` is nonzero |
| `FORWARD_CLIENT_IP` | `false` | Forward the canonical caller IP to Synthient; enable only when required |
| `CORS_ENABLED` | `false` | Return exact-origin CORS headers and credential-free preflight responses for `ALLOWED_ORIGINS` |
| `REQUEST_TIMEOUT_MS` | `15000` | Upstream timeout, from 100 to 120,000 ms |
| `STREAM_TIMEOUT_MS` | `15000` | Maximum live-sample deadline, from 1,000 to 30,000 ms |
| `READ_TIMEOUT_MS` | longest operation timeout + 5 seconds | Complete inbound-request timeout |
| `WRITE_TIMEOUT_MS` | longest operation timeout + 5 seconds | Complete response-write timeout; must exceed `STREAM_TIMEOUT_MS` |
| `IDLE_TIMEOUT_MS` | `60000` | HTTP keep-alive idle timeout |
| `SHUTDOWN_TIMEOUT_MS` | `10000` | Graceful-drain deadline |
| `MAX_HEADER_BYTES` | `32768` | Maximum inbound HTTP header size |
| `MAX_CONCURRENT_REQUESTS` | `8` | Maximum simultaneous authenticated MCP requests |
| `MAX_CONCURRENT_PER_PRINCIPAL` | `2` | Per-API-key or per-OAuth-subject concurrency ceiling |
| `MAX_REQUESTS_PER_MINUTE` | `120` | Per-principal fixed-window request limit; `0` disables it |
| `LEGACY_TOOL_NAMES` | `false` | Add four pre-contract compatibility aliases alongside canonical tools |
| `ENABLED_TOOLSETS` | empty (all) | Comma-separated toolsets to expose: `account`, `lookup`, `feeds`, `grpc` |
| `READ_ONLY` | `false` | Hide tools that are not read-only, namely the metered `lookup_ip` and `lookup_domain` |
| `SYNTHIENT_FEED_SCOPES` | empty (all) | Comma-separated Synthient feed scopes, such as `PROXY_FEEDS`, that limit the feed tools to those streams |
| `SYNTHIENT_API_BASE_URL` | `https://api.synthient.com/api/v4/` | Test override; HTTP is accepted only for loopback |
| `SYNTHIENT_GRPC_ENDPOINT` | `grpc.synthient.com:443` | TLS gRPC reflection endpoint fixed at server startup; MCP callers cannot override it |
| `AUTH_MODE` | `api_key` | `api_key` for per-caller keys or `oauth` for a protected remote resource |
| `SYNTHIENT_API_KEY` | empty | Server-side downstream key required only for OAuth mode and stdio |
| `OAUTH_ISSUER_URL` | empty | HTTPS authorization-server issuer required in OAuth mode |
| `OAUTH_JWKS_URL` | empty | HTTPS JWT verification key set required in OAuth mode |
| `OAUTH_AUDIENCE` | empty | Required JWT audience for this MCP resource |
| `MCP_RESOURCE_URL` | empty | Canonical public MCP URL advertised in protected-resource metadata |
| `OAUTH_REQUIRED_SCOPES` | `mcp:tools` | Comma-separated scopes required on every MCP access token |
| `METRICS_ENABLED` | `false` | Expose `GET /metrics`; protect it at the network or proxy layer |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error` |
| `LOG_FORMAT` | `text` | `text` or `json` structured logs |

Docker Compose uses separate host-publication settings:

| Variable | Default | Description |
| --- | --- | --- |
| `PUBLISHED_HOST` | `127.0.0.1` | Host interface on which Docker publishes the service |
| `PUBLISHED_PORT` | `3000` | Published host port |
| `APP_PORT` | `3000` | Port used inside the container |

Copy `.env.example` for non-secret deployment settings. Never place a Synthient API key in that file.

### Trusted reverse proxy example

For `mcp.example.com` behind one reverse proxy running on the Docker host:

```bash
PUBLISHED_HOST=127.0.0.1 \
ALLOWED_HOSTS=mcp.example.com \
ALLOWED_ORIGINS=https://app.example.com \
TRUST_PROXY_HOPS=1 \
TRUSTED_PROXY_CIDRS=127.0.0.0/8 \
FORWARD_CLIENT_IP=true \
docker compose up --build -d
```

Caller-IP forwarding is normally unnecessary. When enabled, the direct TCP peer and every removed proxy hop must fall within `TRUSTED_PROXY_CIDRS`; short or inconsistent chains fail closed. Use the actual proxy-network CIDR if the proxy does not connect over host loopback. Ensure only the proxy can reach the published port.

`ALLOWED_ORIGINS` always controls cross-origin browser admission. Same-origin requests are always admitted. Behind a TLS-terminating proxy, the scheme is taken from `X-Forwarded-Proto` only when the direct peer is in `TRUSTED_PROXY_CIDRS`, `TRUST_PROXY_HOPS` is at least 1, and the header has exactly one value. The trusted proxy must strip any inbound `X-Forwarded-Proto` and set its own. Set `CORS_ENABLED=true` only when those origins must call the server directly. Preflights remain exact-host and exact-origin, allow the MCP `Mcp-Method` and `Mcp-Name` headers, and expose `WWW-Authenticate` so browser clients can discover OAuth metadata. Wildcard credentialed CORS is never emitted.

## Observability

Requests receive an `X-Request-ID`. Logs contain method, matched route pattern (or `unmatched`), status, duration, version, and safe capacity settings. The raw request path is never logged. They intentionally omit API keys, request/response bodies, queried IPs and domains, and forwarding chains.

Optional metrics expose only bounded counters for HTTP traffic, global concurrency rejection, per-principal concurrency and rate rejection, upstream outcome classes, and cumulative upstream duration. `/healthz` is a liveness check and does not make Synthient availability a readiness dependency.

## Frequently asked questions

### Can I use this Synthient MCP server with Claude, Cursor, VS Code, or another AI client?

Yes. Any client that supports MCP stdio or Streamable HTTP can use the server. Use stdio for a local process or the HTTP transport for a self-hosted or managed remote deployment.

### What Synthient intelligence does the server expose?

It exposes account quota, IPv4 and IPv6 enrichment, batch IP lookups, domain honeypot intelligence, daily and hourly feed snapshots, bounded live-feed sampling, and allowlisted gRPC schema discovery.

### Does the Synthient MCP server support Docker and native binaries?

Yes. Multi-architecture Linux images are available from [the `smadas/synthient-mcp` Docker Hub repository](https://hub.docker.com/r/smadas/synthient-mcp). Checksummed native archives for Linux, macOS, and Windows are available from [the latest GitHub release](https://github.com/Sma-Das/synthient-mcp/releases/latest).

### Is this an official Synthient MCP server?

No. This is an independent, community-maintained implementation that uses Synthient's public APIs and official typed contracts. It is not affiliated with or endorsed by Synthient.

## Development

Go 1.26.11 or newer, Docker, and Make are supported:

```bash
make test
make race
make cover
make ci
make smoke
```

The Go module remains under `go/`; root Make targets provide a consistent interface for local work and CI.

CI checks formatting, module tidiness, vet, unit/integration tests, the race detector, vulnerability data, compilation, Dockerfile validation, and a container health smoke test. Security-sensitive parsing also has fuzz targets.

## Publishing

Create and push an existing semantic-version tag:

```bash
git tag v0.2.0
git push origin v0.2.0
```

Release jobs re-run all verification before publishing `linux/amd64` and `linux/arm64` images plus checksummed native binaries for Linux, macOS, and Windows on `amd64` and `arm64`. Stable container releases receive full, minor, major, and `latest` tags; prereleases receive only their full prerelease version. Runtime MCP metadata, User-Agent, health output, binary archives, and image metadata share the injected version and commit. Published images include an SBOM and provenance, and the workflow reports the immutable image digest.

Tag only a reviewed commit already merged to `main`; see [RELEASING.md](RELEASING.md) for the release checklist. The repository requires `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN`. See [SECURITY.md](SECURITY.md) for vulnerability and credential-handling guidance and [CONTRIBUTING.md](CONTRIBUTING.md) for the change workflow.

## License

Licensed under the [Apache License 2.0](LICENSE).
