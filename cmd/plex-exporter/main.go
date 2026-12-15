// Command plex-exporter serves Prometheus metrics for a Plex Media Server.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/PeterHallAU/plex-exporter/internal/collector"
	"github.com/PeterHallAU/plex-exporter/internal/plex"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Set at build time with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = "unknown"
)

type options struct {
	listenAddress string
	metricsPath   string
	logLevel      string
	logFormat     string

	plexURL            string
	plexToken          string
	plexTokenFile      string
	timeout            time.Duration
	caFile             string
	insecureSkipVerify bool

	collector collector.Config
}

func main() {
	opts, err := parseFlags(os.Args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "plex-exporter:", err)
		os.Exit(1)
	}
}

// parseFlags reads options from args, falling back to PLEX_EXPORTER_* style
// environment variables for each flag's default.
func parseFlags(args []string) (*options, error) {
	o := &options{}
	fs := flag.NewFlagSet("plex-exporter", flag.ContinueOnError)

	fs.StringVar(&o.listenAddress, "web.listen-address", envString("WEB_LISTEN_ADDRESS", ":10065"), "Address to serve metrics on. Env: WEB_LISTEN_ADDRESS")
	fs.StringVar(&o.metricsPath, "web.telemetry-path", envString("WEB_TELEMETRY_PATH", "/metrics"), "Path to serve metrics under. Env: WEB_TELEMETRY_PATH")
	fs.StringVar(&o.logLevel, "log.level", envString("LOG_LEVEL", "info"), "Log level: debug, info, warn, error. Env: LOG_LEVEL")
	fs.StringVar(&o.logFormat, "log.format", envString("LOG_FORMAT", "text"), "Log format: text or json. Env: LOG_FORMAT")

	fs.StringVar(&o.plexURL, "plex.url", envString("PLEX_URL", "http://localhost:32400"), "Plex Media Server base URL. Env: PLEX_URL")
	fs.StringVar(&o.plexToken, "plex.token", envString("PLEX_TOKEN", ""), "Plex authentication token. Prefer --plex.token-file or the env var, since flags are visible in the process list. Env: PLEX_TOKEN")
	fs.StringVar(&o.plexTokenFile, "plex.token-file", envString("PLEX_TOKEN_FILE", ""), "File holding the Plex token. Env: PLEX_TOKEN_FILE")
	fs.DurationVar(&o.timeout, "plex.timeout", envDuration("PLEX_TIMEOUT", 10*time.Second), "Time limit for one scrape of Plex. Shortened to fit the scrape timeout Prometheus sends. Env: PLEX_TIMEOUT")
	fs.StringVar(&o.caFile, "plex.ca-file", envString("PLEX_CA_FILE", ""), "PEM file of a CA to trust for Plex, in addition to the system's, for a self-signed or private certificate. Env: PLEX_CA_FILE")
	fs.BoolVar(&o.insecureSkipVerify, "plex.insecure-skip-verify", envBool("PLEX_INSECURE_SKIP_VERIFY", false), "Skip TLS certificate checks for Plex. Env: PLEX_INSECURE_SKIP_VERIFY")

	fs.BoolVar(&o.collector.Library, "collector.library", envBool("COLLECTOR_LIBRARY", true), "Collect library item counts. Env: COLLECTOR_LIBRARY")
	fs.BoolVar(&o.collector.Sessions, "collector.sessions", envBool("COLLECTOR_SESSIONS", true), "Collect playback sessions. Env: COLLECTOR_SESSIONS")
	fs.BoolVar(&o.collector.SessionsByUser, "collector.sessions.by-user", envBool("COLLECTOR_SESSIONS_BY_USER", false), "Add a user label to plex_sessions and the play counters. Env: COLLECTOR_SESSIONS_BY_USER")
	fs.BoolVar(&o.collector.Streams, "collector.sessions.streams", envBool("COLLECTOR_SESSIONS_STREAMS", false), "Add per-stream series with user, device and title. Env: COLLECTOR_SESSIONS_STREAMS")
	fs.IntVar(&o.collector.MaxStreams, "collector.sessions.max-streams", envInt("COLLECTOR_SESSIONS_MAX_STREAMS", 20), "Most streams to report with --collector.sessions.streams. Env: COLLECTOR_SESSIONS_MAX_STREAMS")
	fs.BoolVar(&o.collector.Playback, "collector.playback", envBool("COLLECTOR_PLAYBACK", true), "Count plays and watch time by polling sessions in the background. Env: COLLECTOR_PLAYBACK")
	fs.BoolVar(&o.collector.Bandwidth, "collector.bandwidth", envBool("COLLECTOR_BANDWIDTH", true), "Count bytes sent, from Plex's bandwidth statistics (Plex Pass). Env: COLLECTOR_BANDWIDTH")
	fs.DurationVar(&o.collector.PollInterval, "collector.poll-interval", envDuration("COLLECTOR_POLL_INTERVAL", 10*time.Second), "How often the playback and bandwidth collectors poll Plex. Env: COLLECTOR_POLL_INTERVAL")
	fs.BoolVar(&o.collector.Updates, "collector.updates", envBool("COLLECTOR_UPDATES", true), "Report whether a Plex Media Server update is available. Env: COLLECTOR_UPDATES")
	fs.BoolVar(&o.collector.Resources, "collector.resources", envBool("COLLECTOR_RESOURCES", true), "Collect host and process CPU and memory use. Env: COLLECTOR_RESOURCES")
	fs.BoolVar(&o.collector.Activities, "collector.activities", envBool("COLLECTOR_ACTIVITIES", true), "Collect background activities. Env: COLLECTOR_ACTIVITIES")
	fs.IntVar(&o.collector.LibraryConcurrency, "collector.library.concurrency", envInt("COLLECTOR_LIBRARY_CONCURRENCY", 4), "Parallel requests when counting library items. Env: COLLECTOR_LIBRARY_CONCURRENCY")
	fs.BoolVar(&o.collector.LibraryCollections, "collector.library.collections", envBool("COLLECTOR_LIBRARY_COLLECTIONS", true), "Report the number of items in each collection. Env: COLLECTOR_LIBRARY_COLLECTIONS")
	fs.BoolVar(&o.collector.Content, "collector.content", envBool("COLLECTOR_CONTENT", false), "Scan libraries in the background for size, runtime, resolution, codec, rating, decade and genre. Env: COLLECTOR_CONTENT")
	fs.DurationVar(&o.collector.ContentInterval, "collector.content.interval", envDuration("COLLECTOR_CONTENT_INTERVAL", time.Hour), "Time between content scans. Env: COLLECTOR_CONTENT_INTERVAL")
	fs.DurationVar(&o.collector.ContentTimeout, "collector.content.timeout", envDuration("COLLECTOR_CONTENT_TIMEOUT", 5*time.Minute), "Time limit for one content scan. Env: COLLECTOR_CONTENT_TIMEOUT")
	fs.BoolVar(&o.collector.ContentWatchHistory, "collector.content.watch-history", envBool("COLLECTOR_CONTENT_WATCH_HISTORY", true), "Read the watch history during content scans to report when items were last played. Env: COLLECTOR_CONTENT_WATCH_HISTORY")
	fs.IntVar(&o.collector.ContentTopStudios, "collector.content.top-studios", envInt("COLLECTOR_CONTENT_TOP_STUDIOS", 0), "Report this many studios with the most items, plus \"other\". 0 turns studio metrics off. Env: COLLECTOR_CONTENT_TOP_STUDIOS")

	showVersion := fs.Bool("version", false, "Print version and exit.")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if *showVersion {
		fmt.Printf("plex-exporter %s (commit %s, %s)\n", version, commit, runtime.Version())
		os.Exit(0)
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if o.plexTokenFile != "" {
		b, err := os.ReadFile(o.plexTokenFile)
		if err != nil {
			return nil, fmt.Errorf("reading token file: %w", err)
		}
		o.plexToken = strings.TrimSpace(string(b))
	}
	o.collector.Timeout = o.timeout
	return o, nil
}

func newLogger(level, format string) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("invalid log level %q", level)
	}
	hopts := &slog.HandlerOptions{Level: lvl}
	switch format {
	case "text":
		return slog.New(slog.NewTextHandler(os.Stderr, hopts)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(os.Stderr, hopts)), nil
	default:
		return nil, fmt.Errorf("invalid log format %q", format)
	}
}

func run(o *options) error {
	logger, err := newLogger(o.logLevel, o.logFormat)
	if err != nil {
		return err
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	if o.caFile != "" {
		pool, err := certPool(o.caFile)
		if err != nil {
			return err
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	if o.insecureSkipVerify {
		if o.caFile != "" {
			return errors.New("--plex.ca-file and --plex.insecure-skip-verify cannot be used together")
		}
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // opt-in for self-signed Plex certificates
	}
	client, err := plex.NewClient(o.plexURL, o.plexToken, "plex-exporter/"+version, &http.Client{Transport: transport})
	if err != nil {
		return err
	}
	if o.plexToken == "" {
		logger.Warn("no Plex token set; this only works if Plex allows unauthenticated access from this network")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	plexCollector := collector.New(client, o.collector, logger)
	go plexCollector.Run(ctx)

	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		buildInfo(),
	)

	mux := http.NewServeMux()
	mux.Handle(o.metricsPath, metricsHandler(reg, plexCollector, logger))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = landingPage.Execute(w, map[string]string{"Version": version, "MetricsPath": o.metricsPath})
	})

	srv := &http.Server{
		Addr:              o.listenAddress,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting plex-exporter", "version", version, "listen", o.listenAddress, "plex_url", o.plexURL)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// scrapeTimeoutHeader is sent by Prometheus with every scrape.
const scrapeTimeoutHeader = "X-Prometheus-Scrape-Timeout-Seconds"

// metricsHandler serves the exporter's own metrics from base and the Plex
// metrics from c. Each request gets its own registry for c, so the scrape
// can be bounded by the timeout the scraper sent.
func metricsHandler(base prometheus.Gatherer, c *collector.Collector, logger *slog.Logger) http.Handler {
	opts := promhttp.HandlerOpts{
		ErrorLog:      slog.NewLogLogger(logger.Handler(), slog.LevelError),
		ErrorHandling: promhttp.ContinueOnError,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plexReg := prometheus.NewRegistry()
		if err := plexReg.Register(c.WithTimeout(scrapeBudget(r))); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		promhttp.HandlerFor(prometheus.Gatherers{base, plexReg}, opts).ServeHTTP(w, r)
	})
}

// scrapeBudget returns how long this scrape may spend querying Plex: the
// scraper's timeout less a margin for encoding and sending the response,
// or 0 (meaning --plex.timeout alone applies) without a usable header.
func scrapeBudget(r *http.Request) time.Duration {
	secs, err := strconv.ParseFloat(r.Header.Get(scrapeTimeoutHeader), 64)
	if err != nil || secs <= 0 || secs > 24*3600 {
		return 0
	}
	d := time.Duration(secs * float64(time.Second))
	return d - min(d/5, 500*time.Millisecond)
}

func buildInfo() prometheus.Collector {
	g := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "plex_exporter_build_info",
		Help: "Build information for plex-exporter. Always 1.",
	}, []string{"version", "revision", "goversion"})
	g.WithLabelValues(version, commit, runtime.Version()).Set(1)
	return g
}

var landingPage = template.Must(template.New("landing").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><title>Plex Exporter</title></head>
<body>
<h1>Plex Exporter</h1>
<p>Version {{.Version}}</p>
<ul>
<li><a href="{{.MetricsPath}}">Metrics</a></li>
<li><a href="/healthz">Health</a></li>
</ul>
</body>
</html>
`))

func envString(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
		fmt.Fprintf(os.Stderr, "ignoring invalid boolean %s=%q\n", key, v)
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
		fmt.Fprintf(os.Stderr, "ignoring invalid integer %s=%q\n", key, v)
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		fmt.Fprintf(os.Stderr, "ignoring invalid duration %s=%q\n", key, v)
	}
	return def
}

// maxCAFileBytes bounds the CA file, which should hold a few certificates at most.
const maxCAFileBytes = 1 << 20

// certPool returns the system's trusted CAs plus those in the PEM file at path.
func certPool(path string) (*x509.CertPool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("reading CA file: %w", err)
	}
	defer func() { _ = f.Close() }()
	pem, err := io.ReadAll(io.LimitReader(f, maxCAFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading CA file: %w", err)
	}
	if len(pem) > maxCAFileBytes {
		return nil, fmt.Errorf("CA file %s is larger than %d bytes", path, maxCAFileBytes)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool() // e.g. no system store in a minimal container
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("CA file %s holds no PEM certificates", path)
	}
	return pool, nil
}
