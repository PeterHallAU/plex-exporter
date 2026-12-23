# plex-exporter

A [Prometheus](https://prometheus.io) exporter for [Plex Media Server](https://www.plex.tv/media-server-downloads/).

It reports:

- **Server:** status, version, Plex Pass, available updates, host and Plex process CPU and memory, background tasks.
- **Playback:** active streams and how they are delivered, transcoding detail (hardware or software, what is transcoded, subtitle burn-in, codecs), bandwidth, and running totals of plays, watch time and bytes sent.
- **Libraries:** item counts, unwatched counts, collection sizes, scan state and newest additions.
- **Content** (optional [content scan](#content-scan)): disk use, running time, resolution, codec, content rating, decade, genre, studio, recent additions, duplicate versions, and how much has not been played in a year.
- **Per-stream detail** (optional [per-stream series](#per-stream-series)): who is watching what, on which device.

It ships with a [Grafana dashboard](#grafana-dashboard) and [alert rules](#alert-rules).

> [!NOTE]
> plex-exporter is pre-1.0 and comes with no stability guarantees. Metric names, labels and flags may change in any minor release (`0.x`), and breaking changes are marked in the release notes. Pin an exact image version, such as `0.1.0`, rather than `latest` if that matters to you.

## Quick start

You need a Plex authentication token. See Plex's guide, [Finding an authentication token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/). Use the **server owner's** token: resource statistics, bandwidth statistics, update status and watch history only answer the owner.

### Docker

Images for `linux/amd64` and `linux/arm64` are published to GitHub Container Registry for each release:

```sh
docker run -d --name plex-exporter -p 10065:10065 \
  -e PLEX_URL=http://plex.local:32400 \
  -e PLEX_TOKEN=your-token \
  ghcr.io/peterhallau/plex-exporter:latest
```

Tags are the release version (`0.1.0`), its minor series (`0.1`) and `latest`. From 1.0 onwards there is also a major-series tag (`1`). To build the image yourself instead, run `make docker`.

### Docker Compose

```yaml
services:
  plex-exporter:
    image: ghcr.io/peterhallau/plex-exporter:latest  # pin a version, e.g. 0.1.0, for long-running use
    restart: unless-stopped
    ports:
      - "10065:10065"
    environment:
      PLEX_URL: http://plex:32400
      PLEX_TOKEN_FILE: /run/secrets/plex_token
      COLLECTOR_CONTENT: "true"
    secrets:
      - plex_token

secrets:
  plex_token:
    file: ./plex_token.txt
```

### From source

Requires Go 1.26 or later.

```sh
go install github.com/PeterHallAU/plex-exporter/cmd/plex-exporter@latest
PLEX_URL=http://localhost:32400 PLEX_TOKEN=your-token plex-exporter
```

Then open <http://localhost:10065/metrics>.

## Configuration

Every flag can also be set with the environment variable shown. Flags take precedence. Boolean flags are switched off with `=false`, for example `--collector.resources=false`.

### Connection

| Flag | Environment variable | Default | Description |
|---|---|---|---|
| `--plex.url` | `PLEX_URL` | `http://localhost:32400` | Plex Media Server base URL. A path prefix is kept, for servers behind a reverse proxy. |
| `--plex.token` | `PLEX_TOKEN` | | Plex token. Flags show up in the process list, so use the environment variable or a token file instead. |
| `--plex.token-file` | `PLEX_TOKEN_FILE` | | File containing the token. Overrides `--plex.token`. |
| `--plex.timeout` | `PLEX_TIMEOUT` | `10s` | Time limit for all Plex requests made during one scrape. A scrape also finishes a little before the `scrape_timeout` Prometheus sends with each request, if that is sooner. |
| `--plex.ca-file` | `PLEX_CA_FILE` | | PEM file of a CA to trust for Plex, in addition to the system's. See [TLS](#tls). |
| `--plex.insecure-skip-verify` | `PLEX_INSECURE_SKIP_VERIFY` | `false` | Skip TLS certificate checks. See [TLS](#tls). |
| `--web.listen-address` | `WEB_LISTEN_ADDRESS` | `:10065` | Address to listen on. |
| `--web.telemetry-path` | `WEB_TELEMETRY_PATH` | `/metrics` | Path for metrics. |
| `--log.level` | `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `--log.format` | `LOG_FORMAT` | `text` | `text` or `json`. |

### Collectors

| Flag | Environment variable | Default | Description |
|---|---|---|---|
| `--collector.library` | `COLLECTOR_LIBRARY` | `true` | Library item, unwatched and newest-addition counts, and scan state. |
| `--collector.library.concurrency` | `COLLECTOR_LIBRARY_CONCURRENCY` | `4` | Parallel requests when counting library items. |
| `--collector.library.collections` | `COLLECTOR_LIBRARY_COLLECTIONS` | `true` | Items in each collection. Adds one series per collection. |
| `--collector.sessions` | `COLLECTOR_SESSIONS` | `true` | Active sessions, transcoding detail and session bandwidth. |
| `--collector.sessions.by-user` | `COLLECTOR_SESSIONS_BY_USER` | `false` | Add a `user` label to `plex_sessions`, `plex_plays_total` and `plex_play_seconds_total`. |
| `--collector.sessions.streams` | `COLLECTOR_SESSIONS_STREAMS` | `false` | [Per-stream series](#per-stream-series) with user, device and title. |
| `--collector.sessions.max-streams` | `COLLECTOR_SESSIONS_MAX_STREAMS` | `20` | Most streams to report individually. |
| `--collector.playback` | `COLLECTOR_PLAYBACK` | `true` | Play and watch-time counters, from [background polling](#background-collectors). |
| `--collector.bandwidth` | `COLLECTOR_BANDWIDTH` | `true` | Bytes-sent counter, from Plex's bandwidth statistics. Needs Plex Pass. |
| `--collector.poll-interval` | `COLLECTOR_POLL_INTERVAL` | `10s` | How often the playback and bandwidth collectors poll Plex. |
| `--collector.resources` | `COLLECTOR_RESOURCES` | `true` | Host and Plex process CPU and memory. Needs Plex Pass. |
| `--collector.activities` | `COLLECTOR_ACTIVITIES` | `true` | Background tasks such as scans and preview generation. |
| `--collector.updates` | `COLLECTOR_UPDATES` | `true` | Whether a Plex Media Server update is available. |
| `--collector.content` | `COLLECTOR_CONTENT` | `false` | Background [content scan](#content-scan). |
| `--collector.content.interval` | `COLLECTOR_CONTENT_INTERVAL` | `1h` | Time between content scans. |
| `--collector.content.timeout` | `COLLECTOR_CONTENT_TIMEOUT` | `5m` | Time limit for one content scan. Raise it for very large libraries. |
| `--collector.content.watch-history` | `COLLECTOR_CONTENT_WATCH_HISTORY` | `true` | Read the watch history during content scans, for the last-played metrics. |
| `--collector.content.top-studios` | `COLLECTOR_CONTENT_TOP_STUDIOS` | `0` | Report this many studios with the most items, plus `other`. `0` turns studio metrics off. |

Without Plex Pass, the `resources` and `bandwidth` collectors fail on every scrape and report `plex_scrape_collector_success 0`. Turn them off to keep that signal for real failures.

### TLS

If you reach Plex over HTTPS by IP address, its `*.plex.direct` certificate will not match and the connection fails. In order of preference:

1. Use the matching `https://<hash>.plex.direct:32400` address, or plain HTTP on a trusted network.
2. If Plex uses a certificate from your own CA, pass that CA with `--plex.ca-file`. Certificate checks stay on.
3. `--plex.insecure-skip-verify` switches certificate checks off entirely: anyone able to intercept the connection could read your token. It cannot be combined with `--plex.ca-file`.

## Prometheus configuration

```yaml
scrape_configs:
  - job_name: plex
    scrape_interval: 30s
    scrape_timeout: 15s
    static_configs:
      - targets: ["plex-exporter:10065"]
```

Run one exporter per Plex server. The `instance` label tells servers apart.

## Metrics

### Server

| Metric | Labels | Description |
|---|---|---|
| `plex_up` | | `1` if Plex answered the scrape, else `0`. Other `plex_*` metrics are left out when this is `0`. |
| `plex_server_info` | `server_name`, `machine_id`, `version`, `platform`, `platform_version` | Server identity. Always `1`. |
| `plex_server_plex_pass` | | `1` if the owner has an active Plex Pass. |
| `plex_server_update_available` | | `1` if Plex has found a newer release. |
| `plex_server_update_info` | `version` | The newer release. Present only when one is available. |
| `plex_server_update_last_checked_timestamp_seconds` | | When Plex last checked for updates. The exporter only reads the result; it never asks Plex to check or download. |
| `plex_host_cpu_utilization_ratio` | | Host CPU use, 0–1. |
| `plex_process_cpu_utilization_ratio` | | Plex process CPU use, 0–1. |
| `plex_host_memory_utilization_ratio` | | Host memory use, 0–1. |
| `plex_process_memory_utilization_ratio` | | Plex process memory use, 0–1. |
| `plex_activities_active` | | Background tasks running. |
| `plex_activities` | `activity` | Background tasks running, by kind, e.g. `library.update.section`. |

### Playback

| Metric | Type | Labels | Description |
|---|---|---|---|
| `plex_sessions_active` | gauge | | Active sessions. Always present, even when it is `0`. |
| `plex_sessions` | gauge | `media_type`, `state`, `decision`, `location` (+ `user`) | Sessions broken down. `decision` is `direct_play`, `direct_stream` or `transcode`; `location` is `lan` or `wan`. |
| `plex_sessions_bandwidth_bytes_per_second` | gauge | `location` | Bandwidth reserved by active sessions. |
| `plex_transcoder_active_video_sessions` | gauge | | Video transcodes running, as reported by the server. |
| `plex_transcode_sessions` | gauge | `media_type`, `transcode`, `video_decoder`, `video_encoder`, `subtitles` | Sessions being transcoded. `transcode` is `video`, `audio` or `both`; the coders are `hardware`, `software` or `none` (video not transcoded); `subtitles` is `burn`, `transcode`, `copy` or `none`. |
| `plex_transcode_video_codecs` | gauge | `source_codec`, `target_codec` | Video transcodes by codec, e.g. `hevc` → `h264`. |
| `plex_plays_total` | counter | `media_type`, `library`, `decision`, `location` (+ `user`) | Sessions started. |
| `plex_play_seconds_total` | counter | same | Time spent playing, not paused or buffering. |
| `plex_transmit_bytes_total` | counter | `location` | Bytes sent and received, from Plex's bandwidth statistics. Needs Plex Pass. |

### Libraries

| Metric | Labels | Description |
|---|---|---|
| `plex_library_items` | `section_id`, `library`, `library_type`, `item_type` | Items per library. Shows are counted as `show`, `season` and `episode`; music as `artist`, `album` and `track`. |
| `plex_library_unwatched_items` | `section_id`, `library`, `library_type`, `item_type` | Unwatched items in movie and TV libraries. Reflects the token owner's watch state only. |
| `plex_library_collection_items` | `section_id`, `library`, `library_type`, `collection`, `collection_id` | Items in each collection. |
| `plex_library_refreshing` | `section_id`, `library`, `library_type` | `1` while a library is being scanned. |
| `plex_library_last_scanned_timestamp_seconds` | `section_id`, `library`, `library_type` | When Plex last scanned the library. |
| `plex_library_last_added_timestamp_seconds` | `section_id`, `library`, `library_type` | When the newest movie, episode, track or photo was added. |

### Exporter

| Metric | Labels | Description |
|---|---|---|
| `plex_scrape_collector_success` | `collector` | `1` if a collector succeeded on the last scrape. |
| `plex_scrape_collector_duration_seconds` | `collector` | How long each collector took. |
| `plex_exporter_build_info` | `version`, `revision`, `goversion` | Exporter build. Always `1`. |

The standard `go_*` and `process_*` metrics for the exporter itself are also exported.

A collector either reports all of its metrics or none of them. If one item count fails, for example, the whole library collector reports `plex_scrape_collector_success{collector="library"} 0` instead of partial totals.

### Background collectors

Most collectors ask Plex on every scrape. Two cannot, and run in the background:

- **`playback` and `bandwidth`** poll every `--collector.poll-interval` (10s). Counting plays and watch time needs a steady watch on sessions, whatever the scrape interval. A play is counted when a session first appears, and watch time is the time a session spends in the `playing` state, so seeking does not inflate it. Bytes sent come from Plex's per-device traffic samples; samples from before the exporter started are skipped so a restart does not count old traffic.
- **`content`** scans hourly. See [Content scan](#content-scan).

The counters live in memory and restart from zero when the exporter restarts. Prometheus's `rate()` and `increase()` allow for that. While the latest poll has failed, the collector reports `plex_scrape_collector_success 0` and its counters are left out until Plex answers again.

### Per-stream series

`--collector.sessions.streams` adds one set of series per active stream, up to `--collector.sessions.max-streams`:

| Metric | Labels | Description |
|---|---|---|
| `plex_stream_info` | `session`, `user`, `device`, `product`, `platform`, `media_type`, `library`, `title`, `show`, `episode`, `decision`, `location`, `resolution` | Describes the stream. Always `1`. Join on `session` for the metrics below. For a transcode, `resolution` is the transcoded output's. |
| `plex_stream_bandwidth_bytes_per_second` | `session` | Bandwidth reserved for the stream. |
| `plex_stream_media_bitrate_bytes_per_second` | `session` | Bitrate of the media being played. For a transcode, this is the transcoded output, not the source file. |
| `plex_stream_progress_ratio` | `session` | How far through the item the stream is, 0–1. |
| `plex_stream_transcode_speed_ratio` | `session` | Transcode speed as a multiple of real time. Below 1 the client will buffer. |
| `plex_streams_omitted` | | Streams left out because of the limit. |

These labels contain user names, device names and what is being watched. Anyone who can read `/metrics` or your Prometheus can see them, so keep both on a trusted network. Each stream creates new series, so Prometheus stores a little more for every play. For a full viewing history, [Tautulli](https://github.com/Tautulli/Tautulli) is the better tool.

### Content scan

Turn on with `--collector.content`. Every interval the exporter lists every item in every library, a page at a time and one library at a time, and tallies what it finds. Scrapes return the result of the last successful scan, so they stay fast. If a scan fails, the previous result is kept, `plex_content_refresh_success` drops to `0`, and the scan is retried in 5 minutes.

Scan time depends on library size and server speed. `plex_content_refresh_duration_seconds` shows how long yours takes; if scans hit the 5 minute limit, raise `--collector.content.timeout`.

| Metric | Extra label | Libraries | Description |
|---|---|---|---|
| `plex_content_size_bytes` | | All | Total size of all media files, every version included. |
| `plex_content_duration_seconds` | | All | Total running time. |
| `plex_content_added_items` | `window` | All | Items added in the last `24h`, `7d` or `30d`. |
| `plex_content_multi_version_items` | | All | Items with more than one version, such as 4K and 1080p copies. |
| `plex_content_extra_version_bytes` | | All | Bytes in every version but each item's largest: what removing duplicates would free. |
| `plex_content_last_played_items` | `last_played` | All but photos | Items by when any user last played them: `under_30d`, `30d_to_90d`, `90d_to_1y`, `over_1y_or_never`. |
| `plex_content_last_played_bytes` | `last_played` | All but photos | The same, in bytes. |
| `plex_content_resolution_items` | `resolution` | Movie, TV | Items by resolution of their first version: `4k`, `1080`, `720`, `480`, `sd`, … |
| `plex_content_video_codec_items` | `codec` | Movie, TV | Items by video codec of their first version: `hevc`, `h264`, … |
| `plex_content_rating_items` | `content_rating` | Movie, TV | Items by content rating: `G`, `PG`, `TV-MA`, … |
| `plex_content_decade_items` | `decade` | Movie, TV | Items by decade of release: `1990s`, … |
| `plex_content_genre_items` | `genre` | Movie, TV | Items per genre. An item with several genres counts in each. |
| `plex_content_studio_items` | `studio` | Movie, TV | Items from the top studios, the rest summed as `other`. Off unless `--collector.content.top-studios` is set. |
| `plex_content_refresh_success` | | | `1` if the latest scan succeeded. |
| `plex_content_last_success_timestamp_seconds` | | | When the last successful scan finished. |
| `plex_content_refresh_duration_seconds` | | | How long the latest scan took. |

All but the last three also carry `section_id`, `library`, `library_type` and `item_type`. For TV libraries, size, duration, additions, versions, last played, resolution and codec count **episodes**, while rating, decade, genre and studio count **shows**.

Things to know:

- **Brands are collections, not studios.** "Disney" is not a studio in Plex. Films are credited to Walt Disney Pictures, Pixar, Marvel Studios and so on. To count Disney films, use a Plex collection (your own, or one a tool like Kometa maintains) and `plex_library_collection_items`.
- **Last played** comes from the server's watch history, which covers every account but needs the owner's token. Each scan reads the past year of history. Without access the whole scan fails, so turn it off with `--collector.content.watch-history=false` if you use a non-owner token.
- **Studio cardinality.** A library can credit hundreds of studios, most with one or two films, which is why studio metrics are capped at the top N.
- **Missing values** are reported as `unknown`, for example a film with no content rating.

### Example queries

```promql
# Hours watched in the last 24 hours, by library
sum by (library) (increase(plex_play_seconds_total[1d])) / 3600

# Plays per day
sum(increase(plex_plays_total[1d]))

# Share of video transcodes done in software
sum(plex_transcode_sessions{video_encoder="software"}) / sum(plex_transcode_sessions{video_encoder!="none"})

# Traffic sent to remote viewers, in Mbit/s (Plex Pass)
rate(plex_transmit_bytes_total{location="wan"}[5m]) * 8 / 1e6

# Films in the "Disney" collection
plex_library_collection_items{collection="Disney"}

# Days since anything new was added to each library
(time() - plex_library_last_added_timestamp_seconds) / 86400

# Share of movies the token owner has watched
1 - plex_library_unwatched_items{item_type="movie"} / plex_library_items{item_type="movie"}

# Terabytes nobody has played in a year (content scan)
sum(plex_content_last_played_bytes{last_played="over_1y_or_never"}) / 1e12

# Share of movies in 4K (content scan)
plex_content_resolution_items{library_type="movie", resolution="4k"}
  / ignoring(resolution) sum without(resolution) (plex_content_resolution_items{library_type="movie"})
```

## Grafana dashboard

[`examples/grafana/plex-exporter.json`](examples/grafana/plex-exporter.json) covers the server, playback, transcoding, libraries, content and the exporter's own health. Import it in Grafana under **Dashboards → New → Import**, then pick your Prometheus data source. The Content panels stay empty unless `--collector.content` is on.

## Alert rules

[`examples/prometheus/alerts.yml`](examples/prometheus/alerts.yml) has rules for an unreachable exporter or Plex, failing collectors, a stale content scan, an available update, software transcoding, transcodes slower than real time (needs per-stream series) and high host CPU. They assume the scrape job is named `plex`. Add the file to `rule_files` in `prometheus.yml` and tune the thresholds to your server.

## Endpoints

| Path | Purpose |
|---|---|
| `/metrics` | Prometheus metrics |
| `/healthz` | Liveness check. Returns `ok` whether or not Plex is reachable. |
| `/` | Landing page |

## Development

```sh
make test     # go test -race ./...
make lint     # go vet, and golangci-lint if installed
make build    # writes bin/plex-exporter
make docker   # builds the container image
```

### Releasing

Push a tag such as `v1.2.3`. The release workflow runs the tests, then builds the image for amd64 and arm64 and pushes it to `ghcr.io/peterhallau/plex-exporter`. It then creates a GitHub Release with notes generated from the pull requests merged since the previous tag; edit them on GitHub to call out breaking changes. GitHub makes a new package private; to let others pull it, open the package's settings on GitHub and change its visibility to public.

See [AGENTS.md](AGENTS.md) for the project layout and conventions.

## How this was built

Much of this code was written with an AI coding assistant (Claude), under my direction and review. It was written from Plex's API rather than copied from other projects, and is tested with unit tests, CI and a live Plex Media Server. Please open an issue if something doesn't match what your server returns.

## Licence

Copyright 2026 Peter Hall. Licensed under the [Apache License, Version 2.0](LICENSE).

The software is provided "as is", without warranties or conditions of any kind; see sections 7 and 8 of the licence. Plex is a trademark of Plex, Inc. This project is not affiliated with or endorsed by Plex.
