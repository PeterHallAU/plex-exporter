package collector

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
)

// contentRetryInterval is how soon a failed content scan is retried.
const contentRetryInterval = 5 * time.Minute

// contentCollector describes what libraries contain: size on disk, running
// time, resolution, codec, content rating, decade, genre and studio.
//
// Unlike the other collectors it does not query Plex during a scrape. A scan
// reads every item's metadata, which for a large library is tens of megabytes,
// and a library's make-up changes slowly. So scans run in the background every
// interval, and collect serves the result of the last successful scan. A
// failed scan keeps the previous result, and plex_content_refresh_success and
// plex_content_last_success_timestamp_seconds show how stale it is.
type contentCollector struct {
	client      *plex.Client
	logger      *slog.Logger
	interval    time.Duration
	timeout     time.Duration
	topStudios  int
	concurrency int

	size, duration, resolution, videoCodec  *prometheus.Desc
	rating, decade, genre, studio           *prometheus.Desc
	lastSuccess, refreshOK, refreshDuration *prometheus.Desc

	mu        sync.Mutex
	attempted bool
	snapshot  []prometheus.Metric
	lastOK    time.Time
	lastErr   error
	lastTook  time.Duration
}

func newContentCollector(client *plex.Client, cfg Config, logger *slog.Logger, itemLabels []string) *contentCollector {
	if cfg.ContentInterval <= 0 {
		cfg.ContentInterval = time.Hour
	}
	if cfg.ContentTimeout <= 0 {
		cfg.ContentTimeout = 5 * time.Minute
	}
	by := func(label string) []string { return withLabels(itemLabels, label) }
	return &contentCollector{
		client:      client,
		logger:      logger,
		interval:    cfg.ContentInterval,
		timeout:     cfg.ContentTimeout,
		topStudios:  cfg.ContentTopStudios,
		concurrency: cfg.LibraryConcurrency,

		size:     desc("content_size_bytes", "Total size of a library's media files, from the last content scan.", itemLabels),
		duration: desc("content_duration_seconds", "Total running time of a library's items, from the last content scan.", itemLabels),
		resolution: desc("content_resolution_items",
			"Items in a movie or TV library by the video resolution of their first version, from the last content scan.", by("resolution")),
		videoCodec: desc("content_video_codec_items",
			"Items in a movie or TV library by the video codec of their first version, from the last content scan.", by("codec")),
		rating: desc("content_rating_items",
			"Items in a movie or TV library by content rating, from the last content scan.", by("content_rating")),
		decade: desc("content_decade_items",
			"Items in a movie or TV library by decade of release, from the last content scan.", by("decade")),
		genre: desc("content_genre_items",
			"Items in a movie or TV library by genre, from the last content scan. An item with several genres is counted in each.", by("genre")),
		studio: desc("content_studio_items",
			"Items in a movie or TV library from the studios with the most items, with the rest under \"other\", from the last content scan.", by("studio")),
		lastSuccess:     desc("content_last_success_timestamp_seconds", "Unix time the last successful content scan finished.", nil),
		refreshOK:       desc("content_refresh_success", "Whether the most recent content scan succeeded.", nil),
		refreshDuration: desc("content_refresh_duration_seconds", "How long the most recent content scan took.", nil),
	}
}

func (cc *contentCollector) describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{
		cc.size, cc.duration, cc.resolution, cc.videoCodec,
		cc.rating, cc.decade, cc.genre, cc.studio,
		cc.lastSuccess, cc.refreshOK, cc.refreshDuration,
	} {
		ch <- d
	}
}

// collect serves the last successful scan. It fails only until a scan has succeeded.
func (cc *contentCollector) collect(context.Context) ([]prometheus.Metric, error) {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	if cc.lastOK.IsZero() {
		if !cc.attempted {
			return nil, errors.New("first content scan has not finished yet")
		}
		return nil, fmt.Errorf("no content scan has succeeded yet: %w", cc.lastErr)
	}
	out := make([]prometheus.Metric, 0, len(cc.snapshot)+3)
	out = append(out, cc.snapshot...)
	return append(out,
		gauge(cc.lastSuccess, float64(cc.lastOK.UnixMilli())/1000),
		gauge(cc.refreshOK, boolFloat(cc.lastErr == nil)),
		gauge(cc.refreshDuration, cc.lastTook.Seconds()),
	), nil
}

// run scans now and then every interval until ctx is cancelled. A failed scan
// is retried sooner.
func (cc *contentCollector) run(ctx context.Context) {
	for {
		wait := cc.interval
		if err := cc.refresh(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			wait = min(contentRetryInterval, cc.interval)
			cc.logger.Warn("content scan failed", "err", err, "retry_in", wait)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// refresh runs one scan and records its outcome.
func (cc *contentCollector) refresh(ctx context.Context) error {
	start := time.Now()
	metrics, err := cc.scan(ctx)
	took := time.Since(start)

	cc.mu.Lock()
	defer cc.mu.Unlock()
	cc.attempted = true
	cc.lastTook = took
	cc.lastErr = err
	if err == nil {
		cc.snapshot = metrics
		cc.lastOK = time.Now()
		cc.logger.Info("content scan finished", "took", took.Round(time.Millisecond), "series", len(metrics))
	}
	return err
}

func (cc *contentCollector) scan(ctx context.Context) ([]prometheus.Metric, error) {
	ctx, cancel := context.WithTimeout(ctx, cc.timeout)
	defer cancel()

	sections, err := cc.client.LibrarySections(ctx)
	if err != nil {
		return nil, err
	}
	// Libraries are scanned one at a time to keep the load on Plex low.
	var out []prometheus.Metric
	for _, s := range sections {
		ms, err := cc.scanSection(ctx, s)
		if err != nil {
			return nil, fmt.Errorf("library %q: %w", s.Title, err)
		}
		out = append(out, ms...)
	}
	return out, nil
}

// attrCounts tallies descriptive attributes of a library's main items.
type attrCounts struct {
	rating, decade, studio map[string]int
}

func (a *attrCounts) add(it plex.Item) {
	a.rating[orUnknown(strings.TrimSpace(it.ContentRating))]++
	a.decade[decadeOf(int(it.Year))]++
	a.studio[orUnknown(strings.TrimSpace(it.Studio))]++
}

func (cc *contentCollector) scanSection(ctx context.Context, s plex.LibrarySection) ([]prometheus.Metric, error) {
	kind := kindOf(s.Type)
	leafLabels := []string{s.Key, s.Title, s.Type, kind.leaf.name}
	topLabels := []string{s.Key, s.Title, s.Type, kind.top.name}

	// For movie libraries the main and playable items are the same, so one
	// pass gathers everything. TV libraries need a second pass over shows.
	samePass := kind.top.plexType == kind.leaf.plexType
	attrs := attrCounts{rating: map[string]int{}, decade: map[string]int{}, studio: map[string]int{}}
	resolutions, codecs := map[string]int{}, map[string]int{}
	var bytes, seconds float64

	err := cc.client.LibraryItems(ctx, s.Key, kind.leaf.plexType, func(items []plex.Item) error {
		for _, it := range items {
			bytes += itemBytes(it)
			seconds += itemSeconds(it)
			if kind.video {
				res, codec := primaryVideo(it)
				resolutions[res]++
				codecs[codec]++
				if samePass {
					attrs.add(it)
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	out := []prometheus.Metric{
		gauge(cc.size, bytes, leafLabels...),
		gauge(cc.duration, seconds, leafLabels...),
	}
	if !kind.video {
		return out, nil
	}
	out = append(out, tally(cc.resolution, resolutions, leafLabels)...)
	out = append(out, tally(cc.videoCodec, codecs, leafLabels)...)

	if !samePass {
		err := cc.client.LibraryItems(ctx, s.Key, kind.top.plexType, func(items []plex.Item) error {
			for _, it := range items {
				attrs.add(it)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	out = append(out, tally(cc.rating, attrs.rating, topLabels)...)
	out = append(out, tally(cc.decade, attrs.decade, topLabels)...)
	if cc.topStudios > 0 {
		out = append(out, tally(cc.studio, topN(attrs.studio, cc.topStudios), topLabels)...)
	}

	genres, err := cc.genreCounts(ctx, s, kind.top, topLabels)
	if err != nil {
		return nil, err
	}
	return append(out, genres...), nil
}

// genreCounts counts items per genre with one filtered count per genre.
// Listings can truncate an item's genre list, so the scan cannot tally them.
func (cc *contentCollector) genreCounts(ctx context.Context, s plex.LibrarySection, t itemType, labels []string) ([]prometheus.Metric, error) {
	tags, err := cc.client.LibraryTags(ctx, s.Key, "genre")
	if err != nil {
		return nil, err
	}
	// Two tags can share a title; report them as one series so labels stay unique.
	keysByTitle := map[string][]string{}
	for _, tag := range tags {
		title := strings.TrimSpace(tag.Title)
		if title == "" || tag.Key == "" {
			continue
		}
		keysByTitle[title] = append(keysByTitle[title], tag.Key)
	}
	jobs := make([]job, 0, len(keysByTitle))
	for title, keys := range keysByTitle {
		jobs = append(jobs, func(ctx context.Context) ([]prometheus.Metric, error) {
			var total int64
			for _, k := range keys {
				n, err := cc.client.LibraryItemCount(ctx, s.Key, t.plexType, url.Values{"genre": {k}})
				if err != nil {
					return nil, err
				}
				total += n
			}
			return []prometheus.Metric{gauge(cc.genre, float64(total), withLabels(labels, title)...)}, nil
		})
	}
	return runJobs(ctx, cc.concurrency, jobs)
}

// itemBytes sums the file sizes of every version of an item.
func itemBytes(it plex.Item) float64 {
	var b float64
	for _, m := range it.Media {
		for _, p := range m.Part {
			b += float64(p.Size)
		}
	}
	return b
}

// itemSeconds returns an item's running time.
func itemSeconds(it plex.Item) float64 {
	ms := it.Duration
	if ms == 0 && len(it.Media) > 0 {
		ms = it.Media[0].Duration
	}
	return float64(ms) / 1000
}

// primaryVideo returns the resolution and codec of an item's first version.
func primaryVideo(it plex.Item) (resolution, codec string) {
	if len(it.Media) == 0 {
		return "unknown", "unknown"
	}
	m := it.Media[0]
	return orUnknown(strings.ToLower(strings.TrimSpace(m.VideoResolution))),
		orUnknown(strings.ToLower(strings.TrimSpace(m.VideoCodec)))
}

// decadeOf returns e.g. "1990s" for 1995, or "unknown" for a missing year.
func decadeOf(year int) string {
	if year <= 0 {
		return "unknown"
	}
	return fmt.Sprintf("%ds", year/10*10)
}

// topN keeps the n largest counts, ties broken by name, and sums the rest under "other".
func topN(counts map[string]int, n int) map[string]int {
	if len(counts) <= n {
		return counts
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if c := cmp.Compare(counts[b], counts[a]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	out := make(map[string]int, n+1)
	for _, name := range names[:n] {
		out[name] = counts[name]
	}
	for _, name := range names[n:] {
		out["other"] += counts[name] // merges with a studio actually named "other"
	}
	return out
}

// tally turns counts into one gauge per value, labelled with labels plus the value.
func tally(d *prometheus.Desc, counts map[string]int, labels []string) []prometheus.Metric {
	out := make([]prometheus.Metric, 0, len(counts))
	for value, n := range counts {
		out = append(out, gauge(d, float64(n), withLabels(labels, value)...))
	}
	return out
}
