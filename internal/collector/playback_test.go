package collector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// newTracker returns a playback tracker with no client: tests feed it poll results directly.
func newTracker(cfg Config) *playbackTracker {
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 10 * time.Second
	}
	cfg.Playback, cfg.Bandwidth = true, true
	return New(nil, cfg, nil).playback
}

// trackerRegistry exposes a tracker's counters for comparison.
func trackerRegistry(t *testing.T, p *playbackTracker) *prometheus.Registry {
	t.Helper()
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectorFunc{p})
	return reg
}

type collectorFunc struct{ p *playbackTracker }

func (c collectorFunc) Describe(ch chan<- *prometheus.Desc) { c.p.describe(ch) }
func (c collectorFunc) Collect(ch chan<- prometheus.Metric) {
	for _, f := range []func(context.Context) ([]prometheus.Metric, error){c.p.collectPlays, c.p.collectBandwidth} {
		ms, _ := f(context.Background())
		for _, m := range ms {
			ch <- m
		}
	}
}

func movieSession(key, state string) plex.Session {
	return plex.Session{
		Type: "movie", LibrarySectionTitle: "Movies",
		User:    plex.SessionUser{Title: "alice"},
		Player:  plex.SessionPlayer{State: state, Local: true},
		Session: plex.SessionDetail{ID: key, Location: "lan"},
	}
}

const playsHeader = `
# HELP plex_play_seconds_total Time spent playing (not paused or buffering) since the exporter started.
# TYPE plex_play_seconds_total counter
`

func TestPlayCountingAndWatchTime(t *testing.T) {
	p := newTracker(Config{})
	t0 := time.Unix(1734400000, 0)
	poll := func(at time.Duration, sessions ...plex.Session) { p.recordSessions(sessions, nil, t0.Add(at)) }

	poll(0, movieSession("a", "playing"))                // new play, no time yet
	poll(10*time.Second, movieSession("a", "playing"))   // +10
	poll(20*time.Second, movieSession("a", "paused"))    // paused during the gap: +5
	poll(30*time.Second, movieSession("a", "paused"))    // +0
	poll(40*time.Second, movieSession("a", "buffering")) // +0
	poll(50 * time.Second)                               // ended
	poll(60*time.Second, movieSession("b", "playing"))   // second play
	poll(2*time.Hour, movieSession("b", "playing"))      // long gap capped at 2 intervals: +20

	expected := playsHeader + `plex_play_seconds_total{decision="direct_play",library="Movies",location="lan",media_type="movie"} 35
# HELP plex_plays_total Playback sessions started since the exporter started.
# TYPE plex_plays_total counter
plex_plays_total{decision="direct_play",library="Movies",location="lan",media_type="movie"} 2
`
	if err := testutil.GatherAndCompare(trackerRegistry(t, p), strings.NewReader(expected), "plex_plays_total", "plex_play_seconds_total"); err != nil {
		t.Error(err)
	}
}

func TestPlayCountersByUser(t *testing.T) {
	p := newTracker(Config{SessionsByUser: true})
	p.recordSessions([]plex.Session{movieSession("a", "playing")}, nil, time.Unix(0, 0))
	expected := `
# HELP plex_plays_total Playback sessions started since the exporter started.
# TYPE plex_plays_total counter
plex_plays_total{decision="direct_play",library="Movies",location="lan",media_type="movie",user="alice"} 1
`
	if err := testutil.GatherAndCompare(trackerRegistry(t, p), strings.NewReader(expected), "plex_plays_total"); err != nil {
		t.Error(err)
	}
}

func TestPlayCountersSurviveFailedPoll(t *testing.T) {
	p := newTracker(Config{})
	t0 := time.Unix(1734400000, 0)
	p.recordSessions([]plex.Session{movieSession("a", "playing")}, nil, t0)
	p.recordSessions(nil, errors.New("plex down"), t0.Add(10*time.Second))
	if _, err := p.collectPlays(context.Background()); err == nil {
		t.Error("collectPlays succeeded after a failed poll")
	}
	// The session is still live after the outage, so it is not counted again.
	p.recordSessions([]plex.Session{movieSession("a", "playing")}, nil, t0.Add(20*time.Second))
	expected := playsHeader + `plex_play_seconds_total{decision="direct_play",library="Movies",location="lan",media_type="movie"} 20
# HELP plex_plays_total Playback sessions started since the exporter started.
# TYPE plex_plays_total counter
plex_plays_total{decision="direct_play",library="Movies",location="lan",media_type="movie"} 1
`
	if err := testutil.GatherAndCompare(trackerRegistry(t, p), strings.NewReader(expected), "plex_plays_total", "plex_play_seconds_total"); err != nil {
		t.Error(err)
	}
}

func TestCollectBeforeFirstPoll(t *testing.T) {
	p := newTracker(Config{})
	if _, err := p.collectPlays(context.Background()); err == nil {
		t.Error("collectPlays succeeded before any poll")
	}
	if _, err := p.collectBandwidth(context.Background()); err == nil {
		t.Error("collectBandwidth succeeded before any poll")
	}
}

func sample(at int64, account, device int64, lan bool, bytes int64) plex.BandwidthSample {
	return plex.BandwidthSample{At: plex.Int(at), AccountID: plex.Int(account), DeviceID: plex.Int(device), Lan: plex.Bool(lan), Bytes: plex.Int(bytes)}
}

func TestTransmitBytes(t *testing.T) {
	p := newTracker(Config{})
	// First poll: samples predate the exporter and only set the baseline.
	p.recordBandwidth([]plex.BandwidthSample{sample(100, 1, 1, true, 999), sample(110, 1, 1, true, 999)}, nil)
	// Second poll: old samples again plus two new ones.
	p.recordBandwidth([]plex.BandwidthSample{
		sample(110, 1, 1, true, 999),
		sample(120, 1, 1, true, 1000), sample(120, 2, 2, false, 500),
	}, nil)
	// Third poll: the 120 samples are repeated and must not be counted twice.
	p.recordBandwidth([]plex.BandwidthSample{
		sample(120, 1, 1, true, 1000), sample(120, 2, 2, false, 500),
		sample(130, 1, 1, true, 200),
	}, nil)

	expected := `
# HELP plex_transmit_bytes_total Bytes the server sent and received since the exporter started, from Plex's bandwidth statistics (Plex Pass).
# TYPE plex_transmit_bytes_total counter
plex_transmit_bytes_total{location="lan"} 1200
plex_transmit_bytes_total{location="wan"} 500
`
	if err := testutil.GatherAndCompare(trackerRegistry(t, p), strings.NewReader(expected), "plex_transmit_bytes_total"); err != nil {
		t.Error(err)
	}

	p.recordBandwidth(nil, errors.New("401 Unauthorized"))
	if _, err := p.collectBandwidth(context.Background()); err == nil {
		t.Error("collectBandwidth succeeded after a failed poll")
	}
}

func TestTransmitBaselineWaitsForSuccess(t *testing.T) {
	p := newTracker(Config{})
	p.recordBandwidth(nil, errors.New("timeout"))
	p.recordBandwidth([]plex.BandwidthSample{sample(100, 1, 1, true, 999)}, nil) // baseline
	p.recordBandwidth([]plex.BandwidthSample{sample(100, 1, 1, true, 999), sample(110, 1, 1, true, 7)}, nil)
	expected := `
# HELP plex_transmit_bytes_total Bytes the server sent and received since the exporter started, from Plex's bandwidth statistics (Plex Pass).
# TYPE plex_transmit_bytes_total counter
plex_transmit_bytes_total{location="lan"} 7
plex_transmit_bytes_total{location="wan"} 0
`
	if err := testutil.GatherAndCompare(trackerRegistry(t, p), strings.NewReader(expected), "plex_transmit_bytes_total"); err != nil {
		t.Error(err)
	}
}

// Run polls the real (fake) server in the background and the counters reach a scrape.
func TestPlaybackRun(t *testing.T) {
	srv := fakePlex(t, nil)
	reg, c := newTestCollectorWith(t, srv.URL, Config{Playback: true, Bandwidth: true, PollInterval: 20 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	defer func() {
		cancel()
		<-done
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		n, _ := testutil.GatherAndCount(reg, "plex_plays_total")
		b, _ := testutil.GatherAndCount(reg, "plex_transmit_bytes_total")
		if n == 3 && b == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %d play series and %d transmit series, want 3 and 2", n, b)
		}
		time.Sleep(10 * time.Millisecond)
	}
	expected := `
# HELP plex_scrape_collector_success Whether a collector succeeded on the last scrape.
# TYPE plex_scrape_collector_success gauge
plex_scrape_collector_success{collector="bandwidth"} 1
plex_scrape_collector_success{collector="playback"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_scrape_collector_success"); err != nil {
		t.Error(err)
	}
}
