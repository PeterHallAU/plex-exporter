// Package plex is a minimal client for the parts of the Plex Media Server
// HTTP API that the exporter needs.
package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// maxResponseBytes bounds how much of a response body is read.
const maxResponseBytes = 32 << 20

// Plex metadata type numbers, used to filter library listings.
const (
	TypeMovie   = 1
	TypeShow    = 2
	TypeSeason  = 3
	TypeEpisode = 4
	TypeArtist  = 8
	TypeAlbum   = 9
	TypeTrack   = 10
	TypePhoto   = 13
)

// StatusError is returned when Plex answers with a non-2xx status.
type StatusError struct {
	Path       string
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("plex: GET %s: unexpected status %d %s", e.Path, e.StatusCode, http.StatusText(e.StatusCode))
}

// Client talks to a single Plex Media Server.
type Client struct {
	baseURL *url.URL
	token   string
	http    *http.Client
	product string

	// pageSize is how many items LibraryItems requests per page.
	pageSize int
}

// defaultPageSize balances request count against response size when listing items.
const defaultPageSize = 500

// NewClient returns a client for the server at baseURL (for example
// http://localhost:32400). token may be empty if the server allows
// unauthenticated access from the exporter's network.
func NewClient(baseURL, token, userAgent string, httpClient *http.Client) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("plex: invalid server URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("plex: server URL must start with http:// or https://, got %q", baseURL)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("plex: server URL has no host: %q", baseURL)
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	// Work on a copy so the caller's client (possibly http.DefaultClient) is left unchanged.
	hc := *httpClient
	hc.CheckRedirect = sameOriginRedirect
	if userAgent == "" {
		userAgent = "plex-exporter"
	}
	return &Client{baseURL: u, token: token, http: &hc, product: userAgent, pageSize: defaultPageSize}, nil
}

// maxRedirects matches net/http's default redirect limit.
const maxRedirects = 10

// sameOriginRedirect follows a redirect only if it keeps the original scheme
// and host. net/http copies custom headers such as X-Plex-Token onto
// redirected requests, even to other hosts, so following a cross-origin or
// https→http redirect would hand the token to another server or send it in
// cleartext.
func sameOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("plex: stopped after %d redirects", maxRedirects)
	}
	orig := via[0].URL
	if req.URL.Scheme != orig.Scheme || req.URL.Host != orig.Host {
		return errors.New("plex: refusing redirect to a different scheme or host")
	}
	return nil
}

// get fetches path, decodes the JSON body into out and returns the response headers.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) (http.Header, error) {
	u := *c.baseURL
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.product)
	req.Header.Set("X-Plex-Product", c.product)
	req.Header.Set("X-Plex-Client-Identifier", c.product)
	if c.token != "" {
		// Sent as a header rather than a query parameter so it never appears in URLs or logs.
		req.Header.Set("X-Plex-Token", c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// url.Error includes the URL, which is safe because the token is not in it.
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }() // nothing useful to do if closing a read body fails

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, &StatusError{Path: path, StatusCode: resp.StatusCode}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return resp.Header, nil // Plex sometimes answers 200 with an empty body.
		}
		return nil, fmt.Errorf("plex: decoding %s: %w", path, err)
	}
	return resp.Header, nil
}

// ServerInfo returns the server's identity and version.
func (c *Client) ServerInfo(ctx context.Context) (*ServerInfo, error) {
	var env envelope[ServerInfo]
	if _, err := c.get(ctx, "/", nil, &env); err != nil {
		return nil, err
	}
	return &env.MediaContainer, nil
}

// LibrarySections lists the server's libraries.
func (c *Client) LibrarySections(ctx context.Context) ([]LibrarySection, error) {
	var env envelope[struct {
		Directory []LibrarySection `json:"Directory"`
	}]
	if _, err := c.get(ctx, "/library/sections", nil, &env); err != nil {
		return nil, err
	}
	return env.MediaContainer.Directory, nil
}

// sectionPath returns the API path of a library section, plus an optional sub-path.
func sectionPath(sectionKey, sub string) string {
	return "/library/sections/" + url.PathEscape(sectionKey) + sub
}

// LibraryItemCount returns how many items of plexType a library holds,
// optionally narrowed by Plex filters such as unwatched=1 or genre=<id>.
// A plexType of 0 counts the library's top-level items. No item metadata is
// transferred: the request asks for a page of size zero and reads the total.
func (c *Client) LibraryItemCount(ctx context.Context, sectionKey string, plexType int, filter url.Values) (int64, error) {
	q := url.Values{}
	for k, v := range filter {
		q[k] = v
	}
	q.Set("X-Plex-Container-Start", "0")
	q.Set("X-Plex-Container-Size", "0")
	if plexType > 0 {
		q.Set("type", strconv.Itoa(plexType))
	}
	var env envelope[struct {
		Size      *Int `json:"size"`
		TotalSize *Int `json:"totalSize"`
	}]
	path := sectionPath(sectionKey, "/all")
	hdr, err := c.get(ctx, path, q, &env)
	if err != nil {
		return 0, err
	}
	if n, ok := totalSize(env.MediaContainer.TotalSize, hdr); ok {
		return n, nil
	}
	if s := env.MediaContainer.Size; s != nil {
		return int64(*s), nil
	}
	return 0, fmt.Errorf("plex: %s returned no item count", path)
}

// totalSize reads a container's total item count from the body, falling back
// to the X-Plex-Container-Total-Size header.
func totalSize(body *Int, hdr http.Header) (int64, bool) {
	if body != nil {
		return int64(*body), true
	}
	if h := hdr.Get("X-Plex-Container-Total-Size"); h != "" {
		if n, err := strconv.ParseInt(h, 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

// LatestAddedAt returns the Unix time the newest item of plexType was added to
// a library, or 0 if the library has none.
func (c *Client) LatestAddedAt(ctx context.Context, sectionKey string, plexType int) (int64, error) {
	q := url.Values{}
	q.Set("sort", "addedAt:desc")
	q.Set("X-Plex-Container-Start", "0")
	q.Set("X-Plex-Container-Size", "1")
	if plexType > 0 {
		q.Set("type", strconv.Itoa(plexType))
	}
	var env envelope[struct {
		Metadata []struct {
			AddedAt Int `json:"addedAt"`
		} `json:"Metadata"`
	}]
	if _, err := c.get(ctx, sectionPath(sectionKey, "/all"), q, &env); err != nil {
		return 0, err
	}
	if len(env.MediaContainer.Metadata) == 0 {
		return 0, nil
	}
	return int64(env.MediaContainer.Metadata[0].AddedAt), nil
}

// LibraryCollections lists a library's collections with their sizes.
func (c *Client) LibraryCollections(ctx context.Context, sectionKey string) ([]Collection, error) {
	// Collections normally come back as Metadata; accept Directory too.
	var env envelope[struct {
		Metadata  []Collection `json:"Metadata"`
		Directory []Collection `json:"Directory"`
	}]
	if _, err := c.get(ctx, sectionPath(sectionKey, "/collections"), nil, &env); err != nil {
		return nil, err
	}
	return append(env.MediaContainer.Metadata, env.MediaContainer.Directory...), nil
}

// LibraryTags lists the values of a filterable tag, such as "genre", in a library.
// Each tag's Key can be passed back as a filter to LibraryItemCount.
func (c *Client) LibraryTags(ctx context.Context, sectionKey, tag string) ([]Tag, error) {
	var env envelope[struct {
		Directory []Tag `json:"Directory"`
	}]
	if _, err := c.get(ctx, sectionPath(sectionKey, "/"+url.PathEscape(tag)), nil, &env); err != nil {
		return nil, err
	}
	return env.MediaContainer.Directory, nil
}

// LibraryItems lists every item of plexType in a library, a page at a time,
// calling fn with each page. It stops at the first error fn returns.
func (c *Client) LibraryItems(ctx context.Context, sectionKey string, plexType int, fn func([]Item) error) error {
	q := url.Values{}
	if plexType > 0 {
		q.Set("type", strconv.Itoa(plexType))
	}
	return paginate(ctx, c, sectionPath(sectionKey, "/all"), q, fn)
}

// History lists every play recorded since the given Unix time, by any
// account, newest first, a page at a time. It needs the server owner's token.
func (c *Client) History(ctx context.Context, since int64, fn func([]HistoryEntry) error) error {
	q := url.Values{}
	q.Set("sort", "viewedAt:desc")
	q.Set("viewedAt>", strconv.FormatInt(since, 10)) // encodes as viewedAt%3E=since, Plex's ">=" filter
	return paginate(ctx, c, "/status/sessions/history/all", q, fn)
}

// paginate fetches path page by page, passing each page's Metadata to fn,
// until the container's total size is reached or a page comes back short.
func paginate[T any](ctx context.Context, c *Client, path string, base url.Values, fn func([]T) error) error {
	for start := 0; ; {
		q := url.Values{}
		for k, v := range base {
			q[k] = v
		}
		q.Set("X-Plex-Container-Start", strconv.Itoa(start))
		q.Set("X-Plex-Container-Size", strconv.Itoa(c.pageSize))
		var env envelope[struct {
			TotalSize *Int `json:"totalSize"`
			Metadata  []T  `json:"Metadata"`
		}]
		hdr, err := c.get(ctx, path, q, &env)
		if err != nil {
			return err
		}
		page := env.MediaContainer.Metadata
		if len(page) > 0 {
			if err := fn(page); err != nil {
				return err
			}
		}
		start += len(page)
		total, known := totalSize(env.MediaContainer.TotalSize, hdr)
		if len(page) == 0 || (known && int64(start) >= total) || (!known && len(page) < c.pageSize) {
			return nil
		}
	}
}

// BandwidthSamples returns the server's recent per-device traffic samples, at
// the finest resolution Plex keeps. It needs Plex Pass and the owner's token.
func (c *Client) BandwidthSamples(ctx context.Context) ([]BandwidthSample, error) {
	q := url.Values{}
	q.Set("timespan", "6") // 6 = seconds resolution
	var env envelope[struct {
		StatisticsBandwidth []BandwidthSample `json:"StatisticsBandwidth"`
	}]
	if _, err := c.get(ctx, "/statistics/bandwidth", q, &env); err != nil {
		return nil, err
	}
	return env.MediaContainer.StatisticsBandwidth, nil
}

// UpdateStatus reports the update the server last found, without asking it
// to check again or to download anything.
func (c *Client) UpdateStatus(ctx context.Context) (*UpdateStatus, error) {
	var env envelope[UpdateStatus]
	if _, err := c.get(ctx, "/updater/status", nil, &env); err != nil {
		return nil, err
	}
	return &env.MediaContainer, nil
}

// Sessions lists active playback sessions.
func (c *Client) Sessions(ctx context.Context) ([]Session, error) {
	var env envelope[struct {
		Metadata []Session `json:"Metadata"`
	}]
	if _, err := c.get(ctx, "/status/sessions", nil, &env); err != nil {
		return nil, err
	}
	return env.MediaContainer.Metadata, nil
}

// ResourceStats returns the most recent host and process resource sample,
// or nil if the server has none. Plex only reports these to the server owner.
func (c *Client) ResourceStats(ctx context.Context) (*ResourceStats, error) {
	q := url.Values{}
	q.Set("timespan", "6")
	var env envelope[struct {
		StatisticsResources []ResourceStats `json:"StatisticsResources"`
	}]
	if _, err := c.get(ctx, "/statistics/resources", q, &env); err != nil {
		return nil, err
	}
	var latest *ResourceStats
	for i := range env.MediaContainer.StatisticsResources {
		s := &env.MediaContainer.StatisticsResources[i]
		if latest == nil || s.At > latest.At {
			latest = s
		}
	}
	return latest, nil
}

// Activities lists running background tasks such as library scans.
func (c *Client) Activities(ctx context.Context) ([]Activity, error) {
	var env envelope[struct {
		Activity []Activity `json:"Activity"`
	}]
	if _, err := c.get(ctx, "/activities", nil, &env); err != nil {
		return nil, err
	}
	return env.MediaContainer.Activity, nil
}
