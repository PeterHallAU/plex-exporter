# AGENTS.md

Guidance for AI coding agents (and humans) working in this repository.

## What this is

A Prometheus exporter for Plex Media Server, written in Go. Each scrape of `/metrics` queries the Plex HTTP API synchronously and turns the answers into gauges. There is no state between scrapes.

## Layout

```
cmd/plex-exporter/main.go      Flags/env config, logging, HTTP server, registry wiring
internal/plex/                 Minimal Plex API client (JSON), no Prometheus imports
  client.go                    One method per endpoint; token sent as X-Plex-Token header
  types.go                     Response structs + tolerant Int/Float/Bool scalar types
internal/collector/            prometheus.Collector implementation
  collector.go                 Descriptors, Collect(), one subcollector per Plex area
  testdata/*.json              Plex API fixtures served by the fake server in tests
```

## Commands

```sh
make test    # go test -race -count=1 ./...
make lint    # go vet (+ golangci-lint if installed)
make build   # CGO_ENABLED=0 binary in bin/
gofmt -s -w .
```

CI (`.github/workflows/ci.yml`) runs gofmt, vet, race tests, golangci-lint and a multi-arch Docker build. All must pass.

## How a scrape works

1. `Collect` creates a context bounded by `--plex.timeout`.
2. `GET /` is fetched first. If it fails, only `plex_up 0` is emitted and the scrape ends.
3. Each enabled subcollector (`library`, `sessions`, `resources`, `activities`) runs in its own goroutine. It returns **all of its metrics or an error**, never a partial set, and gets a `plex_scrape_collector_success` and a `plex_scrape_collector_duration_seconds` series.

## Conventions

- **Adding a metric:** add a `*prometheus.Desc` field, build it in `New`, list it in `Describe`, emit it from a subcollector, and add it to the expected output in `TestCollectAll` and to the Metrics table in `README.md`.
- **Adding a Plex area:** add a client method in `internal/plex`, a `collectX` subcollector, a `Config` toggle, a `--collector.x` flag with a `COLLECTOR_X` env var, a fixture in `testdata/`, and a route in `fakePlex`.
- **Naming:** `plex_` prefix, base units (seconds, bytes, ratios 0–1, not percentages), `_info` metrics with value 1 for string data. `testutil.GatherAndLint` runs in `TestCollectAll` and enforces Prometheus naming rules.
- **Cardinality:** never label with unbounded values (titles of media being played, session IDs, IP addresses). Per-user labels are opt-in (`--collector.sessions.by-user`).
- **Plex JSON types:** Plex is inconsistent about numbers and booleans, which can be quoted strings. Use `plex.Int`, `plex.Float` and `plex.Bool` for any non-string field.
- **Secrets:** the token goes only in the `X-Plex-Token` header, never in a URL, log line or error message. The client refuses redirects that change scheme or host, because net/http forwards custom headers like this one to the redirect target. `TestClientRequest`, `TestStatusError` and `TestRedirectToOtherHostIsRefused` check this.
- **Dependencies:** standard library plus `prometheus/client_golang`. Ask before adding others.
- **Logging:** `log/slog`, passed in explicitly. Don't use the global logger.
- Keep `internal/plex` free of Prometheus imports so it stays reusable and testable by itself.

## Testing

Tests use `httptest` servers and the fixtures in `internal/collector/testdata`. No real Plex server is needed and none should be contacted. When you change how a Plex response is decoded, base the fixture on a real response with personal data removed, because Plex's API is not formally documented.

## Plex API notes

- `Accept: application/json` gives JSON. Without it Plex returns XML.
- Every response is wrapped in `{"MediaContainer": {...}}`.
- Library counts use `X-Plex-Container-Size=0` and read `totalSize`, or the `X-Plex-Container-Total-Size` header, so no item metadata is transferred.
- Metadata type numbers: movie 1, show 2, season 3, episode 4, artist 8, album 9, track 10, photo 13.
- `/statistics/resources` may answer only for the server owner's token. Its failure is reported through `plex_scrape_collector_success{collector="resources"} 0`.
- Session `bandwidth` is in kbit/s.
