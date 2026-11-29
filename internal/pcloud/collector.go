package pcloud

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	upDesc = prometheus.NewDesc("pcloud_up",
		"Whether the last pCloud API call succeeded.", nil, nil)
	quotaDesc = prometheus.NewDesc("pcloud_quota_bytes",
		"Storage quota of the pCloud account, in bytes.", nil, nil)
	usedDesc = prometheus.NewDesc("pcloud_used_bytes",
		"Storage used by the pCloud account, in bytes.", nil, nil)
	durationDesc = prometheus.NewDesc("pcloud_scrape_duration_seconds",
		"Duration of the last pCloud API call, in seconds.", nil, nil)
)

// UserInfoFetcher is what the collector needs from a Client.
type UserInfoFetcher interface {
	UserInfo(ctx context.Context) (UserInfo, error)
}

// Collector calls pCloud when it is scraped, at most about once per
// interval. Scrapes closer together get the last result, failures included,
// so neither several Prometheus servers nor a bad token multiply calls to
// pCloud.
type Collector struct {
	fetcher  UserInfoFetcher
	interval time.Duration
	timeout  time.Duration
	logger   *slog.Logger
	now      func() time.Time

	// mu is held across the call, so concurrent scrapes wait for one call
	// rather than each making their own.
	mu        sync.Mutex
	fetched   bool
	fetchedAt time.Time // when the last call started
	info      UserInfo
	err       error
	duration  time.Duration
}

// NewCollector returns a collector that calls f at most about once per
// interval, each call bounded by timeout.
func NewCollector(f UserInfoFetcher, interval, timeout time.Duration, logger *slog.Logger) *Collector {
	return &Collector{fetcher: f, interval: interval, timeout: timeout, logger: logger, now: time.Now}
}

// Describe implements prometheus.Collector.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- upDesc
	ch <- quotaDesc
	ch <- usedDesc
	ch <- durationDesc
}

// Collect implements prometheus.Collector. On a failed call it reports
// pcloud_up 0 and no usage, rather than the last good values.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.fresh() {
		c.fetch()
	}

	ch <- prometheus.MustNewConstMetric(durationDesc, prometheus.GaugeValue, c.duration.Seconds())
	if c.err != nil {
		ch <- prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, 1)
	ch <- prometheus.MustNewConstMetric(quotaDesc, prometheus.GaugeValue, float64(c.info.QuotaBytes))
	ch <- prometheus.MustNewConstMetric(usedDesc, prometheus.GaugeValue, float64(c.info.UsedBytes))
}

// fresh reports whether the last result can answer this scrape. A result
// stays fresh for nine tenths of the interval from the call's start, so
// scrapes one interval apart each make a call even when their timing wobbles,
// while scrapes closer together share one.
func (c *Collector) fresh() bool {
	return c.fetched && c.now().Sub(c.fetchedAt) < c.interval-c.interval/10
}

func (c *Collector) fetch() {
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
	defer cancel()

	start := c.now()
	c.info, c.err = c.fetcher.UserInfo(ctx)
	c.duration = c.now().Sub(start)
	c.fetched = true
	c.fetchedAt = start

	if c.err != nil {
		attrs := []any{"error", c.err.Error()}
		var apiErr *APIError
		if errors.As(c.err, &apiErr) {
			attrs = append(attrs, "result", apiErr.Result)
		}
		c.logger.Warn("pcloud userinfo failed", attrs...)
	}
}
