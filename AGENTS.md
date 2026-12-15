# AGENTS.md

Guidance for AI coding agents (and humans) working in this repository.

## What this is

A Prometheus exporter for Plex Media Server, written in Go. Each scrape of `/metrics` queries the Plex HTTP API synchronously and turns the answers into gauges. The one exception is the opt-in content collector, which scans whole libraries in the background and serves its cached result (see below). Nothing else keeps state between scrapes.

## Layout

```
cmd/plex-exporter/main.go      Flags/env config, logging, HTTP server, registry wiring
internal/plex/                 Minimal Plex API client (JSON), no Prometheus imports
  client.go                    One method per endpoint; token sent as X-Plex-Token header
  types.go                     Response structs + tolerant Int/Float/Bool scalar types
internal/collector/            prometheus.Collector implementation
  collector.go                 Descriptors, Collect(), library/sessions/resources/activities subcollectors, runJobs
  content.go                   Background content scan (size, runtime, resolution, codec, rating, decade, genre, studio)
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
3. Each enabled subcollector (`library`, `sessions`, `resources`, `activities`, `content`) runs in its own goroutine. It returns **all of its metrics or an error**, never a partial set, and gets a `plex_scrape_collector_success` and a `plex_scrape_collector_duration_seconds` series.
4. Per-library requests are fanned out with `runJobs`, capped at `--collector.library.concurrency`. The first error cancels the rest.

## The content collector

`Collector.Run`, started by `main`, scans every library every `--collector.content.interval` (default 1h) and stores the resulting metrics as a snapshot. The `content` subcollector only serves that snapshot and makes no Plex requests at scrape time.

- A scan is all-or-nothing too: a failed scan keeps the previous snapshot, sets `plex_content_refresh_success 0`, and retries after 5 minutes.
- `plex_scrape_collector_success{collector="content"}` is `0` only until the first scan succeeds.
- Libraries are scanned one at a time, and items are listed in pages of 500 (`Client.LibraryItems`), to limit load on Plex and memory in the exporter.
- Item listings can truncate tag lists, so genres are **not** tallied from the scan. They are counted with one filtered `LibraryItemCount` per genre instead.
- Heavy or slowly changing data belongs here. Cheap counts (a page-size-0 request per library) belong in the `library` collector.

## Conventions

- **Adding a metric:** add a `*prometheus.Desc` field, build it in `New` (or `newContentCollector`), list it in `Describe` (or `describe`), emit it from a subcollector, and add it to the expected output in `TestCollectAll` (or `TestContentScan`) and to the Metrics table in `README.md`.
- **Adding a Plex area:** add a client method in `internal/plex`, a `collectX` subcollector, a `Config` toggle, a `--collector.x` flag with a `COLLECTOR_X` env var, a fixture in `testdata/`, and a route in `fakePlex`.
- **Naming:** `plex_` prefix, base units (seconds, bytes, ratios 0–1, not percentages), `_info` metrics with value 1 for string data. `testutil.GatherAndLint` runs in `TestCollectAll` and `TestContentScan` and enforces Prometheus naming rules.
- **Cardinality:** never label with unbounded values (titles of individual media items, session IDs, IP addresses). Per-user labels are opt-in (`--collector.sessions.by-user`). Long-tailed values are capped (`--collector.content.top-studios`, with the rest summed as `other`). Collections and genres are bounded by what the user has set up, and collections can be turned off.
- **Unique label sets:** two series with identical labels make the whole scrape fail. Where Plex values can repeat (collection titles, genre titles), add an ID label or merge them, as `plex_library_collection_items` and `genreCounts` do.
- **Plex JSON types:** Plex is inconsistent about numbers and booleans, which can be quoted strings. Use `plex.Int`, `plex.Float` and `plex.Bool` for any non-string field.
- **Secrets:** the token goes only in the `X-Plex-Token` header, never in a URL, log line or error message. The client refuses redirects that change scheme or host, because net/http forwards custom headers like this one to the redirect target. `TestClientRequest`, `TestStatusError` and `TestRedirectToOtherHostIsRefused` check this.
- **Dependencies:** standard library plus `prometheus/client_golang`. Ask before adding others.
- **Logging:** `log/slog`, passed in explicitly. Don't use the global logger.
- Keep `internal/plex` free of Prometheus imports so it stays reusable and testable by itself.

## Testing

Tests use `httptest` servers and the fixtures in `internal/collector/testdata`. `fakePlex` serves fixed files, item counts from `itemCounts` (keyed `section:type[:filter]`), newest items from `latestAdded`, and paginated listings from `items_<section>_<type>.json`. No real Plex server is needed and none should be contacted. When you change how a Plex response is decoded, base the fixture on a real response with personal data removed, because Plex's API is not formally documented.

## Plex API notes

- `Accept: application/json` gives JSON. Without it Plex returns XML.
- Every response is wrapped in `{"MediaContainer": {...}}`.
- Library counts use `X-Plex-Container-Size=0` and read `totalSize`, or the `X-Plex-Container-Total-Size` header, so no item metadata is transferred.
- Metadata type numbers: movie 1, show 2, season 3, episode 4, artist 8, album 9, track 10, photo 13.
- `/statistics/resources` may answer only for the server owner's token. Its failure is reported through `plex_scrape_collector_success{collector="resources"} 0`.
- Session `bandwidth` is in kbit/s.
- Item and media `duration` are in milliseconds; `Part.size` is in bytes.
- Useful `/library/sections/{key}/all` filters: `unwatched=1`, `genre=<tag key>`, `sort=addedAt:desc`.
- `/library/sections/{key}/collections` lists collections with a `childCount`; `/library/sections/{key}/genre` lists genre tags.
- An item can have several `Media` versions (e.g. 4K and 1080p). Size counts all of them; resolution and codec use the first.
