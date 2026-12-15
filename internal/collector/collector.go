// Package collector turns Plex Media Server state into Prometheus metrics.
//
// Most collectors query Plex synchronously on every scrape, so their metrics
// are as fresh as the scrape. Two run in the background instead and serve
// their last result: the playback poller (playback.go), which must watch
// sessions continuously to count plays and watch time, and the content
// scan (content.go), which is too heavy to run per scrape.
package collector

import (
	"context"
	"log/slog"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
)

const namespace = "plex"

// Config selects which parts of Plex are scraped.
type Config struct {
	// Timeout bounds a whole scrape, across every request made to Plex.
	Timeout time.Duration

	Library    bool
	Sessions   bool
	Resources  bool
	Activities bool

	// SessionsByUser adds a "user" label to plex_sessions and the play
	// counters. Cardinality grows with the number of users.
	SessionsByUser bool
	// Streams adds per-stream series (user, device, title, bandwidth,
	// progress) for at most MaxStreams streams. Defaults to 20.
	Streams    bool
	MaxStreams int

	// Playback polls sessions in the background to count plays and watch time.
	Playback bool
	// Bandwidth counts bytes sent, from Plex's bandwidth statistics (Plex Pass).
	Bandwidth bool
	// PollInterval is how often Playback and Bandwidth poll Plex. Defaults to 10s.
	PollInterval time.Duration

	// Updates reports whether a Plex Media Server update is available.
	Updates bool

	// LibraryConcurrency limits parallel item-count requests. Defaults to 4.
	LibraryConcurrency int

	// LibraryCollections reports the size of every collection. Cardinality
	// grows with the number of collections.
	LibraryCollections bool

	// Content enables the background content scan (see content.go).
	Content bool
	// ContentInterval is the time between content scans. Defaults to 1h.
	ContentInterval time.Duration
	// ContentTimeout bounds one content scan. Defaults to 5m.
	ContentTimeout time.Duration
	// ContentTopStudios reports the N studios with the most items, plus
	// "other". 0 turns studio metrics off.
	ContentTopStudios int
	// ContentWatchHistory reads the server's watch history during each scan
	// to report when items were last played. Needs the owner's token.
	ContentWatchHistory bool
}

// subcollector gathers one group of metrics. It returns all of its metrics or
// an error, never a partial set. info is the server's answer to GET /.
type subcollector struct {
	name    string
	collect func(ctx context.Context, info *plex.ServerInfo) ([]prometheus.Metric, error)
}

// scrapeOnly adapts a collect function that does not need the server info.
func scrapeOnly(f func(ctx context.Context) ([]prometheus.Metric, error)) func(context.Context, *plex.ServerInfo) ([]prometheus.Metric, error) {
	return func(ctx context.Context, _ *plex.ServerInfo) ([]prometheus.Metric, error) { return f(ctx) }
}

// Collector implements prometheus.Collector for one Plex server.
type Collector struct {
	client *plex.Client
	cfg    Config
	logger *slog.Logger
	subs   []subcollector

	up                     *prometheus.Desc
	serverInfo             *prometheus.Desc
	plexPass               *prometheus.Desc
	transcoderVideoStreams *prometheus.Desc
	scrapeSuccess          *prometheus.Desc
	scrapeDuration         *prometheus.Desc

	libraryItems           *prometheus.Desc
	libraryUnwatched       *prometheus.Desc
	libraryRefreshing      *prometheus.Desc
	libraryLastScanned     *prometheus.Desc
	libraryLastAdded       *prometheus.Desc
	libraryCollectionItems *prometheus.Desc

	content *contentCollector

	sessionsActive    *prometheus.Desc
	sessions          *prometheus.Desc
	sessionsBandwidth *prometheus.Desc
	transcodes        *prometheus.Desc
	transcodeCodecs   *prometheus.Desc

	streamInfo      *prometheus.Desc
	streamBandwidth *prometheus.Desc
	streamBitrate   *prometheus.Desc
	streamProgress  *prometheus.Desc
	streamSpeed     *prometheus.Desc
	streamsOmitted  *prometheus.Desc

	updateAvailable *prometheus.Desc
	updateInfo      *prometheus.Desc
	updateChecked   *prometheus.Desc

	playback *playbackTracker

	hostCPU    *prometheus.Desc
	processCPU *prometheus.Desc
	hostMem    *prometheus.Desc
	processMem *prometheus.Desc

	activitiesActive *prometheus.Desc
	activities       *prometheus.Desc
}

// New returns a Collector for the server behind client.
func New(client *plex.Client, cfg Config, logger *slog.Logger) *Collector {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.LibraryConcurrency <= 0 {
		cfg.LibraryConcurrency = 4
	}
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = 20
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 10 * time.Second
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	libLabels := []string{"section_id", "library", "library_type"}
	itemLabels := withLabels(libLabels, "item_type")
	sessionLabels := []string{"media_type", "state", "decision", "location"}
	if cfg.SessionsByUser {
		sessionLabels = append(sessionLabels, "user")
	}

	c := &Collector{
		client: client,
		cfg:    cfg,
		logger: logger,

		up: desc("up", "Whether the Plex Media Server answered the last scrape (1) or not (0).", nil),
		serverInfo: desc("server_info", "Plex Media Server identity. Always 1.",
			[]string{"server_name", "machine_id", "version", "platform", "platform_version"}),
		plexPass:               desc("server_plex_pass", "Whether the server owner has an active Plex Pass subscription.", nil),
		transcoderVideoStreams: desc("transcoder_active_video_sessions", "Video transcodes currently running, as reported by the server.", nil),
		scrapeSuccess:          desc("scrape_collector_success", "Whether a collector succeeded on the last scrape.", []string{"collector"}),
		scrapeDuration:         desc("scrape_collector_duration_seconds", "How long a collector took on the last scrape.", []string{"collector"}),

		libraryItems: desc("library_items", "Number of items in a library, by item type.", itemLabels),
		libraryUnwatched: desc("library_unwatched_items",
			"Number of unwatched items in a movie or TV library, by item type, as seen by the token's user.", itemLabels),
		libraryRefreshing:  desc("library_refreshing", "Whether a library is being scanned or refreshed.", libLabels),
		libraryLastScanned: desc("library_last_scanned_timestamp_seconds", "Unix time a library was last scanned.", libLabels),
		libraryLastAdded: desc("library_last_added_timestamp_seconds",
			"Unix time the newest playable item (movie, episode, track or photo) was added to a library.", libLabels),
		libraryCollectionItems: desc("library_collection_items", "Number of items in a collection.",
			withLabels(libLabels, "collection", "collection_id")),

		content: newContentCollector(client, cfg, logger, itemLabels),

		sessionsActive: desc("sessions_active", "Number of active playback sessions.", nil),
		sessions: desc("sessions", "Active playback sessions by media type, player state, stream decision and network location.",
			sessionLabels),
		sessionsBandwidth: desc("sessions_bandwidth_bytes_per_second", "Bandwidth used by active sessions, by network location.",
			[]string{"location"}),
		transcodes: desc("transcode_sessions",
			"Sessions being transcoded, by what is transcoded, whether video is decoded and encoded in hardware or software, and what happens to subtitles.",
			[]string{"media_type", "transcode", "video_decoder", "video_encoder", "subtitles"}),
		transcodeCodecs: desc("transcode_video_codecs", "Video transcodes by source and target codec.",
			[]string{"source_codec", "target_codec"}),

		streamInfo: desc("stream_info", "One series per active stream, describing it. Always 1. Only with --collector.sessions.streams.",
			[]string{"session", "user", "device", "product", "platform", "media_type", "library", "title", "show", "episode",
				"decision", "location", "resolution"}),
		streamBandwidth: desc("stream_bandwidth_bytes_per_second", "Bandwidth reserved for a stream.", []string{"session"}),
		streamBitrate:   desc("stream_media_bitrate_bytes_per_second", "Bitrate of the media a stream is playing. For a transcode, the transcoded output.", []string{"session"}),
		streamProgress:  desc("stream_progress_ratio", "How far through its item a stream is (0-1).", []string{"session"}),
		streamSpeed: desc("stream_transcode_speed_ratio",
			"Transcode speed as a multiple of real time. Below 1 the client will buffer.", []string{"session"}),
		streamsOmitted: desc("streams_omitted", "Active streams left out of the per-stream series because of --collector.sessions.max-streams.", nil),

		updateAvailable: desc("server_update_available", "Whether Plex has found a newer Plex Media Server release.", nil),
		updateInfo:      desc("server_update_info", "The newer release Plex has found. Always 1; present only when an update is available.", []string{"version"}),
		updateChecked:   desc("server_update_last_checked_timestamp_seconds", "Unix time Plex last checked for updates.", nil),

		playback: newPlaybackTracker(client, cfg, logger),

		hostCPU:    desc("host_cpu_utilization_ratio", "Host CPU utilization (0-1), from the server's latest resource sample.", nil),
		processCPU: desc("process_cpu_utilization_ratio", "Plex process CPU utilization (0-1), from the server's latest resource sample.", nil),
		hostMem:    desc("host_memory_utilization_ratio", "Host memory utilization (0-1), from the server's latest resource sample.", nil),
		processMem: desc("process_memory_utilization_ratio", "Plex process memory utilization (0-1), from the server's latest resource sample.", nil),

		activitiesActive: desc("activities_active", "Number of running background activities.", nil),
		activities:       desc("activities", "Running background activities by kind.", []string{"activity"}),
	}

	if cfg.Library {
		c.subs = append(c.subs, subcollector{"library", scrapeOnly(c.collectLibrary)})
	}
	if cfg.Sessions {
		c.subs = append(c.subs, subcollector{"sessions", scrapeOnly(c.collectSessions)})
	}
	if cfg.Resources {
		c.subs = append(c.subs, subcollector{"resources", scrapeOnly(c.collectResources)})
	}
	if cfg.Activities {
		c.subs = append(c.subs, subcollector{"activities", scrapeOnly(c.collectActivities)})
	}
	if cfg.Updates {
		c.subs = append(c.subs, subcollector{"updates", c.collectUpdates})
	}
	if cfg.Playback {
		c.subs = append(c.subs, subcollector{"playback", scrapeOnly(c.playback.collectPlays)})
	}
	if cfg.Bandwidth {
		c.subs = append(c.subs, subcollector{"bandwidth", scrapeOnly(c.playback.collectBandwidth)})
	}
	if cfg.Content {
		c.subs = append(c.subs, subcollector{"content", scrapeOnly(c.content.collect)})
	}
	return c
}

// Run performs background work (the playback poller and the content scan)
// until ctx is cancelled. It returns at once if nothing needs background work.
func (c *Collector) Run(ctx context.Context) {
	var wg sync.WaitGroup
	if c.cfg.Playback || c.cfg.Bandwidth {
		wg.Go(func() { c.playback.run(ctx) })
	}
	if c.cfg.Content {
		wg.Go(func() { c.content.run(ctx) })
	}
	wg.Wait()
}

// withLabels returns a new slice of base followed by extra.
func withLabels(base []string, extra ...string) []string {
	return append(append(make([]string, 0, len(base)+len(extra)), base...), extra...)
}

func desc(name, help string, labels []string) *prometheus.Desc {
	return prometheus.NewDesc(prometheus.BuildFQName(namespace, "", name), help, labels, nil)
}

// Describe implements prometheus.Collector.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{
		c.up, c.serverInfo, c.plexPass, c.transcoderVideoStreams, c.scrapeSuccess, c.scrapeDuration,
		c.libraryItems, c.libraryUnwatched, c.libraryRefreshing, c.libraryLastScanned,
		c.libraryLastAdded, c.libraryCollectionItems,
		c.sessionsActive, c.sessions, c.sessionsBandwidth, c.transcodes, c.transcodeCodecs,
		c.streamInfo, c.streamBandwidth, c.streamBitrate, c.streamProgress, c.streamSpeed, c.streamsOmitted,
		c.updateAvailable, c.updateInfo, c.updateChecked,
		c.hostCPU, c.processCPU, c.hostMem, c.processMem,
		c.activitiesActive, c.activities,
	} {
		ch <- d
	}
	c.content.describe(ch)
	c.playback.describe(ch)
}

// Collect implements prometheus.Collector. A scrape is bounded by
// Config.Timeout.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	c.collect(ch, c.cfg.Timeout)
}

// WithTimeout returns a prometheus.Collector for one scrape of c that
// finishes within timeout, or within Config.Timeout if that is shorter.
// The HTTP handler uses it to stay inside the scrape timeout Prometheus
// sends with each request, so a slow Plex still yields plex_up 0 instead
// of a failed scrape.
func (c *Collector) WithTimeout(timeout time.Duration) prometheus.Collector {
	if timeout <= 0 || timeout > c.cfg.Timeout {
		timeout = c.cfg.Timeout
	}
	return boundedCollector{c, timeout}
}

type boundedCollector struct {
	c       *Collector
	timeout time.Duration
}

func (b boundedCollector) Describe(ch chan<- *prometheus.Desc) { b.c.Describe(ch) }
func (b boundedCollector) Collect(ch chan<- prometheus.Metric) { b.c.collect(ch, b.timeout) }

func (c *Collector) collect(ch chan<- prometheus.Metric, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	info, err := c.client.ServerInfo(ctx)
	if err != nil {
		c.logger.Error("Plex server unreachable", "err", err)
		ch <- gauge(c.up, 0)
		return
	}
	ch <- gauge(c.up, 1)
	ch <- gauge(c.serverInfo, 1, info.FriendlyName, info.MachineIdentifier, info.Version, info.Platform, info.PlatformVersion)
	ch <- gauge(c.plexPass, boolFloat(bool(info.MyPlexSubscription)))
	ch <- gauge(c.transcoderVideoStreams, float64(info.TranscoderActiveVideoSessions))

	var wg sync.WaitGroup
	for _, sub := range c.subs {
		wg.Go(func() {
			start := time.Now()
			metrics, err := sub.collect(ctx, info)
			ch <- gauge(c.scrapeDuration, time.Since(start).Seconds(), sub.name)
			if err != nil {
				c.logger.Warn("collector failed", "collector", sub.name, "err", err)
				ch <- gauge(c.scrapeSuccess, 0, sub.name)
				return
			}
			ch <- gauge(c.scrapeSuccess, 1, sub.name)
			for _, m := range metrics {
				ch <- m
			}
		})
	}
	wg.Wait()
}

// itemType is one kind of item within a library.
type itemType struct {
	name     string
	plexType int
}

// libraryKind describes what the exporter knows how to measure in one type of library.
type libraryKind struct {
	counts      []itemType // what plex_library_items counts
	top         itemType   // the library's main item: movies, shows, artists
	leaf        itemType   // the playable item: movies, episodes, tracks
	video       bool       // watch state, resolution, codec, ratings and genres apply
	collections bool       // the library type supports collections
}

var (
	movieType   = itemType{"movie", plex.TypeMovie}
	showType    = itemType{"show", plex.TypeShow}
	seasonType  = itemType{"season", plex.TypeSeason}
	episodeType = itemType{"episode", plex.TypeEpisode}
	artistType  = itemType{"artist", plex.TypeArtist}
	albumType   = itemType{"album", plex.TypeAlbum}
	trackType   = itemType{"track", plex.TypeTrack}
	photoType   = itemType{"photo", plex.TypePhoto}
)

var libraryKinds = map[string]libraryKind{
	"movie":  {counts: []itemType{movieType}, top: movieType, leaf: movieType, video: true, collections: true},
	"show":   {counts: []itemType{showType, seasonType, episodeType}, top: showType, leaf: episodeType, video: true, collections: true},
	"artist": {counts: []itemType{artistType, albumType, trackType}, top: artistType, leaf: trackType, collections: true},
	"photo":  {counts: []itemType{photoType}, top: photoType, leaf: photoType},
}

// kindOf returns the libraryKind for a library type. Unknown types are
// measured by their top-level items only.
func kindOf(libraryType string) libraryKind {
	if k, ok := libraryKinds[libraryType]; ok {
		return k
	}
	t := itemType{libraryType, 0}
	return libraryKind{counts: []itemType{t}, top: t, leaf: t}
}

// job fetches something from Plex and turns it into metrics.
type job func(ctx context.Context) ([]prometheus.Metric, error)

// runJobs runs jobs with at most limit in flight. It returns the metrics of
// every job, or the first error, in which case the remaining jobs are cancelled.
func runJobs(ctx context.Context, limit int, jobs []job) ([]prometheus.Metric, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu       sync.Mutex
		out      []prometheus.Metric
		firstErr error
		wg       sync.WaitGroup
		sem      = make(chan struct{}, limit)
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
	}
	for _, j := range jobs {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				fail(ctx.Err())
				return
			}
			ms, err := j(ctx)
			if err != nil {
				fail(err)
				return
			}
			mu.Lock()
			out = append(out, ms...)
			mu.Unlock()
		})
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

var unwatchedFilter = url.Values{"unwatched": {"1"}}

func (c *Collector) collectLibrary(ctx context.Context) ([]prometheus.Metric, error) {
	sections, err := c.client.LibrarySections(ctx)
	if err != nil {
		return nil, err
	}

	var (
		metrics []prometheus.Metric
		jobs    []job
	)
	for _, s := range sections {
		labels := []string{s.Key, s.Title, s.Type}
		metrics = append(metrics, gauge(c.libraryRefreshing, boolFloat(bool(s.Refreshing)), labels...))
		if s.ScannedAt > 0 {
			metrics = append(metrics, gauge(c.libraryLastScanned, float64(s.ScannedAt), labels...))
		}

		kind := kindOf(s.Type)
		for _, t := range kind.counts {
			jobs = append(jobs, c.countJob(c.libraryItems, s, t, nil))
			if kind.video {
				jobs = append(jobs, c.countJob(c.libraryUnwatched, s, t, unwatchedFilter))
			}
		}
		jobs = append(jobs, func(ctx context.Context) ([]prometheus.Metric, error) {
			at, err := c.client.LatestAddedAt(ctx, s.Key, kind.leaf.plexType)
			if err != nil || at == 0 {
				return nil, err
			}
			return []prometheus.Metric{gauge(c.libraryLastAdded, float64(at), labels...)}, nil
		})
		if kind.collections && c.cfg.LibraryCollections {
			jobs = append(jobs, func(ctx context.Context) ([]prometheus.Metric, error) {
				cols, err := c.client.LibraryCollections(ctx, s.Key)
				if err != nil {
					return nil, err
				}
				ms := make([]prometheus.Metric, 0, len(cols))
				for _, col := range cols {
					ms = append(ms, gauge(c.libraryCollectionItems, float64(col.ChildCount), withLabels(labels, col.Title, col.RatingKey)...))
				}
				return ms, nil
			})
		}
	}

	counts, err := runJobs(ctx, c.cfg.LibraryConcurrency, jobs)
	if err != nil {
		return nil, err
	}
	return append(metrics, counts...), nil
}

// countJob returns a job that reports how many items of type t, narrowed by
// filter, a library holds.
func (c *Collector) countJob(d *prometheus.Desc, s plex.LibrarySection, t itemType, filter url.Values) job {
	return func(ctx context.Context) ([]prometheus.Metric, error) {
		n, err := c.client.LibraryItemCount(ctx, s.Key, t.plexType, filter)
		if err != nil {
			return nil, err
		}
		return []prometheus.Metric{gauge(d, float64(n), s.Key, s.Title, s.Type, t.name)}, nil
	}
}

func (c *Collector) collectResources(ctx context.Context) ([]prometheus.Metric, error) {
	stats, err := c.client.ResourceStats(ctx)
	if err != nil || stats == nil {
		return nil, err
	}
	return []prometheus.Metric{
		gauge(c.hostCPU, float64(stats.HostCPUUtilization)/100),
		gauge(c.processCPU, float64(stats.ProcessCPUUtilization)/100),
		gauge(c.hostMem, float64(stats.HostMemoryUtilization)/100),
		gauge(c.processMem, float64(stats.ProcessMemoryUtilization)/100),
	}, nil
}

func (c *Collector) collectActivities(ctx context.Context) ([]prometheus.Metric, error) {
	acts, err := c.client.Activities(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, a := range acts {
		counts[orUnknown(a.Type)]++
	}
	types := make([]string, 0, len(counts))
	for t := range counts {
		types = append(types, t)
	}
	sort.Strings(types)

	metrics := []prometheus.Metric{gauge(c.activitiesActive, float64(len(acts)))}
	for _, t := range types {
		metrics = append(metrics, gauge(c.activities, float64(counts[t]), t))
	}
	return metrics, nil
}

func gauge(d *prometheus.Desc, v float64, labels ...string) prometheus.Metric {
	return prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
}

func boolFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// collectUpdates reports the update Plex last found. It does not ask Plex to
// check again: Plex checks on its own schedule.
func (c *Collector) collectUpdates(ctx context.Context, info *plex.ServerInfo) ([]prometheus.Metric, error) {
	st, err := c.client.UpdateStatus(ctx)
	if err != nil {
		return nil, err
	}
	var metrics []prometheus.Metric
	if st.CheckedAt > 0 {
		metrics = append(metrics, gauge(c.updateChecked, float64(st.CheckedAt)))
	}
	newer := ""
	for _, r := range st.Releases {
		if r.Version != "" && r.Version != info.Version {
			newer = r.Version
			break
		}
	}
	if newer == "" {
		return append(metrics, gauge(c.updateAvailable, 0)), nil
	}
	return append(metrics, gauge(c.updateAvailable, 1), gauge(c.updateInfo, 1, newer)), nil
}
