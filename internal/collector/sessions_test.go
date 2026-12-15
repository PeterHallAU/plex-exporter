package collector

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestTranscodeDetail(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, Config{Sessions: true})

	expected := `
# HELP plex_transcode_sessions Sessions being transcoded, by what is transcoded, whether video is decoded and encoded in hardware or software, and what happens to subtitles.
# TYPE plex_transcode_sessions gauge
plex_transcode_sessions{media_type="movie",subtitles="burn",transcode="video",video_decoder="hardware",video_encoder="software"} 1
# HELP plex_transcode_video_codecs Video transcodes by source and target codec.
# TYPE plex_transcode_video_codecs gauge
plex_transcode_video_codecs{source_codec="hevc",target_codec="h264"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_transcode_sessions", "plex_transcode_video_codecs"); err != nil {
		t.Error(err)
	}
}

func TestTranscodeKindAndCoder(t *testing.T) {
	cases := []struct {
		ts                    plex.TranscodeSession
		kind, decoder, encode string
	}{
		{plex.TranscodeSession{VideoDecision: "transcode", AudioDecision: "transcode", TranscodeHwDecoding: "nvdec", TranscodeHwEncoding: "nvenc"}, "both", "hardware", "hardware"},
		{plex.TranscodeSession{VideoDecision: "transcode", AudioDecision: "copy"}, "video", "software", "software"},
		{plex.TranscodeSession{VideoDecision: "copy", AudioDecision: "transcode", TranscodeHwDecoding: "vaapi"}, "audio", "none", "none"},
	}
	for _, tc := range cases {
		if got := transcodeKind(&tc.ts); got != tc.kind {
			t.Errorf("%+v: kind %q, want %q", tc.ts, got, tc.kind)
		}
		if got := coder(&tc.ts, tc.ts.TranscodeHwDecoding); got != tc.decoder {
			t.Errorf("%+v: decoder %q, want %q", tc.ts, got, tc.decoder)
		}
		if got := coder(&tc.ts, tc.ts.TranscodeHwEncoding); got != tc.encode {
			t.Errorf("%+v: encoder %q, want %q", tc.ts, got, tc.encode)
		}
	}
}

func TestStreams(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, Config{Sessions: true, Streams: true})

	expected := `
# HELP plex_stream_bandwidth_bytes_per_second Bandwidth reserved for a stream.
# TYPE plex_stream_bandwidth_bytes_per_second gauge
plex_stream_bandwidth_bytes_per_second{session="s1"} 1.25e+06
plex_stream_bandwidth_bytes_per_second{session="s2"} 500000
# HELP plex_stream_info One series per active stream, describing it. Always 1. Only with --collector.sessions.streams.
# TYPE plex_stream_info gauge
plex_stream_info{decision="direct_stream",device="Kitchen Speaker",episode="",library="Music",location="lan",media_type="track",platform="unknown",product="unknown",resolution="unknown",session="13",show="",title="Song",user="alice"} 1
plex_stream_info{decision="direct_play",device="Living Room TV",episode="S01E02",library="TV Shows",location="lan",media_type="episode",platform="webOS",product="Plex for LG",resolution="1080",session="s1",show="Some Show",title="Pilot",user="alice"} 1
plex_stream_info{decision="transcode",device="Bob's iPhone",episode="",library="Movies",location="wan",media_type="movie",platform="iOS",product="Plex for iOS",resolution="4k",session="s2",show="",title="A Movie",user="bob"} 1
# HELP plex_stream_media_bitrate_bytes_per_second Bitrate of the media a stream is playing. For a transcode, the transcoded output.
# TYPE plex_stream_media_bitrate_bytes_per_second gauge
plex_stream_media_bitrate_bytes_per_second{session="s1"} 1e+06
plex_stream_media_bitrate_bytes_per_second{session="s2"} 5e+06
# HELP plex_stream_progress_ratio How far through its item a stream is (0-1).
# TYPE plex_stream_progress_ratio gauge
plex_stream_progress_ratio{session="13"} 0.1
plex_stream_progress_ratio{session="s1"} 0.25
plex_stream_progress_ratio{session="s2"} 0.25
# HELP plex_stream_transcode_speed_ratio Transcode speed as a multiple of real time. Below 1 the client will buffer.
# TYPE plex_stream_transcode_speed_ratio gauge
plex_stream_transcode_speed_ratio{session="s2"} 1.4
# HELP plex_streams_omitted Active streams left out of the per-stream series because of --collector.sessions.max-streams.
# TYPE plex_streams_omitted gauge
plex_streams_omitted 0
`
	names := []string{
		"plex_stream_bandwidth_bytes_per_second", "plex_stream_info", "plex_stream_media_bitrate_bytes_per_second",
		"plex_stream_progress_ratio", "plex_stream_transcode_speed_ratio", "plex_streams_omitted",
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

// The music session has no session ID, bandwidth or bitrate, as on a real
// server; TestStreams checks those series are left out, not reported as 0.

func TestStreamsCapped(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, Config{Sessions: true, Streams: true, MaxStreams: 2})
	if n, _ := testutil.GatherAndCount(reg, "plex_stream_info"); n != 2 {
		t.Errorf("plex_stream_info: got %d series, want 2", n)
	}
	expected := `
# HELP plex_streams_omitted Active streams left out of the per-stream series because of --collector.sessions.max-streams.
# TYPE plex_streams_omitted gauge
plex_streams_omitted 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_streams_omitted"); err != nil {
		t.Error(err)
	}
}

func TestStreamsOffByDefault(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, Config{Sessions: true})
	for _, name := range []string{"plex_stream_info", "plex_streams_omitted"} {
		if n, _ := testutil.GatherAndCount(reg, name); n != 0 {
			t.Errorf("%s: got %d series without --collector.sessions.streams, want 0", name, n)
		}
	}
}

func TestUpdateAvailable(t *testing.T) {
	srv := fakePlex(t, nil)
	reg := newTestCollector(t, srv.URL, Config{Updates: true})
	expected := `
# HELP plex_server_update_available Whether Plex has found a newer Plex Media Server release.
# TYPE plex_server_update_available gauge
plex_server_update_available 1
# HELP plex_server_update_info The newer release Plex has found. Always 1; present only when an update is available.
# TYPE plex_server_update_info gauge
plex_server_update_info{version="1.41.4.9463-630c9f557"} 1
# HELP plex_server_update_last_checked_timestamp_seconds Unix time Plex last checked for updates.
# TYPE plex_server_update_last_checked_timestamp_seconds gauge
plex_server_update_last_checked_timestamp_seconds 1.73439e+09
`
	names := []string{"plex_server_update_available", "plex_server_update_info", "plex_server_update_last_checked_timestamp_seconds"}
	if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), names...); err != nil {
		t.Error(err)
	}
}

func TestNoUpdateAvailable(t *testing.T) {
	root := `{"MediaContainer":{"version":"1.41.3.9314-a0bfb8370"}}`
	for name, status := range map[string]string{
		"no release offered":      `{"MediaContainer":{"checkedAt":1734390000}}`,
		"offered release is ours": `{"MediaContainer":{"Release":[{"version":"1.41.3.9314-a0bfb8370","state":"installed"}]}}`,
		"release with no version": `{"MediaContainer":{"Release":[{"state":"notify"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/":
					_, _ = w.Write([]byte(root))
				case "/updater/status":
					_, _ = w.Write([]byte(status))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			reg := newTestCollector(t, srv.URL, Config{Updates: true})
			expected := `
# HELP plex_server_update_available Whether Plex has found a newer Plex Media Server release.
# TYPE plex_server_update_available gauge
plex_server_update_available 0
`
			if err := testutil.GatherAndCompare(reg, strings.NewReader(expected), "plex_server_update_available", "plex_server_update_info"); err != nil {
				t.Error(err)
			}
		})
	}
}
