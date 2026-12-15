package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestFlexibleScalars(t *testing.T) {
	var v struct {
		A, B, C, D Int
		E, F       Float
		G, H, I, J Bool
	}
	in := `{"A":42,"B":"42","C":null,"D":"","E":1.5,"F":"2.5","G":true,"H":"1","I":0,"J":"false"}`
	if err := json.Unmarshal([]byte(in), &v); err != nil {
		t.Fatal(err)
	}
	if v.A != 42 || v.B != 42 || v.C != 0 || v.D != 0 {
		t.Errorf("ints: %+v", v)
	}
	if v.E != 1.5 || v.F != 2.5 {
		t.Errorf("floats: %+v", v)
	}
	if !v.G || !v.H || v.I || v.J {
		t.Errorf("bools: %+v", v)
	}

	var bad struct{ X Int }
	if err := json.Unmarshal([]byte(`{"X":"abc"}`), &bad); err == nil {
		t.Error("expected error for non-numeric Int")
	}
}

func TestClientRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Plex-Token"); got != "secret" {
			t.Errorf("token header = %q", got)
		}
		if r.URL.Query().Has("X-Plex-Token") {
			t.Error("token must not be sent in the query string")
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("Accept = %q", got)
		}
		if r.URL.Path != "/plex/" {
			t.Errorf("path = %q, want base path preserved", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"MediaContainer":{"friendlyName":"srv","version":"1.2.3"}}`))
	}))
	defer srv.Close()

	c, err := NewClient(srv.URL+"/plex/", "secret", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.ServerInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.FriendlyName != "srv" || info.Version != "1.2.3" {
		t.Errorf("info = %+v", info)
	}
}

func TestStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	c, _ := NewClient(srv.URL, "supersecret-token", "", nil)
	_, err := c.Sessions(context.Background())
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusUnauthorized {
		t.Fatalf("err = %v, want StatusError 401", err)
	}
	if strings.Contains(err.Error(), "supersecret-token") {
		t.Error("error message leaks the token")
	}
}

func TestLibraryItemCountFallbacks(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		header string
		want   int64
	}{
		{"totalSize in body", `{"MediaContainer":{"size":0,"totalSize":"77"}}`, "", 77},
		{"total in header", `{"MediaContainer":{"size":0}}`, "88", 88},
		{"size only", `{"MediaContainer":{"size":5}}`, "", 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/library/sections/7/all" || r.URL.Query().Get("type") != "4" {
					t.Errorf("unexpected request %s", r.URL)
				}
				if tc.header != "" {
					w.Header().Set("X-Plex-Container-Total-Size", tc.header)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c, _ := NewClient(srv.URL, "", "", nil)
			got, err := c.LibraryItemCount(context.Background(), "7", TypeEpisode, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestResourceStatsPicksLatest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"MediaContainer":{"StatisticsResources":[
			{"at":100,"hostCpuUtilization":1},{"at":300,"hostCpuUtilization":3},{"at":200,"hostCpuUtilization":2}]}}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", "", nil)
	s, err := c.ResourceStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s == nil || s.HostCPUUtilization != 3 {
		t.Errorf("got %+v, want the sample at 300", s)
	}
}

func TestRedirectToOtherHostIsRefused(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect target was contacted (token header %q)", r.Header.Get("X-Plex-Token"))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/", http.StatusFound)
	}))
	defer srv.Close()

	c, _ := NewClient(srv.URL, "supersecret-token", "", nil)
	_, err := c.ServerInfo(context.Background())
	if err == nil {
		t.Fatal("expected error for cross-host redirect")
	}
	if strings.Contains(err.Error(), "supersecret-token") {
		t.Error("error message leaks the token")
	}
}

func TestRedirectOnSameHostIsFollowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/moved", http.StatusFound)
			return
		}
		if got := r.Header.Get("X-Plex-Token"); got != "secret" {
			t.Errorf("token header after redirect = %q", got)
		}
		_, _ = w.Write([]byte(`{"MediaContainer":{"friendlyName":"srv"}}`))
	}))
	defer srv.Close()

	c, _ := NewClient(srv.URL, "secret", "", nil)
	info, err := c.ServerInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.FriendlyName != "srv" {
		t.Errorf("info = %+v", info)
	}
}

func TestNewClientDoesNotModifyCallerClient(t *testing.T) {
	hc := &http.Client{}
	if _, err := NewClient("http://localhost:32400", "", "", hc); err != nil {
		t.Fatal(err)
	}
	if hc.CheckRedirect != nil {
		t.Error("NewClient changed the caller's http.Client")
	}
}

func TestNewClientRejectsBadURLs(t *testing.T) {
	for _, u := range []string{"", "localhost:32400", "ftp://host", "http://"} {
		if _, err := NewClient(u, "", "", nil); err == nil {
			t.Errorf("NewClient(%q) succeeded, want error", u)
		}
	}
}

func TestLibraryItemsPaginates(t *testing.T) {
	const total = 5
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		q := r.URL.Query()
		if q.Get("type") != "1" {
			t.Errorf("type = %q", q.Get("type"))
		}
		start, _ := strconv.Atoi(q.Get("X-Plex-Container-Start"))
		size, _ := strconv.Atoi(q.Get("X-Plex-Container-Size"))
		var items []string
		for i := start; i < min(start+size, total); i++ {
			items = append(items, fmt.Sprintf(`{"ratingKey":"%d"}`, i))
		}
		_, _ = fmt.Fprintf(w, `{"MediaContainer":{"size":%d,"totalSize":%d,"Metadata":[%s]}}`, len(items), total, strings.Join(items, ","))
	}))
	defer srv.Close()

	c, _ := NewClient(srv.URL, "", "", nil)
	c.pageSize = 2
	var keys []string
	err := c.LibraryItems(context.Background(), "1", TypeMovie, func(items []Item) error {
		for _, it := range items {
			keys = append(keys, it.RatingKey)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(keys, ","); got != "0,1,2,3,4" {
		t.Errorf("items = %s, want 0,1,2,3,4", got)
	}
	if requests != 3 {
		t.Errorf("made %d requests, want 3", requests)
	}
}

func TestLibraryItemsStopsOnCallbackError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"MediaContainer":{"totalSize":100,"Metadata":[{"ratingKey":"1"}]}}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", "", nil)
	c.pageSize = 1
	stop := errors.New("stop")
	if err := c.LibraryItems(context.Background(), "1", 0, func([]Item) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("err = %v, want the callback's error", err)
	}
}

func TestLibraryItemCountPassesFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("unwatched") != "1" || q.Get("X-Plex-Container-Size") != "0" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"MediaContainer":{"size":0,"totalSize":12}}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", "", nil)
	filter := url.Values{"unwatched": {"1"}}
	n, err := c.LibraryItemCount(context.Background(), "1", TypeMovie, filter)
	if err != nil || n != 12 {
		t.Errorf("got %d, %v; want 12", n, err)
	}
	if len(filter) != 1 {
		t.Error("LibraryItemCount modified the caller's filter")
	}
}

func TestLatestAddedAt(t *testing.T) {
	for body, want := range map[string]int64{
		`{"MediaContainer":{"size":1,"Metadata":[{"addedAt":"1734300000"}]}}`: 1734300000,
		`{"MediaContainer":{"size":0}}`:                                       0,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if q := r.URL.Query(); q.Get("sort") != "addedAt:desc" || q.Get("X-Plex-Container-Size") != "1" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(body))
		}))
		c, _ := NewClient(srv.URL, "", "", nil)
		got, err := c.LatestAddedAt(context.Background(), "1", TypeEpisode)
		srv.Close()
		if err != nil || got != want {
			t.Errorf("body %s: got %d, %v; want %d", body, got, err, want)
		}
	}
}

func TestLibraryCollectionsAcceptsMetadataOrDirectory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/library/sections/1/collections" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"MediaContainer":{
			"Metadata":[{"ratingKey":"1","title":"A","childCount":3}],
			"Directory":[{"ratingKey":"2","title":"B","childCount":"4"}]}}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", "", nil)
	cols, err := c.LibraryCollections(context.Background(), "1")
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) != 2 || cols[0].ChildCount != 3 || cols[1].ChildCount != 4 {
		t.Errorf("collections = %+v", cols)
	}
}

func TestHistoryRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status/sessions/history/all" {
			t.Errorf("path = %s", r.URL.Path)
		}
		// The filter must reach Plex as viewedAt>=since.
		if !strings.Contains(r.URL.RawQuery, "viewedAt%3E=1700000000") {
			t.Errorf("query %q lacks the viewedAt filter", r.URL.RawQuery)
		}
		if r.URL.Query().Get("sort") != "viewedAt:desc" {
			t.Errorf("sort = %q", r.URL.Query().Get("sort"))
		}
		_, _ = w.Write([]byte(`{"MediaContainer":{"size":2,"totalSize":2,"Metadata":[
			{"ratingKey":"1","viewedAt":1700000100,"accountID":1},{"ratingKey":"2","viewedAt":"1700000050","accountID":"2"}]}}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", "", nil)
	var got []HistoryEntry
	err := c.History(context.Background(), 1700000000, func(rows []HistoryEntry) error {
		got = append(got, rows...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].ViewedAt != 1700000050 || got[1].AccountID != 2 {
		t.Errorf("history = %+v", got)
	}
}

func TestBandwidthSamples(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/statistics/bandwidth" || r.URL.Query().Get("timespan") != "6" {
			t.Errorf("request = %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"MediaContainer":{"StatisticsBandwidth":[
			{"accountID":1,"deviceID":2,"timespan":6,"at":100,"lan":true,"bytes":"1234"}]}}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", "", nil)
	samples, err := c.BandwidthSamples(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 1 || samples[0].Bytes != 1234 || !samples[0].Lan || samples[0].DeviceID != 2 {
		t.Errorf("samples = %+v", samples)
	}
}

func TestUpdateStatusIsReadOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only the status is read: /updater/check would make Plex check or download.
		if r.Method != http.MethodGet || r.URL.Path != "/updater/status" {
			t.Errorf("request = %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(`{"MediaContainer":{"checkedAt":"1734390000","Release":[{"version":"1.2.3","state":"notify"}]}}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "", "", nil)
	st, err := c.UpdateStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.CheckedAt != 1734390000 || len(st.Releases) != 1 || st.Releases[0].Version != "1.2.3" {
		t.Errorf("status = %+v", st)
	}
}

func TestSessionKey(t *testing.T) {
	if k := (Session{SessionKey: "7", Session: SessionDetail{ID: "abc"}}).Key(); k != "abc" {
		t.Errorf("Key() = %q, want the Session id", k)
	}
	if k := (Session{SessionKey: "7"}).Key(); k != "7" {
		t.Errorf("Key() = %q, want the sessionKey fallback", k)
	}
}
