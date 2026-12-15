# plex-exporter

A [Prometheus](https://prometheus.io) exporter for [Plex Media Server](https://www.plex.tv/media-server-downloads/).

It reports server status, library sizes, collections and unwatched counts, active streams (and whether they are being transcoded), bandwidth, host and Plex process CPU and memory, and background tasks such as library scans. An optional [content scan](#content-scan) adds what your libraries contain: disk use, running time, resolution, codec, content rating, decade, genre and studio.

Plex is queried on every scrape, so each value is as fresh as the scrape that collected it. The exception is the content scan, which reads every item in every library and so runs in the background, by default hourly.

## Quick start

You need a Plex authentication token. See Plex's guide, [Finding an authentication token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/). Use the **server owner's** token: some endpoints, such as resource statistics, only answer the owner.

### Docker

```sh
docker build -t plex-exporter .
docker run -d --name plex-exporter -p 9594:9594 \
  -e PLEX_URL=http://plex.local:32400 \
  -e PLEX_TOKEN=your-token \
  plex-exporter
```

### Docker Compose

```yaml
services:
  plex-exporter:
    build: .
    restart: unless-stopped
    ports:
      - "9594:9594"
    environment:
      PLEX_URL: http://plex:32400
      PLEX_TOKEN_FILE: /run/secrets/plex_token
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

Then open <http://localhost:9594/metrics>.

## Configuration

Every flag can also be set with the environment variable shown. Flags take precedence.

| Flag | Environment variable | Default | Description |
|---|---|---|---|
| `--plex.url` | `PLEX_URL` | `http://localhost:32400` | Plex Media Server base URL. A path prefix is kept, for servers behind a reverse proxy. |
| `--plex.token` | `PLEX_TOKEN` | | Plex token. Flags show up in the process list, so use the environment variable or a token file instead. |
| `--plex.token-file` | `PLEX_TOKEN_FILE` | | File containing the token. Overrides `--plex.token`. |
| `--plex.timeout` | `PLEX_TIMEOUT` | `10s` | Time limit for all Plex requests made during one scrape. Keep it below your Prometheus `scrape_timeout`. |
| `--plex.insecure-skip-verify` | `PLEX_INSECURE_SKIP_VERIFY` | `false` | Skip TLS certificate checks. See [TLS](#tls). |
| `--web.listen-address` | `WEB_LISTEN_ADDRESS` | `:9594` | Address to listen on. |
| `--web.telemetry-path` | `WEB_TELEMETRY_PATH` | `/metrics` | Path for metrics. |
| `--log.level` | `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `--log.format` | `LOG_FORMAT` | `text` | `text` or `json`. |
| `--collector.library` | `COLLECTOR_LIBRARY` | `true` | Library item counts and scan state. |
| `--collector.library.concurrency` | `COLLECTOR_LIBRARY_CONCURRENCY` | `4` | Parallel requests when counting library items. |
| `--collector.library.collections` | `COLLECTOR_LIBRARY_COLLECTIONS` | `true` | Items in each collection. Adds one series per collection. |
| `--collector.sessions` | `COLLECTOR_SESSIONS` | `true` | Active playback sessions and bandwidth. |
| `--collector.sessions.by-user` | `COLLECTOR_SESSIONS_BY_USER` | `false` | Add a `user` label to `plex_sessions`. |
| `--collector.resources` | `COLLECTOR_RESOURCES` | `true` | Host and Plex process CPU and memory. |
| `--collector.activities` | `COLLECTOR_ACTIVITIES` | `true` | Background tasks such as scans and preview generation. |
| `--collector.content` | `COLLECTOR_CONTENT` | `false` | Background [content scan](#content-scan). |
| `--collector.content.interval` | `COLLECTOR_CONTENT_INTERVAL` | `1h` | Time between content scans. |
| `--collector.content.timeout` | `COLLECTOR_CONTENT_TIMEOUT` | `5m` | Time limit for one content scan. Raise it for very large libraries. |
| `--collector.content.top-studios` | `COLLECTOR_CONTENT_TOP_STUDIOS` | `0` | Report this many studios with the most items, plus `other`. `0` turns studio metrics off. |

Boolean flags are switched off with `=false`, for example `--collector.resources=false`.

### TLS

If you reach Plex over HTTPS by IP address, its `*.plex.direct` certificate will not match and the connection fails. The safest fix is to use the matching `plex.direct` hostname, or plain HTTP on a trusted network. `--plex.insecure-skip-verify` also works, but it switches off certificate checks entirely: anyone able to intercept the connection could read your token.

## Prometheus configuration

```yaml
scrape_configs:
  - job_name: plex
    scrape_interval: 30s
    scrape_timeout: 15s
    static_configs:
      - targets: ["plex-exporter:9594"]
```

Run one exporter per Plex server. The `instance` label tells servers apart.

## Metrics

All Plex metrics are gauges.

| Metric | Labels | Description |
|---|---|---|
| `plex_up` | | `1` if Plex answered the scrape, else `0`. Other `plex_*` metrics are left out when this is `0`. |
| `plex_server_info` | `server_name`, `machine_id`, `version`, `platform`, `platform_version` | Server identity. Always `1`. |
| `plex_server_plex_pass` | | `1` if the owner has an active Plex Pass. |
| `plex_transcoder_active_video_sessions` | | Video transcodes running, as reported by the server. |
| `plex_library_items` | `section_id`, `library`, `library_type`, `item_type` | Items per library. Shows are counted as `show`, `season` and `episode`; music as `artist`, `album` and `track`. |
| `plex_library_refreshing` | `section_id`, `library`, `library_type` | `1` while a library is being scanned. |
| `plex_library_last_scanned_timestamp_seconds` | `section_id`, `library`, `library_type` | Unix time of the last scan. |
| `plex_library_last_added_timestamp_seconds` | `section_id`, `library`, `library_type` | Unix time the newest movie, episode, track or photo was added. |
| `plex_library_unwatched_items` | `section_id`, `library`, `library_type`, `item_type` | Unwatched items in movie and TV libraries. Reflects the watch history of the token's user only. |
| `plex_library_collection_items` | `section_id`, `library`, `library_type`, `collection`, `collection_id` | Items in each collection. |
| `plex_sessions_active` | | Number of playback sessions. Always present, even when it is `0`. |
| `plex_sessions` | `media_type`, `state`, `decision`, `location` (+ `user`) | Sessions broken down. `decision` is `direct_play`, `direct_stream` or `transcode`; `location` is `lan` or `wan`. |
| `plex_sessions_bandwidth_bytes_per_second` | `location` | Bandwidth reserved by active sessions. |
| `plex_host_cpu_utilization_ratio` | | Host CPU use, 0–1. |
| `plex_process_cpu_utilization_ratio` | | Plex process CPU use, 0–1. |
| `plex_host_memory_utilization_ratio` | | Host memory use, 0–1. |
| `plex_process_memory_utilization_ratio` | | Plex process memory use, 0–1. |
| `plex_activities_active` | | Background tasks running. |
| `plex_activities` | `type` | Background tasks running, by type. |
| `plex_scrape_collector_success` | `collector` | `1` if a collector succeeded on the last scrape. |
| `plex_scrape_collector_duration_seconds` | `collector` | How long each collector took. |
| `plex_exporter_build_info` | `version`, `commit`, `goversion` | Exporter build. Always `1`. |

The standard `go_*` and `process_*` metrics for the exporter itself are also exported.

A collector either reports all of its metrics or none of them. If one item count fails, for example, the whole library collector reports `plex_scrape_collector_success{collector="library"} 0` instead of partial totals.

### Content scan

Turn on with `--collector.content`. Every interval the exporter lists every item in every library, a page at a time and one library at a time, and tallies what it finds. Scrapes return the result of the last successful scan, so they stay fast. If a scan fails, the previous result is kept, `plex_content_refresh_success` drops to `0`, and the scan is retried in 5 minutes.

Scan time depends on library size and server speed. `plex_content_refresh_duration_seconds` shows how long yours takes; if scans hit the 5 minute limit, raise `--collector.content.timeout`.

| Metric | Extra label | Libraries | Description |
|---|---|---|---|
| `plex_content_size_bytes` | | All | Total size of all media files, every version included. |
| `plex_content_duration_seconds` | | All | Total running time. |
| `plex_content_resolution_items` | `resolution` | Movie, TV | Items by resolution of their first version: `4k`, `1080`, `720`, `480`, `sd`, … |
| `plex_content_video_codec_items` | `codec` | Movie, TV | Items by video codec of their first version: `hevc`, `h264`, … |
| `plex_content_rating_items` | `content_rating` | Movie, TV | Items by content rating: `G`, `PG`, `TV-MA`, … |
| `plex_content_decade_items` | `decade` | Movie, TV | Items by decade of release: `1990s`, … |
| `plex_content_genre_items` | `genre` | Movie, TV | Items per genre. An item with several genres counts in each. |
| `plex_content_studio_items` | `studio` | Movie, TV | Items from the top studios, the rest summed as `other`. Off unless `--collector.content.top-studios` is set. |
| `plex_content_refresh_success` | | | `1` if the latest scan succeeded. |
| `plex_content_last_success_timestamp_seconds` | | | When the last successful scan finished. |
| `plex_content_refresh_duration_seconds` | | | How long the latest scan took. |

All but the last three also carry `section_id`, `library`, `library_type` and `item_type`. For TV libraries, size, duration, resolution and codec count **episodes**, while rating, decade, genre and studio count **shows**.

Things to know:

- **Brands are collections, not studios.** "Disney" is not a studio in Plex. Films are credited to Walt Disney Pictures, Pixar, Marvel Studios and so on. To count Disney films, use a Plex collection (your own, or one a tool like Kometa maintains) and `plex_library_collection_items`.
- **Studio cardinality.** A library can credit hundreds of studios, most with one or two films, which is why studio metrics are capped at the top N.
- **Missing values** are reported as `unknown`, for example a film with no content rating.

### Example queries

```promql
# Streams being transcoded right now
sum(plex_sessions{decision="transcode"})

# Remote bandwidth in Mbit/s
plex_sessions_bandwidth_bytes_per_second{location="wan"} * 8 / 1e6

# Episodes added over the past week
delta(sum(plex_library_items{item_type="episode"})[7d:1h])

# Films in the "Disney" collection
plex_library_collection_items{collection="Disney"}

# Days since anything new was added to each library
(time() - plex_library_last_added_timestamp_seconds) / 86400

# Share of movies you have watched
1 - plex_library_unwatched_items{item_type="movie"} / plex_library_items{item_type="movie"}

# Share of movies in 4K (content scan)
plex_content_resolution_items{library_type="movie", resolution="4k"}
  / ignoring(resolution) sum without(resolution) (plex_content_resolution_items{library_type="movie"})

# Disk used by each library, in TB (content scan)
plex_content_size_bytes / 1e12
```

### Example alerts

```yaml
groups:
  - name: plex
    rules:
      - alert: PlexDown
        expr: plex_up == 0
        for: 5m
        annotations:
          summary: Plex Media Server {{ $labels.instance }} is not responding
      - alert: PlexContentScanStale
        expr: time() - plex_content_last_success_timestamp_seconds > 3 * 3600
        annotations:
          summary: plex-exporter has not completed a content scan of {{ $labels.instance }} in 3 hours
      - alert: PlexCollectorFailing
        expr: plex_scrape_collector_success == 0
        for: 15m
        annotations:
          summary: plex-exporter collector {{ $labels.collector }} is failing on {{ $labels.instance }}
```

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

See [AGENTS.md](AGENTS.md) for the project layout and conventions.
