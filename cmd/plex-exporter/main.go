// Command plex-exporter serves a Plex Media Server's version, playback
// sessions, library sizes and the bytes it sends as Prometheus metrics. It is
// configured only through environment variables; see README.md beside this
// file.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kr4t0n/narthex/internal/exporter"
	"github.com/kr4t0n/narthex/internal/plex"
)

// refreshTimeout bounds each refresh, every call to Plex in it together. It
// stays under Prometheus's default 10 s scrape timeout, so a hung server
// still leaves time to answer the scrape.
const refreshTimeout = 5 * time.Second

type config struct {
	token           string
	plexURL         string
	tlsServerName   string
	listenAddress   string
	refreshInterval time.Duration
}

func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		// A Secret made from a file often keeps the file's final newline.
		token:           strings.TrimSpace(getenv("PLEX_TOKEN")),
		plexURL:         getenv("PLEX_URL"),
		tlsServerName:   getenv("PLEX_TLS_SERVER_NAME"),
		listenAddress:   getenv("PLEX_EXPORTER_LISTEN_ADDRESS"),
		refreshInterval: time.Minute,
	}
	if cfg.token == "" {
		return config{}, errors.New("PLEX_TOKEN is not set")
	}
	if cfg.plexURL == "" {
		// The server in the same pod, as the exporter runs beside Plex.
		cfg.plexURL = "http://127.0.0.1:32400"
	}
	if cfg.listenAddress == "" {
		cfg.listenAddress = ":10065"
	}
	if v := getenv("PLEX_REFRESH_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return config{}, fmt.Errorf("PLEX_REFRESH_INTERVAL: %w", err)
		}
		if d <= 0 {
			return config{}, fmt.Errorf("PLEX_REFRESH_INTERVAL must be positive, got %s", v)
		}
		cfg.refreshInterval = d
	}
	return cfg, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Getenv, os.Stderr, nil))
}

// run starts the exporter and blocks until ctx ends. It listens on ln when ln
// is not nil, and on the configured address otherwise.
func run(ctx context.Context, getenv func(string) string, stderr io.Writer, ln net.Listener) int {
	logger := slog.New(slog.NewTextHandler(stderr, nil))

	cfg, err := loadConfig(getenv)
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		return 2
	}
	client, err := plex.NewClient(cfg.plexURL, cfg.token, cfg.tlsServerName, &http.Client{Timeout: refreshTimeout})
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		return 2
	}
	reg, err := exporter.NewRegistry(plex.NewCollector(client, cfg.refreshInterval, refreshTimeout, logger))
	if err != nil {
		logger.Error("registering collectors", "error", err.Error())
		return 1
	}
	if ln == nil {
		ln, err = net.Listen("tcp", cfg.listenAddress)
		if err != nil {
			logger.Error("listening", "address", cfg.listenAddress, "error", err.Error())
			return 1
		}
	}
	logger.Info("plex exporter starting", "plex_url", cfg.plexURL, "tls_server_name", cfg.tlsServerName,
		"refresh_interval", cfg.refreshInterval.String())
	if err := exporter.Serve(ctx, ln, exporter.Handler(reg), logger); err != nil {
		logger.Error("serving", "error", err.Error())
		return 1
	}
	return 0
}
