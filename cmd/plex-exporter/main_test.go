package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/PeterHallAU/plex-exporter/internal/collector"
	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
)

func writeTestCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCertPool(t *testing.T) {
	if _, err := certPool(writeTestCA(t)); err != nil {
		t.Errorf("valid CA file: %v", err)
	}

	dir := t.TempDir()
	notPEM := filepath.Join(dir, "not.pem")
	_ = os.WriteFile(notPEM, []byte("hello"), 0o600)
	tooBig := filepath.Join(dir, "big.pem")
	_ = os.WriteFile(tooBig, []byte(strings.Repeat("x", maxCAFileBytes+1)), 0o600)

	for name, path := range map[string]string{
		"missing": filepath.Join(dir, "missing.pem"),
		"not PEM": notPEM,
		"too big": tooBig,
	} {
		if _, err := certPool(path); err == nil {
			t.Errorf("%s: certPool succeeded, want error", name)
		}
	}
}

func TestCAFileAndInsecureConflict(t *testing.T) {
	o, err := parseFlags([]string{"--plex.ca-file", writeTestCA(t), "--plex.insecure-skip-verify", "--log.level", "error"})
	if err != nil {
		t.Fatal(err)
	}
	if err := run(o); err == nil || !strings.Contains(err.Error(), "cannot be used together") {
		t.Errorf("run = %v, want a conflict error", err)
	}
}

func TestScrapeBudget(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{"", 0},
		{"abc", 0},
		{"0", 0},
		{"-5", 0},
		{"10", 9500 * time.Millisecond},
		{"15.5", 15 * time.Second},
		{"1", 800 * time.Millisecond},
	} {
		r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if tc.header != "" {
			r.Header.Set(scrapeTimeoutHeader, tc.header)
		}
		if got := scrapeBudget(r); got != tc.want {
			t.Errorf("header %q: got %s, want %s", tc.header, got, tc.want)
		}
	}
}

// The handler serves the exporter's own metrics and the Plex metrics, and
// a scrape with a short timeout header returns plex_up 0 in time when Plex
// does not answer.
func TestMetricsHandlerHonoursScrapeTimeout(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); slow.Close() })

	client, err := plex.NewClient(slow.URL, "token", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := collector.New(client, collector.Config{Timeout: 30 * time.Second}, logger)
	base := prometheus.NewRegistry()
	base.MustRegister(buildInfo())
	srv := httptest.NewServer(metricsHandler(base, c, logger))
	t.Cleanup(srv.Close)

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set(scrapeTimeoutHeader, "0.5")
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("scrape took %s with a 0.5s timeout header", took)
	}
	for _, want := range []string{"plex_up 0", "plex_exporter_build_info{"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("response lacks %q:\n%s", want, body)
		}
	}
	// Scrapes are repeatable: each gets a fresh registry for the collector.
	req2, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req2.Header.Set(scrapeTimeoutHeader, "0.5")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Errorf("second scrape: status %d", resp2.StatusCode)
	}
}
