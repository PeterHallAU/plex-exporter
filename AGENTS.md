# AGENTS.md

Guidance for AI coding agents (and humans) working in this repository.

## What this is

A Prometheus exporter for Plex Media Server, written in Go. Most collectors query the Plex HTTP API synchronously on each scrape of `/metrics` and turn the answers into gauges. Two run in the background and serve state they keep: the playback poller (play, watch-time and bytes-sent counters) and the opt-in content scan. See "Background collectors" below.

## Layout

```
cmd/plex-exporter/main.go      Flags/env config, logging, HTTP server, registry wiring
internal/plex/                 Minimal Plex API client (JSON), no Prometheus imports
  client.go                    One method per endpoint; token sent as X-Plex-Token header
  types.go                     Response structs + tolerant Int/Float/Bool scalar types
internal/collector/            prometheus.Collector implementation
  collector.go                 Config, descriptors, Collect(), Run(), library/resources/activities/updates, runJobs
  sessions.go                  Scrape-time sessions: totals, transcode detail, opt-in per-stream series
  playback.go                  Background poller: plays, watch time, bytes sent (counters)
  content.go                   Background content scan (size, runtime, resolution, codec, rating, decade,
                               genre, studio, additions, versions, last played)
  testdata/*.json              Plex API fixtures served by the fake server in tests
examples/grafana/              Grafana dashboard (generated JSON; every metric it uses must exist)
examples/prometheus/           Example alert rules
.github/workflows/             ci.yml (every push to main/dev, PRs); release.yml (v* tags → ghcr.io image and GitHub Release)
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

1. The `/metrics` handler builds a per-request registry with `Collector.WithTimeout`, so the scrape is bounded by `--plex.timeout` or by Prometheus's `X-Prometheus-Scrape-Timeout-Seconds` header less a small margin, whichever is shorter.
2. `GET /` is fetched first. If it fails, only `plex_up 0` is emitted and the scrape ends.
3. Each enabled subcollector (`library`, `sessions`, `resources`, `activities`, `updates`, `playback`, `bandwidth`, `content`) runs in its own goroutine. It returns **all of its metrics or an error**, never a partial set, and gets a `plex_scrape_collector_success` and a `plex_scrape_collector_duration_seconds` series.
4. Per-library requests are fanned out with `runJobs`, capped at `--collector.library.concurrency`. The first error cancels the rest.

## Background collectors

`Collector.Run`, started by `main`, runs the background work until shutdown. The matching subcollectors only serve stored state and make no Plex requests at scrape time.

### Playback poller (`playback.go`)

Polls `/status/sessions` and `/statistics/bandwidth` every `--collector.poll-interval` (10s) and keeps counters in memory. They reset on restart, which `rate()` handles.

- **Plays** are counted when a session key is first seen. **Watch time** is wall-clock time in the `playing` state between polls: the full gap if playing at both polls, half if at one, none otherwise. Gaps are capped at two intervals so an outage is not counted as playback.
- **Bytes sent:** the first successful poll only sets a baseline, so older samples are skipped. After that each sample is added once, keyed by (time, account, device, lan). Keys are kept for 10 minutes.
- A failed poll makes that subcollector fail (and drop its counters) until the next good poll. Failures are logged only when the state changes, so a permanent failure (no Plex Pass) does not flood the log.
- Tests drive `recordSessions` and `recordBandwidth` directly with a fake clock (`playback_test.go`).

### Content scan (`content.go`)

Scans every library every `--collector.content.interval` (default 1h) and stores the resulting metrics as a snapshot.

- A scan is all-or-nothing too: a failed scan keeps the previous snapshot, sets `plex_content_refresh_success 0`, and retries after 5 minutes.
- `plex_scrape_collector_success{collector="content"}` is `0` only until the first scan succeeds.
- Libraries are scanned one at a time, and items are listed in pages of 500 (`Client.LibraryItems`), to limit load on Plex and memory in the exporter.
- Item listings can truncate tag lists, so genres are **not** tallied from the scan. They are counted with one filtered `LibraryItemCount` per genre instead.
- With `--collector.content.watch-history` (on by default) each scan first reads one year of `/status/sessions/history/all`, newest first, and stops at the first older row even if Plex ignores the date filter.
- `contentCollector.now` is the clock. Tests set it to `testNow`, and fixture timestamps are relative to it.
- Heavy or slowly changing data belongs here. Cheap counts (a page-size-0 request per library) belong in the `library` collector.

## Conventions

- **Adding a metric:** add a `*prometheus.Desc` field, build it in `New` (or `newContentCollector` / `newPlaybackTracker`), list it in `Describe` (or `describe`), emit it from a subcollector, test its exact output, and add it to the Metrics tables in `README.md`. If the dashboard or alert rules should use it, add it there too.
- **Counters** are only for values the exporter accumulates itself (`playback.go`). Never decrease one: keep the map entry for every label set ever seen.
- **Adding a Plex area:** add a client method in `internal/plex`, a `collectX` subcollector, a `Config` toggle, a `--collector.x` flag with a `COLLECTOR_X` env var, a fixture in `testdata/`, and a route in `fakePlex`.
- **Naming:** `plex_` prefix, base units (seconds, bytes, ratios 0–1, not percentages), `_info` metrics with value 1 for string data. `testutil.GatherAndLint` runs in `TestCollectAll`, `TestContentScan` and `TestStreams` and enforces Prometheus naming rules.
- **Cardinality and privacy:** never label with unbounded or personal values (media titles, session IDs, device names, IP addresses) by default. Per-user labels are opt-in (`--collector.sessions.by-user`). The only place titles, devices and session IDs appear is the opt-in per-stream series (`--collector.sessions.streams`), capped at `--collector.sessions.max-streams`. Never label with IP addresses, even there. Long-tailed values are capped (`--collector.content.top-studios`, with the rest summed as `other`). Collections and genres are bounded by what the user has set up, and collections can be turned off.
- **Unique label sets:** two series with identical labels make the whole scrape fail. Where Plex values can repeat (collection titles, genre titles), add an ID label or merge them, as `plex_library_collection_items` and `genreCounts` do.
- **Plex JSON types:** Plex is inconsistent about numbers and booleans, which can be quoted strings. Use `plex.Int`, `plex.Float` and `plex.Bool` for any non-string field.
- **Read-only:** the exporter only reads from Plex. Never call endpoints that change state, such as `/updater/check` (which makes Plex check for or download updates); `TestUpdateStatusIsReadOnly` guards this.
- **TLS:** prefer `--plex.ca-file` over `--plex.insecure-skip-verify`; the two cannot be combined.
- **Secrets:** the token goes only in the `X-Plex-Token` header, never in a URL, log line or error message. The client refuses redirects that change scheme or host, because net/http forwards custom headers like this one to the redirect target. `TestClientRequest`, `TestStatusError` and `TestRedirectToOtherHostIsRefused` check this.
- **Dependencies:** standard library plus `prometheus/client_golang`. Ask before adding others.
- **Independent implementation:** features are built from the Plex API itself. Don't copy code from other Plex exporters (several are GPL or AGPL licensed).
- **This repository uses SHA-256 object IDs.** Any GitHub Action or tool that clones it must support that; `actions/checkout` needs v6.0.3 or later.
- **Logging:** `log/slog`, passed in explicitly. Don't use the global logger.
- Keep `internal/plex` free of Prometheus imports so it stays reusable and testable by itself.

## Testing

Tests use `httptest` servers and the fixtures in `internal/collector/testdata`. `fakePlex` serves fixed files, item counts from `itemCounts` (keyed `section:type[:filter]`), newest items from `latestAdded`, and paginated listings from `items_<section>_<type>.json` and `history.json`. In expected metric text, labels must be in sorted order; `with()` in `content_test.go` builds sorted label sets. No real Plex server is needed and none should be contacted. When you change how a Plex response is decoded, base the fixture on a real response with personal data removed, because Plex's API is not formally documented.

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
- Sessions: `Session.id` (fallback `sessionKey`) identifies a session; `Player.state` is `playing`, `paused` or `buffering`. `TranscodeSession` carries `videoDecision`/`audioDecision`/`subtitleDecision`, source and target codecs, `transcodeHwDecoding`/`transcodeHwEncoding` (empty for software) and `speed`.
- `/statistics/bandwidth?timespan=6` returns per-device samples (`at`, `accountID`, `deviceID`, `lan`, `bytes`); Plex Pass only.
- `/updater/status` returns `checkedAt` and any `Release` Plex has found; it never triggers a check.
- `/status/sessions/history/all` accepts `sort=viewedAt:desc` and a `viewedAt>=<unix>` filter (sent as the query key `viewedAt>`).
- All endpoints and fields used here have been confirmed against a live server (sessions including transcodes, bandwidth, updater status, watch history, library listings, resources, activities). Things learned from it:
  - Music sessions send an empty `Session` object (no `id`, `bandwidth` or `location`) and often no `Media.bitrate`. Fall back to `sessionKey` and `Player.local`, and leave out series whose value Plex does not report rather than emitting 0.
  - During a transcode, a session's `Media` describes the transcoded output (e.g. `SD`, the target bitrate), not the source file.
  - `TranscodeSession.speed` arrives as a float32 rendered in JSON, e.g. `9.600000381469727`.
  - Video can be transcoded to the same codec (`hevc` → `hevc`) when Plex lowers the resolution.
- When Plex changes, confirm fields with a real response (personal data removed) and update the fixtures.
