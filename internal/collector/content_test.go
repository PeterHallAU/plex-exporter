package collector

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

var contentConfig = Config{Content: true, ContentTopStudios: 1, ContentWatchHistory: true}

// testNow is the clock for content scans in tests; fixture timestamps are relative to it.
var testNow = time.Unix(1734400000, 0)

func TestContentScan(t *testing.T) {
	srv := fakePlex(t, nil)
	reg, c := newTestCollectorWith(t, srv.URL, contentConfig)
	c.content.now = func() time.Time { return testNow }
	if err := c.content.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	lib := func(section, library, libType, itemType string) []string {
		return []string{"item_type", itemType, "library", library, "library_type", libType, "section_id", section}
	}
	movies, episodes, tracks := lib("1", "Movies", "movie", "movie"), lib("2", "TV Shows", "show", "episode"), lib("3", "Music", "artist", "track")
	extras := `
# HELP plex_content_added_items Items added to a library within the last 24h, 7d or 30d, as of the last content scan.
# TYPE plex_content_added_items gauge
plex_content_added_items{` + with(movies, "window", "24h") + `} 1
plex_content_added_items{` + with(movies, "window", "7d") + `} 2
plex_content_added_items{` + with(movies, "window", "30d") + `} 2
plex_content_added_items{` + with(episodes, "window", "24h") + `} 0
plex_content_added_items{` + with(episodes, "window", "7d") + `} 0
plex_content_added_items{` + with(episodes, "window", "30d") + `} 1
plex_content_added_items{` + with(tracks, "window", "24h") + `} 0
plex_content_added_items{` + with(tracks, "window", "7d") + `} 0
plex_content_added_items{` + with(tracks, "window", "30d") + `} 0
# HELP plex_content_extra_version_bytes Bytes used by every version of an item except its largest: what removing duplicates would free, from the last content scan.
# TYPE plex_content_extra_version_bytes gauge
plex_content_extra_version_bytes{` + with(movies) + `} 3e+09
plex_content_extra_version_bytes{` + with(episodes) + `} 0
plex_content_extra_version_bytes{` + with(tracks) + `} 0
# HELP plex_content_last_played_bytes Bytes of items by when any user last played them, from the server's watch history at the last content scan.
# TYPE plex_content_last_played_bytes gauge
plex_content_last_played_bytes{` + with(movies, "last_played", "under_30d") + `} 2e+09
plex_content_last_played_bytes{` + with(movies, "last_played", "30d_to_90d") + `} 0
plex_content_last_played_bytes{` + with(movies, "last_played", "90d_to_1y") + `} 1e+09
plex_content_last_played_bytes{` + with(movies, "last_played", "over_1y_or_never") + `} 1.1e+10
plex_content_last_played_bytes{` + with(episodes, "last_played", "under_30d") + `} 0
plex_content_last_played_bytes{` + with(episodes, "last_played", "30d_to_90d") + `} 5e+08
plex_content_last_played_bytes{` + with(episodes, "last_played", "90d_to_1y") + `} 0
plex_content_last_played_bytes{` + with(episodes, "last_played", "over_1y_or_never") + `} 1.2e+09
plex_content_last_played_bytes{` + with(tracks, "last_played", "under_30d") + `} 0
plex_content_last_played_bytes{` + with(tracks, "last_played", "30d_to_90d") + `} 0
plex_content_last_played_bytes{` + with(tracks, "last_played", "90d_to_1y") + `} 0
plex_content_last_played_bytes{` + with(tracks, "last_played", "over_1y_or_never") + `} 2e+07
# HELP plex_content_last_played_items Items by when any user last played them, from the server's watch history at the last content scan.
# TYPE plex_content_last_played_items gauge
plex_content_last_played_items{` + with(movies, "last_played", "under_30d") + `} 1
plex_content_last_played_items{` + with(movies, "last_played", "30d_to_90d") + `} 0
plex_content_last_played_items{` + with(movies, "last_played", "90d_to_1y") + `} 1
plex_content_last_played_items{` + with(movies, "last_played", "over_1y_or_never") + `} 1
plex_content_last_played_items{` + with(episodes, "last_played", "under_30d") + `} 0
plex_content_last_played_items{` + with(episodes, "last_played", "30d_to_90d") + `} 1
plex_content_last_played_items{` + with(episodes, "last_played", "90d_to_1y") + `} 0
plex_content_last_played_items{` + with(episodes, "last_played", "over_1y_or_never") + `} 2
plex_content_last_played_items{` + with(tracks, "last_played", "under_30d") + `} 0
plex_content_last_played_items{` + with(tracks, "last_played", "30d_to_90d") + `} 0
plex_content_last_played_items{` + with(tracks, "last_played", "90d_to_1y") + `} 0
plex_content_last_played_items{` + with(tracks, "last_played", "over_1y_or_never") + `} 2
# HELP plex_content_multi_version_items Items with more than one version (for example 4K and 1080p copies), from the last content scan.
# TYPE plex_content_multi_version_items gauge
plex_content_multi_version_items{` + with(movies) + `} 1
plex_content_multi_version_items{` + with(episodes) + `} 0
plex_content_multi_version_items{` + with(tracks) + `} 0
`
	extraNames := []string{
		"plex_content_added_items", "plex_content_extra_version_bytes", "plex_content_last_played_bytes",
		"plex_content_last_played_items", "plex_content_multi_version_items",
	}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(extras), extraNames...); err != nil {
		t.Error(err)
	}

	expected := `
# HELP plex_content_decade_items Items in a movie or TV library by decade of release, from the last content scan.
# TYPE plex_content_decade_items gauge
plex_content_decade_items{decade="1990s",item_type="movie",library="Movies",library_type="movie",section_id="1"} 1
plex_content_decade_items{decade="2000s",item_type="movie",library="Movies",library_type="movie",section_id="1"} 2
plex_content_decade_items{decade="2010s",item_type="show",library="TV Shows",library_type="show",section_id="2"} 1
plex_content_decade_items{decade="unknown",item_type="show",library="TV Shows",library_type="show",section_id="2"} 1
# HELP plex_content_duration_seconds Total running time of a library's items, from the last content scan.
# TYPE plex_content_duration_seconds gauge
plex_content_duration_seconds{item_type="episode",library="TV Shows",library_type="show",section_id="2"} 6000
plex_content_duration_seconds{item_type="movie",library="Movies",library_type="movie",section_id="1"} 18120
plex_content_duration_seconds{item_type="track",library="Music",library_type="artist",section_id="3"} 500
# HELP plex_content_genre_items Items in a movie or TV library by genre, from the last content scan. An item with several genres is counted in each.
# TYPE plex_content_genre_items gauge
plex_content_genre_items{genre="Animation",item_type="movie",library="Movies",library_type="movie",section_id="1"} 2
plex_content_genre_items{genre="Comedy",item_type="movie",library="Movies",library_type="movie",section_id="1"} 2
plex_content_genre_items{genre="Drama",item_type="show",library="TV Shows",library_type="show",section_id="2"} 2
# HELP plex_content_rating_items Items in a movie or TV library by content rating, from the last content scan.
# TYPE plex_content_rating_items gauge
plex_content_rating_items{content_rating="G",item_type="movie",library="Movies",library_type="movie",section_id="1"} 1
plex_content_rating_items{content_rating="PG",item_type="movie",library="Movies",library_type="movie",section_id="1"} 2
plex_content_rating_items{content_rating="TV-MA",item_type="show",library="TV Shows",library_type="show",section_id="2"} 1
plex_content_rating_items{content_rating="unknown",item_type="show",library="TV Shows",library_type="show",section_id="2"} 1
# HELP plex_content_refresh_success Whether the most recent content scan succeeded.
# TYPE plex_content_refresh_success gauge
plex_content_refresh_success 1
# HELP plex_content_resolution_items Items in a movie or TV library by the video resolution of their first version, from the last content scan.
# TYPE plex_content_resolution_items gauge
plex_content_resolution_items{item_type="episode",library="TV Shows",library_type="show",resolution="1080",section_id="2"} 1
plex_content_resolution_items{item_type="episode",library="TV Shows",library_type="show",resolution="720",section_id="2"} 2
plex_content_resolution_items{item_type="movie",library="Movies",library_type="movie",resolution="1080",section_id="1"} 1
plex_content_resolution_items{item_type="movie",library="Movies",library_type="movie",resolution="4k",section_id="1"} 1
plex_content_resolution_items{item_type="movie",library="Movies",library_type="movie",resolution="sd",section_id="1"} 1
# HELP plex_content_size_bytes Total size of a library's media files, from the last content scan.
# TYPE plex_content_size_bytes gauge
plex_content_size_bytes{item_type="episode",library="TV Shows",library_type="show",section_id="2"} 1.7e+09
plex_content_size_bytes{item_type="movie",library="Movies",library_type="movie",section_id="1"} 1.4e+10
plex_content_size_bytes{item_type="track",library="Music",library_type="artist",section_id="3"} 2e+07
# HELP plex_content_studio_items Items in a movie or TV library from the studios with the most items, with the rest under "other", from the last content scan.
# TYPE plex_content_studio_items gauge
plex_content_studio_items{item_type="movie",library="Movies",library_type="movie",section_id="1",studio="Pixar"} 2
plex_content_studio_items{item_type="movie",library="Movies",library_type="movie",section_id="1",studio="other"} 1
plex_content_studio_items{item_type="show",library="TV Shows",library_type="show",section_id="2",studio="HBO"} 1
plex_content_studio_items{item_type="show",library="TV Shows",library_type="show",section_id="2",studio="other"} 1
# HELP plex_content_video_codec_items Items in a movie or TV library by the video codec of their first version, from the last content scan.
# TYPE plex_content_video_codec_items gauge
plex_content_video_codec_items{codec="h264",item_type="episode",library="TV Shows",library_type="show",section_id="2"} 2
plex_content_video_codec_items{codec="h264",item_type="movie",library="Movies",library_type="movie",section_id="1"} 1
plex_content_video_codec_items{codec="hevc",item_type="episode",library="TV Shows",library_type="show",section_id="2"} 1
plex_content_video_codec_items{codec="hevc",item_type="movie",library="Movies",library_type="movie",section_id="1"} 1
plex_content_video_codec_items{codec="mpeg4",item_type="movie",library="Movies",library_type="movie",section_id="1"} 1
# HELP plex_scrape_collector_success Whether a collector succeeded on the last scrape.
# TYPE plex_scrape_collector_success gauge
plex_scrape_collector_success{collector="content"} 1
`
	names := []string{
		"plex_content_decade_items", "plex_content_duration_seconds", "plex_content_genre_items",
		"plex_content_rating_items", "plex_content_refresh_success", "plex_content_resolution_items",
		"plex_content_size_bytes", "plex_content_studio_items", "plex_content_video_codec_items",
		"plex_scrape_collector_success",
	}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), names...); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"plex_content_last_success_timestamp_seconds", "plex_content_refresh_duration_seconds"} {
		if n, err := testutil.GatherAndCount(reg, name); err != nil || n != 1 {
			t.Errorf("%s: got %d series (err %v), want 1", name, n, err)
		}
	}
	problems, err := testutil.GatherAndLint(reg)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("lint: %s: %s", p.Metric, p.Text)
	}
}

func TestContentWithoutWatchHistory(t *testing.T) {
	srv := fakePlex(t, map[string]int{"/status/sessions/history/all": 500}) // must not be asked
	reg, c := newTestCollectorWith(t, srv.URL, Config{Content: true})
	if err := c.content.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n, _ := testutil.GatherAndCount(reg, "plex_content_last_played_items"); n != 0 {
		t.Errorf("got %d last-played series with watch history off, want 0", n)
	}
}

func TestContentFailsWithoutHistoryAccess(t *testing.T) {
	srv := fakePlex(t, map[string]int{"/status/sessions/history/all": 401})
	_, c := newTestCollectorWith(t, srv.URL, contentConfig)
	err := c.content.refresh(context.Background())
	if err == nil || !strings.Contains(err.Error(), "watch history") {
		t.Errorf("err = %v, want a watch history error", err)
	}
}

func TestLastPlayedBucket(t *testing.T) {
	day := int64(24 * 3600)
	now := testNow.Unix()
	for at, want := range map[int64]string{
		0: "over_1y_or_never", now - day: "under_30d", now - 45*day: "30d_to_90d",
		now - 200*day: "90d_to_1y", now - 400*day: "over_1y_or_never",
	} {
		if got := lastPlayedBucket(at, testNow); got != want {
			t.Errorf("lastPlayedBucket(now-%dd) = %q, want %q", (now-at)/day, got, want)
		}
	}
}

func TestContentStudiosOffByDefault(t *testing.T) {
	srv := fakePlex(t, nil)
	reg, c := newTestCollectorWith(t, srv.URL, Config{Content: true})
	if err := c.content.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n, _ := testutil.GatherAndCount(reg, "plex_content_studio_items"); n != 0 {
		t.Errorf("got %d studio series with top-studios 0, want 0", n)
	}
}

func TestContentBeforeFirstScan(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, contentConfig)
	expected := `
# HELP plex_scrape_collector_success Whether a collector succeeded on the last scrape.
# TYPE plex_scrape_collector_success gauge
plex_scrape_collector_success{collector="content"} 0
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_scrape_collector_success", "plex_content_size_bytes"); err != nil {
		t.Error(err)
	}
}

// A failed scan keeps serving the previous result and reports the failure.
func TestContentKeepsLastResultOnFailure(t *testing.T) {
	fail := map[string]int{}
	srv := fakePlex(t, fail)
	reg, c := newTestCollectorWith(t, srv.URL, contentConfig)
	if err := c.content.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	before, err := testutil.GatherAndCount(reg, "plex_content_size_bytes")
	if err != nil || before == 0 {
		t.Fatalf("no content metrics after first scan (err %v)", err)
	}

	maps.Copy(fail, map[string]int{"/library/sections/2/all": http.StatusInternalServerError})
	if err := c.content.refresh(context.Background()); err == nil {
		t.Fatal("expected second scan to fail")
	}
	after, _ := testutil.GatherAndCount(reg, "plex_content_size_bytes")
	if after != before {
		t.Errorf("got %d size series after a failed scan, want the previous %d", after, before)
	}
	expected := `
# HELP plex_content_refresh_success Whether the most recent content scan succeeded.
# TYPE plex_content_refresh_success gauge
plex_content_refresh_success 0
# HELP plex_scrape_collector_success Whether a collector succeeded on the last scrape.
# TYPE plex_scrape_collector_success gauge
plex_scrape_collector_success{collector="content"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_content_refresh_success", "plex_scrape_collector_success"); err != nil {
		t.Error(err)
	}
}

func TestContentRunScansUntilCancelled(t *testing.T) {
	srv := fakePlex(t, nil)
	_, c := newTestCollectorWith(t, srv.URL, contentConfig)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		c.content.mu.Lock()
		ok := !c.content.lastOK.IsZero()
		c.content.mu.Unlock()
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Run did not complete a scan")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestTopN(t *testing.T) {
	got := topN(map[string]int{"a": 5, "b": 3, "c": 3, "d": 1, "other": 2}, 2)
	want := map[string]int{"a": 5, "b": 3, "other": 6}
	if !maps.Equal(got, want) {
		t.Errorf("topN = %v, want %v", got, want)
	}
	small := map[string]int{"a": 1}
	if got := topN(small, 3); !maps.Equal(got, small) {
		t.Errorf("topN with fewer entries than n = %v", got)
	}
}

func TestDecadeOf(t *testing.T) {
	for year, want := range map[int]string{1995: "1990s", 2000: "2000s", 2009: "2000s", 0: "unknown", -1: "unknown"} {
		if got := decadeOf(year); got != want {
			t.Errorf("decadeOf(%d) = %q, want %q", year, got, want)
		}
	}
}

// with renders base plus extra label pairs (name, value, name, value, ...) in
// the sorted order Prometheus uses, for use in expected metric text.
func with(base []string, extra ...string) string {
	pairs := append(slices.Clone(base), extra...)
	labels := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		labels[pairs[i]] = pairs[i+1]
	}
	parts := make([]string, 0, len(labels))
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		parts = append(parts, k+`="`+labels[k]+`"`)
	}
	return strings.Join(parts, ",")
}
