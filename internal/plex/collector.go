package plex

import (
	"context"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/kr4t0n/narthex/internal/exporter"
)

var (
	upDesc = prometheus.NewDesc("plex_up",
		"Whether the last refresh from Plex Media Server succeeded.", nil, nil)
	durationDesc = prometheus.NewDesc("plex_scrape_duration_seconds",
		"Duration of the last refresh from Plex Media Server, in seconds.", nil, nil)
	infoDesc = prometheus.NewDesc("plex_server_info",
		"Plex Media Server's version, as a label on a constant 1.", []string{"version"}, nil)
	sessionsDesc = prometheus.NewDesc("plex_sessions",
		"Playback sessions, by how the media reaches the player and the player's state.",
		[]string{"kind", "state"}, nil)
	bandwidthDesc = prometheus.NewDesc("plex_sessions_bandwidth_bytes_per_second",
		"Bandwidth the playback sessions use, in bytes per second, by where the player is.",
		[]string{"location"}, nil)
	itemsDesc = prometheus.NewDesc("plex_library_items",
		"Top-level items in a library section, such as its movies, shows or artists.",
		[]string{"section", "type"}, nil)
)

// Every kind, state and location is reported, as 0 when no session has it,
// so a graph shows a session ending rather than a series disappearing.
var (
	kinds     = []string{"directplay", "directstream", "transcode", "unknown"}
	states    = []string{"playing", "paused", "buffering", "other"}
	locations = []string{"lan", "wan", "unknown"}
)

// SnapshotFetcher is what the collector needs from a Client.
type SnapshotFetcher interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

// Collector reads Plex when it is scraped, at most about once per interval
// (exporter.Cache).
type Collector struct {
	fetcher SnapshotFetcher
	cache   *exporter.Cache[Snapshot]
	logger  *slog.Logger
	now     func() time.Time
}

// NewCollector returns a collector that calls f at most about once per
// interval, each refresh bounded by timeout.
func NewCollector(f SnapshotFetcher, interval, timeout time.Duration, logger *slog.Logger) *Collector {
	return &Collector{
		fetcher: f,
		cache:   exporter.NewCache[Snapshot](interval, timeout),
		logger:  logger,
		now:     time.Now,
	}
}

// Describe implements prometheus.Collector.
func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- upDesc
	ch <- durationDesc
	ch <- infoDesc
	ch <- sessionsDesc
	ch <- bandwidthDesc
	ch <- itemsDesc
}

// Collect implements prometheus.Collector. On a failed refresh it reports
// plex_up 0 and nothing else from Plex, rather than the last good values.
func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	r := c.cache.Get(c.now, c.fetcher.Snapshot)
	if r.Called && r.Err != nil {
		c.logger.Warn("plex refresh failed", "error", r.Err.Error())
	}

	ch <- prometheus.MustNewConstMetric(durationDesc, prometheus.GaugeValue, r.Duration.Seconds())
	if r.Err != nil {
		ch <- prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, 0)
		return
	}
	s := r.Value
	ch <- prometheus.MustNewConstMetric(upDesc, prometheus.GaugeValue, 1)
	ch <- prometheus.MustNewConstMetric(infoDesc, prometheus.GaugeValue, 1, s.Version)

	type kindState struct{ kind, state string }
	sessions := make(map[kindState]int)
	bandwidth := make(map[string]int64)
	for _, x := range s.Sessions {
		sessions[kindState{x.Kind, x.State}]++
		bandwidth[x.Location] += x.BandwidthKbps
	}
	for _, k := range kinds {
		for _, st := range states {
			ch <- prometheus.MustNewConstMetric(sessionsDesc, prometheus.GaugeValue,
				float64(sessions[kindState{k, st}]), k, st)
		}
	}
	for _, l := range locations {
		// Plex reports kilobits per second: 1000 bits, 8 bits to a byte.
		ch <- prometheus.MustNewConstMetric(bandwidthDesc, prometheus.GaugeValue,
			float64(bandwidth[l])*1000/8, l)
	}

	// Two sections can share a title and type; their items are added up,
	// since one label set can be reported only once.
	type titleType struct{ title, typ string }
	items := make(map[titleType]int64)
	var order []titleType
	for _, l := range s.Libraries {
		k := titleType{l.Title, l.Type}
		if _, seen := items[k]; !seen {
			order = append(order, k)
		}
		items[k] += l.Items
	}
	for _, k := range order {
		ch <- prometheus.MustNewConstMetric(itemsDesc, prometheus.GaugeValue, float64(items[k]), k.title, k.typ)
	}
}
