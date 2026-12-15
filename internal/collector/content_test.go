package collector

import (
	"context"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

var contentConfig = Config{Content: true, ContentTopStudios: 1}

func TestContentScan(t *testing.T) {
	srv := fakePlex(t, nil)
	reg, c := newTestCollectorWith(t, srv.URL, contentConfig)
	if err := c.content.refresh(context.Background()); err != nil {
		t.Fatal(err)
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
