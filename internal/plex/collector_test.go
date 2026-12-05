package plex

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// plexMetrics is what the fixtures in testdata/ give, computed from
// sessions.json: kbps times 1000/8 for bandwidth.
const plexMetrics = `
# HELP plex_library_items Top-level items in a library section, such as its movies, shows or artists.
# TYPE plex_library_items gauge
plex_library_items{section="Movies",type="movie"} 1234
plex_library_items{section="Music",type="artist"} 57
plex_library_items{section="TV Shows",type="show"} 210
# HELP plex_server_info Plex Media Server's version, as a label on a constant 1.
# TYPE plex_server_info gauge
plex_server_info{version="1.40.2.8395-c67dce28e"} 1
# HELP plex_sessions Playback sessions, by how the media reaches the player and the player's state.
# TYPE plex_sessions gauge
plex_sessions{kind="directplay",state="buffering"} 0
plex_sessions{kind="directplay",state="other"} 0
plex_sessions{kind="directplay",state="paused"} 0
plex_sessions{kind="directplay",state="playing"} 2
plex_sessions{kind="directstream",state="buffering"} 0
plex_sessions{kind="directstream",state="other"} 0
plex_sessions{kind="directstream",state="paused"} 1
plex_sessions{kind="directstream",state="playing"} 0
plex_sessions{kind="transcode",state="buffering"} 1
plex_sessions{kind="transcode",state="other"} 0
plex_sessions{kind="transcode",state="paused"} 0
plex_sessions{kind="transcode",state="playing"} 1
plex_sessions{kind="unknown",state="buffering"} 0
plex_sessions{kind="unknown",state="other"} 1
plex_sessions{kind="unknown",state="paused"} 0
plex_sessions{kind="unknown",state="playing"} 0
# HELP plex_sessions_bandwidth_bytes_per_second Bandwidth the playback sessions use, in bytes per second, by where the player is.
# TYPE plex_sessions_bandwidth_bytes_per_second gauge
plex_sessions_bandwidth_bytes_per_second{location="lan"} 1.1915e+06
plex_sessions_bandwidth_bytes_per_second{location="unknown"} 0
plex_sessions_bandwidth_bytes_per_second{location="wan"} 1.375e+06
# HELP plex_up Whether the last refresh from Plex Media Server succeeded.
# TYPE plex_up gauge
plex_up 1
` + sentHeader + `
plex_sent_bytes_total{location="lan"} 0
plex_sent_bytes_total{location="unknown"} 0
plex_sent_bytes_total{location="wan"} 0
`

const sentHeader = `
# HELP plex_sent_bytes_total Bytes Plex Media Server sent over the local network or remotely, from its bandwidth statistics.
# TYPE plex_sent_bytes_total counter`

// sentMetrics is plex_sent_bytes_total with these values.
func sentMetrics(lan, wan, unknown uint64) string {
	return fmt.Sprintf(sentHeader+`
plex_sent_bytes_total{location="lan"} %d
plex_sent_bytes_total{location="unknown"} %d
plex_sent_bytes_total{location="wan"} %d
`, lan, unknown, wan)
}

const downMetric = `
# HELP plex_up Whether the last refresh from Plex Media Server succeeded.
# TYPE plex_up gauge
plex_up 0
`

var plexNames = []string{"plex_up", "plex_server_info", "plex_sessions",
	"plex_sessions_bandwidth_bytes_per_second", "plex_library_items", "plex_sent_bytes_total"}

// testCollector returns a collector on plexURL whose clock stands still until
// the test moves *now.
func testCollector(t *testing.T, plexURL string, logOut io.Writer) (*Collector, *time.Time) {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := NewCollector(newTestClient(t, plexURL, time.Second), time.Minute, time.Second,
		slog.New(slog.NewTextHandler(logOut, nil)))
	c.now = func() time.Time { return now }
	return c, &now
}

func assertDown(t *testing.T, c *Collector) {
	t.Helper()
	if err := testutil.CollectAndCompare(c, strings.NewReader(downMetric), "plex_up"); err != nil {
		t.Error(err)
	}
	for _, name := range plexNames[1:] {
		if n := testutil.CollectAndCount(c, name); n != 0 {
			t.Errorf("%s reported %d times after a failed refresh, want 0", name, n)
		}
	}
	if n := testutil.CollectAndCount(c, "plex_scrape_duration_seconds"); n != 1 {
		t.Errorf("plex_scrape_duration_seconds reported %d times, want 1", n)
	}
}

func TestCollectorReportsPlex(t *testing.T) {
	s := newStub(t, okAnswers(t))
	c, _ := testCollector(t, s.URL, io.Discard)

	if err := testutil.CollectAndCompare(c, strings.NewReader(plexMetrics), plexNames...); err != nil {
		t.Error(err)
	}
	if n := testutil.CollectAndCount(c, "plex_scrape_duration_seconds"); n != 1 {
		t.Errorf("plex_scrape_duration_seconds reported %d times, want 1", n)
	}
	problems, err := testutil.CollectAndLint(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("lint: %s: %s", p.Metric, p.Text)
	}
}

func TestCollectorReportsZeroSessionsAsZeros(t *testing.T) {
	a := okAnswers(t)
	a["/status/sessions"] = answer{body: fixture(t, "sessions_none.json")}
	s := newStub(t, a)
	c, _ := testCollector(t, s.URL, io.Discard)

	if n := testutil.CollectAndCount(c, "plex_sessions"); n != 16 {
		t.Errorf("plex_sessions reported %d series, want 16, one per kind and state", n)
	}
	if n := testutil.CollectAndCount(c, "plex_sessions_bandwidth_bytes_per_second"); n != 3 {
		t.Errorf("plex_sessions_bandwidth_bytes_per_second reported %d series, want 3", n)
	}
	if v := sumOf(t, c, "plex_sessions"); v != 0 {
		t.Errorf("plex_sessions adds up to %v with no sessions, want 0", v)
	}
}

// sumOf adds up every series of the gauge name that c reports.
func sumOf(t *testing.T, c prometheus.Collector, name string) float64 {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var total float64
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			total += m.GetGauge().GetValue()
		}
	}
	return total
}

func TestCollectorAddsUpSectionsThatShareATitle(t *testing.T) {
	a := okAnswers(t)
	a["/library/sections/all"] = answer{body: []byte(`{"MediaContainer": {"Directory": [
		{"key": "1", "title": "Movies", "type": "movie"},
		{"key": "2", "title": "Movies", "type": "movie"}]}}`)}
	s := newStub(t, a)
	c, _ := testCollector(t, s.URL, io.Discard)

	want := `
# HELP plex_library_items Top-level items in a library section, such as its movies, shows or artists.
# TYPE plex_library_items gauge
plex_library_items{section="Movies",type="movie"} 1444
`
	if err := testutil.CollectAndCompare(c, strings.NewReader(want), "plex_library_items"); err != nil {
		t.Error(err)
	}
}

func TestCollectorReportsDownWithNothingElseOnFailure(t *testing.T) {
	for _, tt := range failures(t) {
		t.Run(tt.name, func(t *testing.T) {
			a := okAnswers(t)
			a[tt.path] = tt.a
			s := newStub(t, a)
			c, _ := testCollector(t, s.URL, io.Discard)
			assertDown(t, c)
		})
	}
	t.Run("unreachable", func(t *testing.T) {
		c, _ := testCollector(t, closedURL(t), io.Discard)
		assertDown(t, c)
	})
}

func TestCollectorKeepsAFailureForTheInterval(t *testing.T) {
	a := okAnswers(t)
	a["/status/sessions"] = answer{status: 401}
	s := newStub(t, a)
	c, now := testCollector(t, s.URL, io.Discard)

	assertDown(t, c)
	*now = now.Add(30 * time.Second)
	assertDown(t, c)
	if n := s.calls(); n != 2 {
		t.Fatalf("scrapes inside one interval after a failed refresh made %d requests, want the first refresh's 2", n)
	}

	s.set("/status/sessions", answer{body: fixture(t, "sessions.json")})
	*now = now.Add(30 * time.Second)
	if err := testutil.CollectAndCompare(c, strings.NewReader(plexMetrics), plexNames...); err != nil {
		t.Errorf("after the interval, Plex answering again: %v", err)
	}
}

// slowFetcher stands in for a refresh that takes took, moving the
// collector's clock forward by that much.
type slowFetcher struct {
	now   *time.Time
	took  time.Duration
	calls int
}

func (f *slowFetcher) Snapshot(context.Context) (Snapshot, error) {
	f.calls++
	*f.now = f.now.Add(f.took)
	return Snapshot{Version: "1"}, nil
}

func TestScrapesOneIntervalApartEachRefresh(t *testing.T) {
	const interval = time.Minute
	tests := []struct {
		name    string
		offsets []time.Duration
		want    int
	}{
		{name: "exactly one interval apart", want: 5,
			offsets: []time.Duration{0, 60 * time.Second, 120 * time.Second, 180 * time.Second, 240 * time.Second}},
		{name: "a second early each time", want: 5,
			offsets: []time.Duration{0, 59 * time.Second, 118 * time.Second, 177 * time.Second, 236 * time.Second}},
		{name: "half an interval apart", want: 3,
			offsets: []time.Duration{0, 30 * time.Second, 60 * time.Second, 90 * time.Second, 120 * time.Second}},
		{name: "two servers 5s out of step", want: 3,
			offsets: []time.Duration{0, 5 * time.Second, 60 * time.Second, 65 * time.Second, 120 * time.Second, 125 * time.Second}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			now := start
			f := &slowFetcher{now: &now, took: 3 * time.Second}
			c := NewCollector(f, interval, time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
			c.now = func() time.Time { return now }
			for _, o := range tt.offsets {
				now = start.Add(o)
				testutil.CollectAndCount(c)
			}
			if f.calls != tt.want {
				t.Errorf("scrapes at %v, each refresh taking 3s, made %d refreshes, want %d", tt.offsets, f.calls, tt.want)
			}
		})
	}
}

func TestFailureLogNamesTheCauseAndNeverTheToken(t *testing.T) {
	var logs bytes.Buffer
	a := okAnswers(t)
	a["/"] = answer{status: 401}
	s := newStub(t, a)
	c, _ := testCollector(t, s.URL, &logs)
	testutil.CollectAndCount(c)
	testutil.CollectAndCount(c)

	c2, _ := testCollector(t, closedURL(t), &logs)
	testutil.CollectAndCount(c2)

	out := logs.String()
	if !strings.Contains(out, "GET / answered HTTP 401") {
		t.Errorf("log lacks the failed call and its status:\n%s", out)
	}
	if strings.Count(out, "plex refresh failed") != 2 {
		t.Errorf("want one log line per failed refresh, got:\n%s", out)
	}
	if strings.Contains(out, testToken) {
		t.Errorf("log holds the token:\n%s", out)
	}
}

// bandwidthCalls counts the requests s got for the bandwidth statistics.
func bandwidthCalls(s *stub) int {
	n := 0
	for _, r := range s.recorded() {
		if r.URL.Path == "/statistics/bandwidth" {
			n++
		}
	}
	return n
}

func TestCollectorCountsEachSecondOnce(t *testing.T) {
	s := newStub(t, okAnswers(t))
	c, now := testCollector(t, s.URL, io.Discard)
	start := *now
	steps := []struct {
		at    time.Duration
		later bool // whether Plex answers statistics_bandwidth_later.json
		want  string
		calls int
	}{
		// The first answer only sets the mark.
		{at: 0, want: sentMetrics(0, 0, 0), calls: 1},
		// A minute later: the seconds after the mark, except the newest, which
		// is held back.
		{at: 60 * time.Second, later: true, want: sentMetrics(397+65536, 1048576+28, 0), calls: 2},
		// A scrape that shares that refresh adds nothing.
		{at: 90 * time.Second, later: true, want: sentMetrics(397+65536, 1048576+28, 0), calls: 2},
		// The held-back second is still the newest with the same bytes.
		{at: 120 * time.Second, later: true, want: sentMetrics(397+65536, 1048576+28+524288, 0), calls: 3},
		// Nothing newer: nothing added, however often Plex is asked.
		{at: 180 * time.Second, later: true, want: sentMetrics(397+65536, 1048576+28+524288, 0), calls: 4},
		{at: 240 * time.Second, later: true, want: sentMetrics(397+65536, 1048576+28+524288, 0), calls: 5},
	}
	for _, st := range steps {
		if st.later {
			s.set("/statistics/bandwidth", answer{body: fixture(t, "statistics_bandwidth_later.json")})
		}
		*now = start.Add(st.at)
		if err := testutil.CollectAndCompare(c, strings.NewReader(st.want), "plex_sent_bytes_total"); err != nil {
			t.Errorf("scrape at %s: %v", st.at, err)
		}
		if n := bandwidthCalls(s); n != st.calls {
			t.Errorf("scrape at %s: %d bandwidth requests so far, want %d", st.at, n, st.calls)
		}
	}
}

func TestSentTally(t *testing.T) {
	row := func(at int64, location string, bytes uint64) Bandwidth {
		return Bandwidth{At: at, Location: location, Bytes: bytes}
	}
	tests := []struct {
		name    string
		answers [][]Bandwidth
		want    [3]uint64 // lan, wan, unknown
	}{
		{name: "the first answer is not counted",
			answers: [][]Bandwidth{{row(10, "lan", 5), row(11, "wan", 7)}}},
		{name: "answers with nothing newer add nothing",
			answers: [][]Bandwidth{
				{row(10, "lan", 5), row(11, "wan", 7)},
				{row(10, "lan", 5), row(11, "wan", 7)},
				{row(10, "lan", 5), row(11, "wan", 7)},
				{row(11, "wan", 7)},
			}},
		{name: "the newest second waits for a newer one, and counts at its later bytes",
			answers: [][]Bandwidth{
				{row(10, "lan", 5)},
				{row(10, "lan", 5), row(11, "wan", 100), row(12, "lan", 5)},
				{row(11, "wan", 100), row(12, "lan", 50), row(13, "unknown", 1)},
			},
			want: [3]uint64{50, 100, 0}},
		{name: "the newest second counts once unchanged on the next answer",
			answers: [][]Bandwidth{
				{row(10, "lan", 5)},
				{row(10, "lan", 5), row(11, "wan", 7)},
				{row(10, "lan", 5), row(11, "wan", 7)},
				{row(10, "lan", 5), row(11, "wan", 7)},
			},
			want: [3]uint64{0, 7, 0}},
		{name: "a held second that grows waits until it stops",
			answers: [][]Bandwidth{
				{row(10, "lan", 5)},
				{row(11, "wan", 7)},
				{row(11, "wan", 9)},
				{row(11, "wan", 9)},
				{row(11, "wan", 9)},
			},
			want: [3]uint64{0, 9, 0}},
		{name: "a held second's bytes are compared by location",
			answers: [][]Bandwidth{
				{row(10, "lan", 5)},
				{row(11, "wan", 7), row(11, "lan", 3)},
				{row(11, "wan", 3), row(11, "lan", 7)},
				{row(11, "wan", 3), row(11, "lan", 7)},
			},
			want: [3]uint64{7, 3, 0}},
		{name: "after an empty first answer every row is new",
			answers: [][]Bandwidth{
				{},
				{row(5, "lan", 3), row(6, "wan", 4)},
				{row(5, "lan", 3), row(6, "wan", 4)},
			},
			want: [3]uint64{3, 4, 0}},
		{name: "rows at or before the mark are never counted again",
			answers: [][]Bandwidth{
				{row(100, "wan", 1)},
				{row(100, "wan", 1), row(101, "wan", 1), row(102, "wan", 1)},
				{row(90, "wan", 1000), row(101, "wan", 1), row(102, "wan", 1), row(103, "wan", 1)},
			},
			want: [3]uint64{0, 2, 0}},
		{name: "an answer with no rows changes nothing",
			answers: [][]Bandwidth{
				{row(10, "lan", 1)},
				{row(11, "wan", 5), row(12, "wan", 5)},
				{},
				{row(11, "wan", 5), row(12, "wan", 5)},
			},
			want: [3]uint64{0, 10, 0}},
		{name: "rows come in any order",
			answers: [][]Bandwidth{
				{row(10, "lan", 1)},
				{row(13, "wan", 9), row(11, "lan", 2), row(12, "unknown", 4)},
			},
			want: [3]uint64{2, 0, 4}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tally sentTally
			for _, a := range tt.answers {
				tally.add(a)
			}
			if tally.total != tt.want {
				t.Errorf("totals (lan, wan, unknown) = %v, want %v", tally.total, tt.want)
			}
		})
	}
}

func TestCollectorReportsTheRestWhenBandwidthFails(t *testing.T) {
	for _, tt := range bandwidthFailures() {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			a := okAnswers(t)
			a["/statistics/bandwidth"] = tt.a
			s := newStub(t, a)
			c, now := testCollector(t, s.URL, &logs)

			for _, at := range []time.Duration{0, 30 * time.Second} {
				*now = now.Add(at)
				// Every other metric is as when the call works.
				if err := testutil.CollectAndCompare(c, strings.NewReader(plexMetrics), plexNames[:5]...); err != nil {
					t.Error(err)
				}
				if n := testutil.CollectAndCount(c, "plex_sent_bytes_total"); n != 0 {
					t.Errorf("plex_sent_bytes_total reported %d times, want 0", n)
				}
			}
			out := logs.String()
			if strings.Count(out, "plex bandwidth statistics failed") != 1 || !strings.Contains(out, "GET /statistics/bandwidth") {
				t.Errorf("want one log line naming the failed call, got:\n%s", out)
			}
			if strings.Contains(out, "plex refresh failed") || strings.Contains(out, testToken) {
				t.Errorf("log reports a failed refresh or holds the token:\n%s", out)
			}
		})
	}
}

func TestCollectorKeepsBytesSentAcrossABandwidthFailure(t *testing.T) {
	s := newStub(t, okAnswers(t))
	c, now := testCollector(t, s.URL, io.Discard)
	start := *now

	if err := testutil.CollectAndCompare(c, strings.NewReader(sentMetrics(0, 0, 0)), "plex_sent_bytes_total"); err != nil {
		t.Error(err)
	}
	s.set("/statistics/bandwidth", answer{status: http.StatusNotFound})
	*now = start.Add(time.Minute)
	if n := testutil.CollectAndCount(c, "plex_sent_bytes_total"); n != 0 {
		t.Errorf("plex_sent_bytes_total reported %d times while its call fails, want 0", n)
	}
	s.set("/statistics/bandwidth", answer{body: fixture(t, "statistics_bandwidth_later.json")})
	*now = start.Add(2 * time.Minute)
	want := sentMetrics(397+65536, 1048576+28, 0)
	if err := testutil.CollectAndCompare(c, strings.NewReader(want), "plex_sent_bytes_total"); err != nil {
		t.Errorf("after the failure: %v", err)
	}
}
