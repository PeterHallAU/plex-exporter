package collector

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

const testToken = "test-token"

// itemCounts maps "sectionKey:type[:filter]" to the total size the fake server reports.
var itemCounts = map[string]int{
	"1:1": 120, "2:2": 10, "2:3": 25, "2:4": 300,
	"3:8": 5, "3:9": 12, "3:10": 150,
	"1:1:unwatched": 30, "2:2:unwatched": 4, "2:3:unwatched": 9, "2:4:unwatched": 80,
	"1:1:genre=10": 2, "1:1:genre=11": 1, "1:1:genre=12": 1, "2:2:genre=20": 2,
}

// latestAdded maps "sectionKey:type" to the addedAt of the newest item.
var latestAdded = map[string]int{"1:1": 1734300000, "2:4": 1734300100, "3:10": 1734300200}

// fakePlex serves the fixtures in testdata. Paths listed in fail answer with that status.
func fakePlex(t *testing.T, fail map[string]int) *httptest.Server {
	t.Helper()
	files := map[string]string{
		"/":                     "root.json",
		"/library/sections":     "sections.json",
		"/status/sessions":      "sessions.json",
		"/statistics/resources": "resources.json",
		"/activities":           "activities.json",
		"/updater/status":       "updater_status.json",
		"/statistics/bandwidth": "bandwidth.json",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if code, ok := fail[r.URL.Path]; ok {
			w.WriteHeader(code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if name, ok := files[r.URL.Path]; ok {
			_, _ = w.Write(readFixture(t, name))
			return
		}
		if r.URL.Path == "/status/sessions/history/all" {
			if r.URL.Query().Get("viewedAt>") == "" || r.URL.Query().Get("sort") != "viewedAt:desc" {
				t.Errorf("history request without the date filter or sort: %s", r.URL)
			}
			servePaged(t, w, r, "history.json")
			return
		}
		if rest, ok := strings.CutPrefix(r.URL.Path, "/library/sections/"); ok {
			key, sub, _ := strings.Cut(rest, "/")
			switch sub {
			case "all":
				serveSectionAll(t, w, r, key)
				return
			case "collections", "genre":
				name := sub + "_" + key + ".json"
				if _, err := os.Stat(filepath.Join("testdata", name)); err != nil {
					_, _ = w.Write([]byte(`{"MediaContainer":{"size":0}}`))
					return
				}
				_, _ = w.Write(readFixture(t, name))
				return
			}
		}
		t.Errorf("unexpected request: %s", r.URL)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// serveSectionAll answers /library/sections/{key}/all: item counts (page
// size 0), the newest item (sorted, page size 1), or a paginated listing
// from testdata/items_{key}_{type}.json.
func serveSectionAll(t *testing.T, w http.ResponseWriter, r *http.Request, key string) {
	q := r.URL.Query()
	typ := q.Get("type")
	size, _ := strconv.Atoi(q.Get("X-Plex-Container-Size"))
	switch {
	case q.Get("X-Plex-Container-Size") == "0":
		k := key + ":" + typ
		if q.Get("unwatched") == "1" {
			k += ":unwatched"
		}
		if g := q.Get("genre"); g != "" {
			k += ":genre=" + g
		}
		n, ok := itemCounts[k]
		if !ok {
			t.Errorf("no item count for %q (%s)", k, r.URL)
		}
		_, _ = fmt.Fprintf(w, `{"MediaContainer":{"size":0,"totalSize":%d}}`, n)
	case q.Get("sort") == "addedAt:desc" && size == 1:
		at, ok := latestAdded[key+":"+typ]
		if !ok {
			t.Errorf("no latest item for %s:%s", key, typ)
		}
		_, _ = fmt.Fprintf(w, `{"MediaContainer":{"size":1,"Metadata":[{"addedAt":%d}]}}`, at)
	default:
		servePaged(t, w, r, "items_"+key+"_"+typ+".json")
	}
}

// servePaged answers with the page of the JSON array in fixture that the
// request's X-Plex-Container-Start and -Size ask for.
func servePaged(t *testing.T, w http.ResponseWriter, r *http.Request, fixture string) {
	q := r.URL.Query()
	size, _ := strconv.Atoi(q.Get("X-Plex-Container-Size"))
	start, _ := strconv.Atoi(q.Get("X-Plex-Container-Start"))
	var items []json.RawMessage
	if err := json.Unmarshal(readFixture(t, fixture), &items); err != nil {
		t.Errorf("fixture %s: %v", fixture, err)
	}
	page := items[min(start, len(items)):min(start+size, len(items))]
	b, _ := json.Marshal(map[string]any{"MediaContainer": map[string]any{
		"size": len(page), "totalSize": len(items), "Metadata": page,
	}})
	_, _ = w.Write(b)
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Errorf("reading fixture: %v", err)
	}
	return b
}

func newTestCollector(t *testing.T, url string, cfg Config) *prometheus.Registry {
	reg, _ := newTestCollectorWith(t, url, cfg)
	return reg
}

func newTestCollectorWith(t *testing.T, url string, cfg Config) (*prometheus.Registry, *Collector) {
	t.Helper()
	client, err := plex.NewClient(url, testToken, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	c := New(client, cfg, nil)
	reg := prometheus.NewRegistry()
	reg.MustRegister(c)
	return reg, c
}

var allCollectors = Config{Library: true, LibraryCollections: true, Sessions: true, Resources: true, Activities: true}

func TestCollectAll(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, allCollectors)

	expected := `
# HELP plex_activities Running background activities by kind.
# TYPE plex_activities gauge
plex_activities{activity="library.update.section"} 2
plex_activities{activity="media.generate.bif"} 1
# HELP plex_activities_active Number of running background activities.
# TYPE plex_activities_active gauge
plex_activities_active 3
# HELP plex_host_cpu_utilization_ratio Host CPU utilization (0-1), from the server's latest resource sample.
# TYPE plex_host_cpu_utilization_ratio gauge
plex_host_cpu_utilization_ratio 0.125
# HELP plex_host_memory_utilization_ratio Host memory utilization (0-1), from the server's latest resource sample.
# TYPE plex_host_memory_utilization_ratio gauge
plex_host_memory_utilization_ratio 0.51
# HELP plex_library_items Number of items in a library, by item type.
# TYPE plex_library_items gauge
plex_library_items{item_type="album",library="Music",library_type="artist",section_id="3"} 12
plex_library_items{item_type="artist",library="Music",library_type="artist",section_id="3"} 5
plex_library_items{item_type="episode",library="TV Shows",library_type="show",section_id="2"} 300
plex_library_items{item_type="movie",library="Movies",library_type="movie",section_id="1"} 120
plex_library_items{item_type="season",library="TV Shows",library_type="show",section_id="2"} 25
plex_library_items{item_type="show",library="TV Shows",library_type="show",section_id="2"} 10
plex_library_items{item_type="track",library="Music",library_type="artist",section_id="3"} 150
# HELP plex_library_collection_items Number of items in a collection.
# TYPE plex_library_collection_items gauge
plex_library_collection_items{collection="Disney",collection_id="501",library="Movies",library_type="movie",section_id="1"} 42
plex_library_collection_items{collection="Marvel Cinematic Universe",collection_id="502",library="Movies",library_type="movie",section_id="1"} 23
# HELP plex_library_last_added_timestamp_seconds Unix time the newest playable item (movie, episode, track or photo) was added to a library.
# TYPE plex_library_last_added_timestamp_seconds gauge
plex_library_last_added_timestamp_seconds{library="Movies",library_type="movie",section_id="1"} 1734300000
plex_library_last_added_timestamp_seconds{library="Music",library_type="artist",section_id="3"} 1734300200
plex_library_last_added_timestamp_seconds{library="TV Shows",library_type="show",section_id="2"} 1734300100
# HELP plex_library_last_scanned_timestamp_seconds Unix time a library was last scanned.
# TYPE plex_library_last_scanned_timestamp_seconds gauge
plex_library_last_scanned_timestamp_seconds{library="Movies",library_type="movie",section_id="1"} 1.7342e+09
plex_library_last_scanned_timestamp_seconds{library="Music",library_type="artist",section_id="3"} 1.7342002e+09
plex_library_last_scanned_timestamp_seconds{library="TV Shows",library_type="show",section_id="2"} 1.7342001e+09
# HELP plex_library_refreshing Whether a library is being scanned or refreshed.
# TYPE plex_library_refreshing gauge
plex_library_refreshing{library="Movies",library_type="movie",section_id="1"} 0
plex_library_refreshing{library="Music",library_type="artist",section_id="3"} 0
plex_library_refreshing{library="TV Shows",library_type="show",section_id="2"} 1
# HELP plex_library_unwatched_items Number of unwatched items in a movie or TV library, by item type, as seen by the token's user.
# TYPE plex_library_unwatched_items gauge
plex_library_unwatched_items{item_type="episode",library="TV Shows",library_type="show",section_id="2"} 80
plex_library_unwatched_items{item_type="movie",library="Movies",library_type="movie",section_id="1"} 30
plex_library_unwatched_items{item_type="season",library="TV Shows",library_type="show",section_id="2"} 9
plex_library_unwatched_items{item_type="show",library="TV Shows",library_type="show",section_id="2"} 4
# HELP plex_process_cpu_utilization_ratio Plex process CPU utilization (0-1), from the server's latest resource sample.
# TYPE plex_process_cpu_utilization_ratio gauge
plex_process_cpu_utilization_ratio 0.0325
# HELP plex_process_memory_utilization_ratio Plex process memory utilization (0-1), from the server's latest resource sample.
# TYPE plex_process_memory_utilization_ratio gauge
plex_process_memory_utilization_ratio 0.055
# HELP plex_scrape_collector_success Whether a collector succeeded on the last scrape.
# TYPE plex_scrape_collector_success gauge
plex_scrape_collector_success{collector="activities"} 1
plex_scrape_collector_success{collector="library"} 1
plex_scrape_collector_success{collector="resources"} 1
plex_scrape_collector_success{collector="sessions"} 1
# HELP plex_server_info Plex Media Server identity. Always 1.
# TYPE plex_server_info gauge
plex_server_info{machine_id="abc123",platform="Linux",platform_version="6.1",server_name="Test Server",version="1.41.3.9314-a0bfb8370"} 1
# HELP plex_server_plex_pass Whether the server owner has an active Plex Pass subscription.
# TYPE plex_server_plex_pass gauge
plex_server_plex_pass 1
# HELP plex_sessions Active playback sessions by media type, player state, stream decision and network location.
# TYPE plex_sessions gauge
plex_sessions{decision="direct_play",location="lan",media_type="episode",state="playing"} 1
plex_sessions{decision="direct_stream",location="lan",media_type="track",state="playing"} 1
plex_sessions{decision="transcode",location="wan",media_type="movie",state="paused"} 1
# HELP plex_sessions_active Number of active playback sessions.
# TYPE plex_sessions_active gauge
plex_sessions_active 3
# HELP plex_sessions_bandwidth_bytes_per_second Bandwidth used by active sessions, by network location.
# TYPE plex_sessions_bandwidth_bytes_per_second gauge
plex_sessions_bandwidth_bytes_per_second{location="lan"} 1.25e+06
plex_sessions_bandwidth_bytes_per_second{location="wan"} 500000
# HELP plex_transcoder_active_video_sessions Video transcodes currently running, as reported by the server.
# TYPE plex_transcoder_active_video_sessions gauge
plex_transcoder_active_video_sessions 1
# HELP plex_up Whether the Plex Media Server answered the last scrape (1) or not (0).
# TYPE plex_up gauge
plex_up 1
`
	names := []string{
		"plex_activities", "plex_activities_active",
		"plex_host_cpu_utilization_ratio", "plex_host_memory_utilization_ratio",
		"plex_process_cpu_utilization_ratio", "plex_process_memory_utilization_ratio",
		"plex_library_items", "plex_library_last_scanned_timestamp_seconds", "plex_library_refreshing",
		"plex_library_collection_items", "plex_library_last_added_timestamp_seconds", "plex_library_unwatched_items",
		"plex_scrape_collector_success", "plex_server_info", "plex_server_plex_pass",
		"plex_sessions", "plex_sessions_active", "plex_sessions_bandwidth_bytes_per_second",
		"plex_transcoder_active_video_sessions", "plex_up",
	}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), names...); err != nil {
		t.Error(err)
	}
	problems, err := testutil.GatherAndLint(reg)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("lint: %s: %s", p.Metric, p.Text)
	}
}

func TestSessionsByUser(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, Config{Sessions: true, SessionsByUser: true})

	expected := `
# HELP plex_sessions Active playback sessions by media type, player state, stream decision and network location.
# TYPE plex_sessions gauge
plex_sessions{decision="direct_play",location="lan",media_type="episode",state="playing",user="alice"} 1
plex_sessions{decision="direct_stream",location="lan",media_type="track",state="playing",user="alice"} 1
plex_sessions{decision="transcode",location="wan",media_type="movie",state="paused",user="bob"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_sessions"); err != nil {
		t.Error(err)
	}
}

func TestServerDown(t *testing.T) {
	srv := fakePlex(t, map[string]int{"/": http.StatusServiceUnavailable})
	reg := newTestCollector(t, srv.URL, allCollectors)

	expected := `
# HELP plex_up Whether the Plex Media Server answered the last scrape (1) or not (0).
# TYPE plex_up gauge
plex_up 0
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_up", "plex_server_info", "plex_scrape_collector_success"); err != nil {
		t.Error(err)
	}
}

func TestWrongToken(t *testing.T) {
	srv := fakePlex(t, nil)
	client, err := plex.NewClient(srv.URL, "wrong", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := prometheus.NewRegistry()
	reg.MustRegister(New(client, allCollectors, nil))

	if err := testutil.GatherAndCompare(reg, strings.NewReader("# HELP plex_up Whether the Plex Media Server answered the last scrape (1) or not (0).\n# TYPE plex_up gauge\nplex_up 0\n"), "plex_up"); err != nil {
		t.Error(err)
	}
}

// A failing optional endpoint marks only its own collector as failed.
func TestCollectorFailureIsIsolated(t *testing.T) {
	srv := fakePlex(t, map[string]int{"/statistics/resources": http.StatusUnauthorized})
	reg := newTestCollector(t, srv.URL, allCollectors)

	expected := `
# HELP plex_scrape_collector_success Whether a collector succeeded on the last scrape.
# TYPE plex_scrape_collector_success gauge
plex_scrape_collector_success{collector="activities"} 1
plex_scrape_collector_success{collector="library"} 1
plex_scrape_collector_success{collector="resources"} 0
plex_scrape_collector_success{collector="sessions"} 1
# HELP plex_up Whether the Plex Media Server answered the last scrape (1) or not (0).
# TYPE plex_up gauge
plex_up 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected),
		"plex_scrape_collector_success", "plex_up", "plex_host_cpu_utilization_ratio"); err != nil {
		t.Error(err)
	}
}

// A failed item count drops the whole library collector rather than reporting partial totals.
func TestLibraryPartialFailure(t *testing.T) {
	srv := fakePlex(t, map[string]int{"/library/sections/2/all": http.StatusInternalServerError})
	reg := newTestCollector(t, srv.URL, Config{Library: true})

	n, err := testutil.GatherAndCount(reg, "plex_library_items")
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("got %d plex_library_items series, want 0", n)
	}
}

func TestStreamDecision(t *testing.T) {
	cases := []struct {
		name string
		ts   *plex.TranscodeSession
		want string
	}{
		{"no transcode session", nil, "direct_play"},
		{"video copy", &plex.TranscodeSession{VideoDecision: "copy", AudioDecision: "copy"}, "direct_stream"},
		{"video transcode", &plex.TranscodeSession{VideoDecision: "transcode", AudioDecision: "copy"}, "transcode"},
		{"audio transcode", &plex.TranscodeSession{VideoDecision: "copy", AudioDecision: "transcode"}, "transcode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := streamDecision(plex.Session{TranscodeSession: tc.ts}); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLibraryCollectionsCanBeDisabled(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, Config{Library: true})
	n, err := testutil.GatherAndCount(reg, "plex_library_collection_items")
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("got %d collection series with collections off, want 0", n)
	}
}

// A scrape bounded by WithTimeout gives up on a slow Plex in time and
// reports plex_up 0, instead of running into the scraper's own timeout.
func TestWithTimeout(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); slow.Close() })

	_, c := newTestCollectorWith(t, slow.URL, Config{Timeout: 10 * time.Second})
	reg := prometheus.NewRegistry()
	reg.MustRegister(c.WithTimeout(100 * time.Millisecond))

	start := time.Now()
	expected := `
# HELP plex_up Whether the Plex Media Server answered the last scrape (1) or not (0).
# TYPE plex_up gauge
plex_up 0
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_up"); err != nil {
		t.Error(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("scrape took %s, want about 100ms", took)
	}
}

func TestWithTimeoutNeverExtendsConfig(t *testing.T) {
	_, c := newTestCollectorWith(t, "http://127.0.0.1:1", Config{Timeout: time.Second})
	for _, d := range []time.Duration{0, -time.Second, time.Hour} {
		if got := c.WithTimeout(d).(boundedCollector).timeout; got != time.Second {
			t.Errorf("WithTimeout(%s): timeout %s, want the configured 1s", d, got)
		}
	}
	if got := c.WithTimeout(300 * time.Millisecond).(boundedCollector).timeout; got != 300*time.Millisecond {
		t.Errorf("WithTimeout(300ms): timeout %s", got)
	}
}
