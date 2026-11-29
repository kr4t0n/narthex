// Command pcloud-exporter serves a pCloud account's storage quota and used
// space as Prometheus metrics. It is configured only through environment
// variables; see README.md beside this file.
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
	"github.com/kr4t0n/narthex/internal/pcloud"
)

// callTimeout bounds each pCloud call. It stays under Prometheus's default
// 10 s scrape timeout, so a hung call still leaves time to answer the scrape.
const callTimeout = 5 * time.Second

type config struct {
	accessToken     string
	apiURL          string
	listenAddress   string
	refreshInterval time.Duration
}

func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		// A Secret made from a file often keeps the file's final newline.
		accessToken:     strings.TrimSpace(getenv("PCLOUD_ACCESS_TOKEN")),
		apiURL:          getenv("PCLOUD_API_URL"),
		listenAddress:   getenv("PCLOUD_EXPORTER_LISTEN_ADDRESS"),
		refreshInterval: time.Minute,
	}
	if cfg.accessToken == "" {
		return config{}, errors.New("PCLOUD_ACCESS_TOKEN is not set")
	}
	if cfg.apiURL == "" {
		cfg.apiURL = "https://api.pcloud.com"
	}
	if cfg.listenAddress == "" {
		cfg.listenAddress = ":10064"
	}
	if v := getenv("PCLOUD_REFRESH_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return config{}, fmt.Errorf("PCLOUD_REFRESH_INTERVAL: %w", err)
		}
		if d <= 0 {
			return config{}, fmt.Errorf("PCLOUD_REFRESH_INTERVAL must be positive, got %s", v)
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
	client, err := pcloud.NewClient(cfg.apiURL, cfg.accessToken, &http.Client{Timeout: callTimeout})
	if err != nil {
		logger.Error("invalid configuration", "error", err.Error())
		return 2
	}
	reg, err := exporter.NewRegistry(pcloud.NewCollector(client, cfg.refreshInterval, callTimeout, logger))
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
	logger.Info("pcloud exporter starting", "api_url", cfg.apiURL, "refresh_interval", cfg.refreshInterval.String())
	if err := exporter.Serve(ctx, ln, exporter.Handler(reg), logger); err != nil {
		logger.Error("serving", "error", err.Error())
		return 1
	}
	return 0
}
