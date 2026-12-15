package plex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Plex's JSON API is not consistent about scalar types: the same field can be
// a number on one server version and a quoted string on another. The types
// below accept both forms so a server upgrade does not break decoding.

// Int is an integer that may be encoded as a JSON number or string.
type Int int64

// UnmarshalJSON implements json.Unmarshaler.
func (i *Int) UnmarshalJSON(b []byte) error {
	s, ok, err := scalarString(b)
	if err != nil || !ok {
		return err
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		*i = Int(n)
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("plex: cannot decode %q as integer", s)
	}
	*i = Int(f)
	return nil
}

// Float is a floating point number that may be encoded as a JSON number or string.
type Float float64

// UnmarshalJSON implements json.Unmarshaler.
func (f *Float) UnmarshalJSON(b []byte) error {
	s, ok, err := scalarString(b)
	if err != nil || !ok {
		return err
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("plex: cannot decode %q as float", s)
	}
	*f = Float(v)
	return nil
}

// Bool is a boolean that may be encoded as true/false, 1/0, or a string of either.
type Bool bool

// UnmarshalJSON implements json.Unmarshaler.
func (v *Bool) UnmarshalJSON(b []byte) error {
	s, ok, err := scalarString(b)
	if err != nil || !ok {
		return err
	}
	switch strings.ToLower(s) {
	case "1", "true":
		*v = true
	case "0", "false":
		*v = false
	default:
		return fmt.Errorf("plex: cannot decode %q as bool", s)
	}
	return nil
}

// scalarString returns the raw text of a JSON scalar with any quotes removed.
// ok is false for null and empty strings, which leave the target at its zero value.
func scalarString(b []byte) (s string, ok bool, err error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return "", false, nil
	}
	if b[0] == '"' {
		if err := json.Unmarshal(b, &s); err != nil {
			return "", false, err
		}
		s = strings.TrimSpace(s)
		return s, s != "", nil
	}
	return string(b), true, nil
}

// envelope is the top-level wrapper of every Plex JSON response.
type envelope[T any] struct {
	MediaContainer T `json:"MediaContainer"`
}

// ServerInfo is the server description returned by GET /.
type ServerInfo struct {
	FriendlyName                  string `json:"friendlyName"`
	MachineIdentifier             string `json:"machineIdentifier"`
	Version                       string `json:"version"`
	Platform                      string `json:"platform"`
	PlatformVersion               string `json:"platformVersion"`
	MyPlexSubscription            Bool   `json:"myPlexSubscription"`
	TranscoderActiveVideoSessions Int    `json:"transcoderActiveVideoSessions"`
}

// LibrarySection is one library returned by GET /library/sections.
type LibrarySection struct {
	Key        string `json:"key"`
	Title      string `json:"title"`
	Type       string `json:"type"`
	Refreshing Bool   `json:"refreshing"`
	ScannedAt  Int    `json:"scannedAt"`
	UpdatedAt  Int    `json:"updatedAt"`
}

// Session is one active playback returned by GET /status/sessions.
type Session struct {
	SessionKey          string            `json:"sessionKey"`
	RatingKey           string            `json:"ratingKey"`
	Type                string            `json:"type"`
	Title               string            `json:"title"`
	GrandparentTitle    string            `json:"grandparentTitle"` // show or artist
	ParentIndex         Int               `json:"parentIndex"`      // season number
	Index               Int               `json:"index"`            // episode number
	LibrarySectionID    string            `json:"librarySectionID"`
	LibrarySectionTitle string            `json:"librarySectionTitle"`
	Duration            Int               `json:"duration"`   // milliseconds
	ViewOffset          Int               `json:"viewOffset"` // milliseconds played so far
	User                SessionUser       `json:"User"`
	Player              SessionPlayer     `json:"Player"`
	Session             SessionDetail     `json:"Session"`
	Media               []Media           `json:"Media"`
	TranscodeSession    *TranscodeSession `json:"TranscodeSession"`
}

// Key identifies a session for as long as it lasts.
func (s Session) Key() string {
	if s.Session.ID != "" {
		return s.Session.ID
	}
	return s.SessionKey
}

// SessionUser identifies who is watching.
type SessionUser struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SessionPlayer describes the client device.
type SessionPlayer struct {
	Title    string `json:"title"` // device name, e.g. "Living Room TV"
	State    string `json:"state"` // "playing", "paused" or "buffering"
	Product  string `json:"product"`
	Platform string `json:"platform"`
	Local    Bool   `json:"local"`
}

// SessionDetail carries network details of a session.
type SessionDetail struct {
	ID        string `json:"id"`
	Bandwidth Int    `json:"bandwidth"` // kilobits per second
	Location  string `json:"location"`  // "lan" or "wan"
}

// TranscodeSession is present when the server is transcoding or remuxing a stream.
// Decisions are "transcode", "copy" (remux), "burn" (subtitles only) or empty.
type TranscodeSession struct {
	VideoDecision       string `json:"videoDecision"`
	AudioDecision       string `json:"audioDecision"`
	SubtitleDecision    string `json:"subtitleDecision"`
	SourceVideoCodec    string `json:"sourceVideoCodec"`
	VideoCodec          string `json:"videoCodec"` // target codec
	SourceAudioCodec    string `json:"sourceAudioCodec"`
	AudioCodec          string `json:"audioCodec"`
	TranscodeHwDecoding string `json:"transcodeHwDecoding"` // hardware decoder in use, e.g. "vaapi"; empty for software
	TranscodeHwEncoding string `json:"transcodeHwEncoding"` // hardware encoder in use; empty for software
	Speed               Float  `json:"speed"`               // transcode speed as a multiple of real time
	Throttled           Bool   `json:"throttled"`
}

// ResourceStats is one sample from GET /statistics/resources.
// Utilization values are percentages (0-100).
type ResourceStats struct {
	At                       Int   `json:"at"`
	Timespan                 Int   `json:"timespan"`
	HostCPUUtilization       Float `json:"hostCpuUtilization"`
	ProcessCPUUtilization    Float `json:"processCpuUtilization"`
	HostMemoryUtilization    Float `json:"hostMemoryUtilization"`
	ProcessMemoryUtilization Float `json:"processMemoryUtilization"`
}

// Activity is one background task returned by GET /activities.
type Activity struct {
	UUID     string `json:"uuid"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	Progress Int    `json:"progress"`
}

// Collection is one collection in a library, from GET /library/sections/{key}/collections.
type Collection struct {
	RatingKey  string `json:"ratingKey"`
	Title      string `json:"title"`
	Subtype    string `json:"subtype"`
	ChildCount Int    `json:"childCount"`
}

// Tag is one value of a filterable tag (such as a genre) in a library.
type Tag struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

// Item is one entry from a library listing. Listings carry only part of an
// item's metadata: in particular, tag lists such as genres may be truncated,
// so count tags with LibraryTags and LibraryItemCount instead.
type Item struct {
	RatingKey     string  `json:"ratingKey"`
	Type          string  `json:"type"`
	Title         string  `json:"title"`
	Year          Int     `json:"year"`
	Studio        string  `json:"studio"`
	ContentRating string  `json:"contentRating"`
	Duration      Int     `json:"duration"` // milliseconds
	AddedAt       Int     `json:"addedAt"`
	Media         []Media `json:"Media"`
}

// Media is one version of an item (an item can have several, e.g. 4K and 1080p).
type Media struct {
	VideoResolution string `json:"videoResolution"` // e.g. "4k", "1080", "720", "sd"
	VideoCodec      string `json:"videoCodec"`
	Bitrate         Int    `json:"bitrate"`  // kilobits per second
	Duration        Int    `json:"duration"` // milliseconds
	Part            []Part `json:"Part"`
}

// Part is one file of a media version.
type Part struct {
	Size Int `json:"size"` // bytes
}

// BandwidthSample is one entry from GET /statistics/bandwidth: the bytes one
// device sent or received during the sample's timespan, ending at At.
type BandwidthSample struct {
	AccountID Int  `json:"accountID"`
	DeviceID  Int  `json:"deviceID"`
	At        Int  `json:"at"`
	Lan       Bool `json:"lan"`
	Bytes     Int  `json:"bytes"`
}

// UpdateStatus is the server's view of available updates, from GET /updater/status.
type UpdateStatus struct {
	CheckedAt Int             `json:"checkedAt"`
	Releases  []UpdateRelease `json:"Release"`
}

// UpdateRelease is one Plex Media Server release offered as an update.
type UpdateRelease struct {
	Version string `json:"version"`
	State   string `json:"state"`
}

// HistoryEntry is one play from the server's watch history.
type HistoryEntry struct {
	RatingKey        string `json:"ratingKey"`
	ViewedAt         Int    `json:"viewedAt"`
	AccountID        Int    `json:"accountID"`
	LibrarySectionID string `json:"librarySectionID"`
}
