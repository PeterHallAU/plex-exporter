package collector

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
)

// bandwidthMemory is how long processed bandwidth samples are remembered, so
// a sample seen on several polls is only counted once.
const bandwidthMemory = 10 * time.Minute

// playbackTracker polls Plex in the background to keep two kinds of counter:
//
//   - plays and watch time, from /status/sessions. A play is counted when a
//     session is first seen. Watch time is wall-clock time a session spends
//     in the "playing" state between polls, so seeking does not inflate it.
//   - bytes sent, from /statistics/bandwidth, which keeps per-device samples
//     of recent traffic. Each sample is added once.
//
// Counters live in memory and restart from zero when the exporter restarts,
// which Prometheus's rate() and increase() handle.
type playbackTracker struct {
	client    *plex.Client
	logger    *slog.Logger
	interval  time.Duration
	byUser    bool
	plays     bool
	bandwidth bool

	playsDesc, playSecondsDesc, transmitDesc *prometheus.Desc

	mu          sync.Mutex
	playCount   map[playKey]float64
	playSeconds map[playKey]float64
	live        map[string]liveSession // by session key
	playsErr    error                  // outcome of the last sessions poll
	playsPolled bool

	transmitted     map[string]float64 // by location
	samplesSeen     map[sampleKey]bool
	baseline        int64 // samples at or before this time predate the exporter; 0 until the first good poll
	bandwidthErr    error // outcome of the last bandwidth poll
	bandwidthPolled bool
}

type playKey struct{ mediaType, library, decision, location, user string }

type liveSession struct {
	key     playKey
	playing bool
	seenAt  time.Time
}

type sampleKey struct {
	at, account, device int64
	lan                 bool
}

func newPlaybackTracker(client *plex.Client, cfg Config, logger *slog.Logger) *playbackTracker {
	labels := []string{"media_type", "library", "decision", "location"}
	if cfg.SessionsByUser {
		labels = append(labels, "user")
	}
	return &playbackTracker{
		client:    client,
		logger:    logger,
		interval:  cfg.PollInterval,
		byUser:    cfg.SessionsByUser,
		plays:     cfg.Playback,
		bandwidth: cfg.Bandwidth,

		playsDesc:       desc("plays_total", "Playback sessions started since the exporter started.", labels),
		playSecondsDesc: desc("play_seconds_total", "Time spent playing (not paused or buffering) since the exporter started.", labels),
		transmitDesc: desc("transmit_bytes_total",
			"Bytes the server sent and received since the exporter started, from Plex's bandwidth statistics (Plex Pass).",
			[]string{"location"}),

		playCount:   map[playKey]float64{},
		playSeconds: map[playKey]float64{},
		live:        map[string]liveSession{},
		transmitted: map[string]float64{},
		samplesSeen: map[sampleKey]bool{},
	}
}

func (p *playbackTracker) describe(ch chan<- *prometheus.Desc) {
	ch <- p.playsDesc
	ch <- p.playSecondsDesc
	ch <- p.transmitDesc
}

// run polls every interval until ctx is cancelled.
func (p *playbackTracker) run(ctx context.Context) {
	t := time.NewTicker(p.interval)
	defer t.Stop()
	for {
		p.poll(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// poll makes one round of requests. Each request is bounded by the poll interval.
func (p *playbackTracker) poll(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, p.interval)
	defer cancel()
	if p.plays {
		sessions, err := p.client.Sessions(ctx)
		p.recordSessions(sessions, err, now)
	}
	if p.bandwidth {
		samples, err := p.client.BandwidthSamples(ctx)
		p.recordBandwidth(samples, err)
	}
}

func (p *playbackTracker) recordSessions(sessions []plex.Session, err error, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.logTransition("sessions", p.playsErr, err)
	p.playsErr, p.playsPolled = err, true
	if err != nil {
		return // keep live sessions: the next good poll carries on from them
	}

	// Elapsed time between polls is capped so that a long gap (Plex down,
	// laptop asleep) is not counted as hours of playback.
	maxGap := 2 * p.interval
	current := make(map[string]liveSession, len(sessions))
	for _, s := range sessions {
		id := s.Key()
		if id == "" {
			continue
		}
		key := playKey{
			mediaType: orUnknown(s.Type),
			library:   orUnknown(s.LibrarySectionTitle),
			decision:  streamDecision(s),
			location:  sessionLocation(s),
		}
		if p.byUser {
			key.user = orUnknown(s.User.Title)
		}
		playing := s.Player.State == "playing"

		prev, known := p.live[id]
		if !known {
			p.playCount[key]++
			p.playSeconds[key] += 0 // create the series at zero
		} else {
			// Credit the whole gap if the session played throughout, half if
			// it started or stopped playing during it, none otherwise.
			gap := min(now.Sub(prev.seenAt), maxGap).Seconds()
			switch {
			case prev.playing && playing:
				p.playSeconds[key] += gap
			case prev.playing || playing:
				p.playSeconds[key] += gap / 2
			}
		}
		current[id] = liveSession{key: key, playing: playing, seenAt: now}
	}
	p.live = current
}

func (p *playbackTracker) recordBandwidth(samples []plex.BandwidthSample, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.logTransition("bandwidth", p.bandwidthErr, err)
	p.bandwidthErr, p.bandwidthPolled = err, true
	if err != nil {
		return
	}

	var newest int64
	for _, s := range samples {
		newest = max(newest, int64(s.At))
	}
	if p.baseline == 0 {
		// Plex returns samples from before the exporter started. Counting
		// them would add a burst of old traffic, so start after them.
		p.baseline = max(newest, 1)
		p.transmitted["lan"] += 0
		p.transmitted["wan"] += 0
		return
	}
	for _, s := range samples {
		k := sampleKey{int64(s.At), int64(s.AccountID), int64(s.DeviceID), bool(s.Lan)}
		if k.at <= p.baseline || p.samplesSeen[k] {
			continue
		}
		p.samplesSeen[k] = true
		loc := "wan"
		if s.Lan {
			loc = "lan"
		}
		p.transmitted[loc] += float64(s.Bytes)
	}
	cutoff := newest - int64(bandwidthMemory/time.Second)
	for k := range p.samplesSeen {
		if k.at < cutoff {
			delete(p.samplesSeen, k)
		}
	}
}

// logTransition logs when a poll starts or stops failing, rather than on
// every poll, so a permanent failure (no Plex Pass) does not flood the log.
func (p *playbackTracker) logTransition(source string, prev, err error) {
	switch {
	case err != nil && prev == nil:
		p.logger.Warn("background poll failing", "source", source, "err", err)
	case err == nil && prev != nil:
		p.logger.Info("background poll recovered", "source", source)
	}
}

var errNotPolled = errors.New("first poll has not finished yet")

// collectPlays serves the play counters. It fails while the latest sessions poll failed.
func (p *playbackTracker) collectPlays(context.Context) ([]prometheus.Metric, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.playsPolled {
		return nil, errNotPolled
	}
	if p.playsErr != nil {
		return nil, p.playsErr
	}
	metrics := make([]prometheus.Metric, 0, 2*len(p.playCount))
	for k, n := range p.playCount {
		labels := []string{k.mediaType, k.library, k.decision, k.location}
		if p.byUser {
			labels = append(labels, k.user)
		}
		metrics = append(metrics,
			prometheus.MustNewConstMetric(p.playsDesc, prometheus.CounterValue, n, labels...),
			prometheus.MustNewConstMetric(p.playSecondsDesc, prometheus.CounterValue, p.playSeconds[k], labels...),
		)
	}
	return metrics, nil
}

// collectBandwidth serves the bytes-sent counter. It fails while the latest bandwidth poll failed.
func (p *playbackTracker) collectBandwidth(context.Context) ([]prometheus.Metric, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.bandwidthPolled {
		return nil, errNotPolled
	}
	if p.bandwidthErr != nil {
		return nil, p.bandwidthErr
	}
	metrics := make([]prometheus.Metric, 0, len(p.transmitted))
	for loc, n := range p.transmitted {
		metrics = append(metrics, prometheus.MustNewConstMetric(p.transmitDesc, prometheus.CounterValue, n, loc))
	}
	return metrics, nil
}
