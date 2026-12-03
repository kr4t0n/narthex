package pcloud

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/kr4t0n/narthex/internal/exporter"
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
// interval (exporter.Cache). Scrapes closer together get the last result,
// failures included, so neither several Prometheus servers nor a bad token
// multiply calls to pCloud.
type Collector struct {
	fetcher UserInfoFetcher
	cache   *exporter.Cache[UserInfo]
	logger  *slog.Logger
	now     func() time.Time
}

// NewCollector returns a collector that calls f at most about once per
// interval, each call bounded by timeout.
func NewCollector(f UserInfoFetcher, interval, timeout time.Duration, logger *slog.Logger) *Collector {
	return &Collector{
		fetcher: f,
		cache:   exporter.NewCache[UserInfo](interval, timeout),
		logger:  logger,
		now:     time.Now,
	}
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
	r := c.cache.Get(c.now, c.fetcher.UserInfo)
	if r.Called && r.Err != nil {
		attrs := []any{"error", r.Err.Error()}
		var apiErr *APIError
		if errors.As(r.Err, &apiErr) {
			attrs = append(attrs, "result", apiErr.Result)
		}
		c.logger.Warn("pcloud userinfo failed", attrs...)
	}

	ch <- prometheus.MustNewConstMetric(durationDesc, prometheus.GaugeValue, r.Duration.Seconds())
	if r.Err != nil {
		ch <- prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, 1)
	ch <- prometheus.MustNewConstMetric(quotaDesc, prometheus.GaugeValue, float64(r.Value.QuotaBytes))
	ch <- prometheus.MustNewConstMetric(usedDesc, prometheus.GaugeValue, float64(r.Value.UsedBytes))
}
