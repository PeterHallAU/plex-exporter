package plex

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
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
			got, err := c.LibraryItemCount(context.Background(), "7", TypeEpisode)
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
