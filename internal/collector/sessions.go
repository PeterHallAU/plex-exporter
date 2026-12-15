package collector

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
)

// streamDecision classifies how the server is delivering a session.
func streamDecision(s plex.Session) string {
	t := s.TranscodeSession
	if t == nil {
		return "direct_play"
	}
	if t.VideoDecision == "transcode" || t.AudioDecision == "transcode" {
		return "transcode"
	}
	return "direct_stream"
}

// sessionLocation returns "lan" or "wan" for a session.
func sessionLocation(s plex.Session) string {
	switch s.Session.Location {
	case "lan", "wan":
		return s.Session.Location
	}
	if s.Player.Local {
		return "lan"
	}
	return "wan"
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// transcodeKind says what a transcoding session transcodes: "video", "audio" or "both".
func transcodeKind(t *plex.TranscodeSession) string {
	video, audio := t.VideoDecision == "transcode", t.AudioDecision == "transcode"
	switch {
	case video && audio:
		return "both"
	case video:
		return "video"
	default:
		return "audio"
	}
}

// coder says how a transcoding session decodes or encodes video: "hardware",
// "software", or "none" when video is not being transcoded. hw is the name of
// the hardware codec Plex reports, empty when it uses software.
func coder(t *plex.TranscodeSession, hw string) string {
	if t.VideoDecision != "transcode" {
		return "none"
	}
	if hw != "" {
		return "hardware"
	}
	return "software"
}

func lower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (c *Collector) collectSessions(ctx context.Context) ([]prometheus.Metric, error) {
	sessions, err := c.client.Sessions(ctx)
	if err != nil {
		return nil, err
	}

	type key struct{ mediaType, state, decision, location, user string }
	type transcodeKey struct{ mediaType, kind, decoder, encoder, subtitles string }
	type codecKey struct{ source, target string }
	counts := map[key]int{}
	transcodes := map[transcodeKey]int{}
	codecs := map[codecKey]int{}
	bandwidth := map[string]float64{"lan": 0, "wan": 0}

	for _, s := range sessions {
		k := key{
			mediaType: orUnknown(s.Type),
			state:     orUnknown(s.Player.State),
			decision:  streamDecision(s),
			location:  sessionLocation(s),
		}
		if c.cfg.SessionsByUser {
			k.user = orUnknown(s.User.Title)
		}
		counts[k]++
		bandwidth[k.location] += float64(s.Session.Bandwidth) * 125 // Plex reports kbit/s; 1 kbit/s = 125 B/s

		if k.decision == "transcode" {
			t := s.TranscodeSession
			transcodes[transcodeKey{
				mediaType: k.mediaType,
				kind:      transcodeKind(t),
				decoder:   coder(t, t.TranscodeHwDecoding),
				encoder:   coder(t, t.TranscodeHwEncoding),
				subtitles: orNone(lower(t.SubtitleDecision)),
			}]++
			if t.VideoDecision == "transcode" {
				codecs[codecKey{orUnknown(lower(t.SourceVideoCodec)), orUnknown(lower(t.VideoCodec))}]++
			}
		}
	}

	metrics := []prometheus.Metric{gauge(c.sessionsActive, float64(len(sessions)))}
	for k, n := range counts {
		labels := []string{k.mediaType, k.state, k.decision, k.location}
		if c.cfg.SessionsByUser {
			labels = append(labels, k.user)
		}
		metrics = append(metrics, gauge(c.sessions, float64(n), labels...))
	}
	for loc, bps := range bandwidth {
		metrics = append(metrics, gauge(c.sessionsBandwidth, bps, loc))
	}
	for k, n := range transcodes {
		metrics = append(metrics, gauge(c.transcodes, float64(n), k.mediaType, k.kind, k.decoder, k.encoder, k.subtitles))
	}
	for k, n := range codecs {
		metrics = append(metrics, gauge(c.transcodeCodecs, float64(n), k.source, k.target))
	}
	if c.cfg.Streams {
		metrics = append(metrics, c.streamMetrics(sessions)...)
	}
	return metrics, nil
}

// streamMetrics describes individual streams, at most MaxStreams of them.
// Streams are taken in order of session key, so the same ones stay in view
// from one scrape to the next.
func (c *Collector) streamMetrics(sessions []plex.Session) []prometheus.Metric {
	// Keep one session per key: without a unique key the series would collide.
	byKey := map[string]plex.Session{}
	for _, s := range sessions {
		if k := s.Key(); k != "" {
			byKey[k] = s
		}
	}
	keys := slices.Sorted(maps.Keys(byKey))
	shown := keys[:min(len(keys), c.cfg.MaxStreams)]

	metrics := []prometheus.Metric{gauge(c.streamsOmitted, float64(len(keys)-len(shown)))}
	for _, id := range shown {
		s := byKey[id]
		episode := ""
		if s.Type == "episode" && s.ParentIndex > 0 && s.Index > 0 {
			episode = fmt.Sprintf("S%02dE%02d", s.ParentIndex, s.Index)
		}
		resolution := "unknown"
		var bitrate plex.Int
		if len(s.Media) > 0 {
			resolution = orUnknown(lower(s.Media[0].VideoResolution))
			bitrate = s.Media[0].Bitrate
		}
		metrics = append(metrics,
			gauge(c.streamInfo, 1, id, orUnknown(s.User.Title), orUnknown(s.Player.Title), orUnknown(s.Player.Product),
				orUnknown(s.Player.Platform), orUnknown(s.Type), orUnknown(s.LibrarySectionTitle), s.Title,
				s.GrandparentTitle, episode, streamDecision(s), sessionLocation(s), resolution))
		// Plex leaves these out for some sessions (music sends an empty
		// Session object and no Media bitrate). Unknown is not zero, so
		// the series are left out rather than reported as 0.
		if s.Session.Bandwidth > 0 {
			metrics = append(metrics, gauge(c.streamBandwidth, float64(s.Session.Bandwidth)*125, id)) // kbit/s to bytes/s
		}
		if bitrate > 0 {
			metrics = append(metrics, gauge(c.streamBitrate, float64(bitrate)*125, id))
		}
		if s.Duration > 0 {
			metrics = append(metrics, gauge(c.streamProgress, min(float64(s.ViewOffset)/float64(s.Duration), 1), id))
		}
		if t := s.TranscodeSession; t != nil && t.Speed > 0 {
			metrics = append(metrics, gauge(c.streamSpeed, float64(t.Speed), id))
		}
	}
	return metrics
}
