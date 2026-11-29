package pcloud

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

const usageMetrics = `
# HELP pcloud_quota_bytes Storage quota of the pCloud account, in bytes.
# TYPE pcloud_quota_bytes gauge
pcloud_quota_bytes 2.199023255552e+12
# HELP pcloud_up Whether the last pCloud API call succeeded.
# TYPE pcloud_up gauge
pcloud_up 1
# HELP pcloud_used_bytes Storage used by the pCloud account, in bytes.
# TYPE pcloud_used_bytes gauge
pcloud_used_bytes 1.234567890123e+12
`

const downMetric = `
# HELP pcloud_up Whether the last pCloud API call succeeded.
# TYPE pcloud_up gauge
pcloud_up 0
`

// testCollector returns a collector on apiURL whose clock stands still until
// the test moves *now.
func testCollector(t *testing.T, apiURL string, logOut io.Writer) (*Collector, *time.Time) {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := NewCollector(newTestClient(t, apiURL, time.Second), time.Minute, time.Second,
		slog.New(slog.NewTextHandler(logOut, nil)))
	c.now = func() time.Time { return now }
	return c, &now
}

func assertDown(t *testing.T, c *Collector) {
	t.Helper()
	if err := testutil.CollectAndCompare(c, strings.NewReader(downMetric), "pcloud_up"); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"pcloud_quota_bytes", "pcloud_used_bytes"} {
		if n := testutil.CollectAndCount(c, name); n != 0 {
			t.Errorf("%s reported %d times after a failed call, want 0", name, n)
		}
	}
	if n := testutil.CollectAndCount(c, "pcloud_scrape_duration_seconds"); n != 1 {
		t.Errorf("pcloud_scrape_duration_seconds reported %d times, want 1", n)
	}
}

func TestCollectorReportsUsage(t *testing.T) {
	s := newStub(t, fixture(t, "userinfo_ok.json"))
	c, _ := testCollector(t, s.URL, io.Discard)

	if err := testutil.CollectAndCompare(c, strings.NewReader(usageMetrics),
		"pcloud_up", "pcloud_quota_bytes", "pcloud_used_bytes"); err != nil {
		t.Error(err)
	}
	if n := testutil.CollectAndCount(c, "pcloud_scrape_duration_seconds"); n != 1 {
		t.Errorf("pcloud_scrape_duration_seconds reported %d times, want 1", n)
	}
	problems, err := testutil.CollectAndLint(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("lint: %s: %s", p.Metric, p.Text)
	}
}

func TestCollectorReportsDownWithoutUsageOnFailure(t *testing.T) {
	tests := []struct {
		name   string
		body   []byte
		status int
	}{
		{name: "login failed", body: fixture(t, "userinfo_login_failed.json")},
		{name: "rate limited", body: fixture(t, "userinfo_rate_limited.json")},
		{name: "HTTP 500", body: []byte("{}"), status: http.StatusInternalServerError},
		{name: "truncated JSON", body: []byte(`{"result": 0, "quota": 21990`)},
		{name: "no quota", body: []byte(`{"result": 0, "usedquota": 1}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStub(t, tt.body)
			if tt.status != 0 {
				s.status = tt.status
			}
			c, _ := testCollector(t, s.URL, io.Discard)
			assertDown(t, c)
		})
	}
}

func TestCollectorReportsDownWhenPCloudIsUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedURL := "http://" + ln.Addr().String()
	_ = ln.Close()

	c, _ := testCollector(t, closedURL, io.Discard)
	assertDown(t, c)
}

func TestCollectorCallsAtMostOncePerInterval(t *testing.T) {
	s := newStub(t, fixture(t, "userinfo_ok.json"))
	c, now := testCollector(t, s.URL, io.Discard)

	testutil.CollectAndCount(c)
	testutil.CollectAndCount(c)
	*now = now.Add(53 * time.Second)
	testutil.CollectAndCount(c)
	if n := s.calls(); n != 1 {
		t.Fatalf("three scrapes within 53s of a call, on a 60s interval, made %d calls, want 1", n)
	}
	*now = now.Add(time.Second)
	testutil.CollectAndCount(c)
	if n := s.calls(); n != 2 {
		t.Errorf("a scrape 54s after the call, nine tenths of the interval, made %d calls in total, want 2", n)
	}
}

// slowFetcher stands in for a pCloud call that takes took, moving the
// collector's clock forward by that much.
type slowFetcher struct {
	now   *time.Time
	took  time.Duration
	calls int
}

func (f *slowFetcher) UserInfo(context.Context) (UserInfo, error) {
	f.calls++
	*f.now = f.now.Add(f.took)
	return UserInfo{QuotaBytes: 2, UsedBytes: 1}, nil
}

// scrapeAt scrapes c once at each offset from a fixed start and returns how
// many calls reached pCloud, each call taking took.
func scrapeAt(t *testing.T, interval, took time.Duration, offsets ...time.Duration) int {
	t.Helper()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := start
	f := &slowFetcher{now: &now, took: took}
	c := NewCollector(f, interval, time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	c.now = func() time.Time { return now }
	for _, o := range offsets {
		now = start.Add(o)
		testutil.CollectAndCount(c)
	}
	return f.calls
}

func TestScrapesOneIntervalApartEachCallPCloud(t *testing.T) {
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
		{name: "two servers 57s out of step", want: 3,
			offsets: []time.Duration{0, 57 * time.Second, 60 * time.Second, 117 * time.Second, 120 * time.Second}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := scrapeAt(t, interval, 3*time.Second, tt.offsets...); got != tt.want {
				t.Errorf("scrapes at %v, each call taking 3s, made %d calls, want %d", tt.offsets, got, tt.want)
			}
		})
	}
}

func TestCollectorKeepsAFailureForTheInterval(t *testing.T) {
	s := newStub(t, fixture(t, "userinfo_login_failed.json"))
	c, now := testCollector(t, s.URL, io.Discard)

	assertDown(t, c)
	*now = now.Add(30 * time.Second)
	assertDown(t, c)
	if n := s.calls(); n != 1 {
		t.Fatalf("scrapes inside one interval after a failure made %d calls, want 1", n)
	}

	s.mu.Lock()
	s.body = fixture(t, "userinfo_ok.json")
	s.mu.Unlock()
	*now = now.Add(30 * time.Second)
	if err := testutil.CollectAndCompare(c, strings.NewReader(usageMetrics),
		"pcloud_up", "pcloud_quota_bytes", "pcloud_used_bytes"); err != nil {
		t.Errorf("after the interval, pCloud answering again: %v", err)
	}
}

func TestConcurrentScrapesShareOneCall(t *testing.T) {
	arrived := make(chan struct{}, 16)
	release := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		arrived <- struct{}{}
		<-release
		_, _ = w.Write(fixture(t, "userinfo_ok.json"))
	}))
	t.Cleanup(s.Close)
	c, _ := testCollector(t, s.URL, io.Discard)

	const scrapes = 5
	var wg sync.WaitGroup
	for range scrapes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			testutil.CollectAndCount(c)
		}()
	}
	<-arrived
	// Give the other scrapes time to reach pCloud too, if anything let them.
	time.Sleep(200 * time.Millisecond)
	close(release)
	wg.Wait()

	if calls != 1 {
		t.Errorf("%d concurrent scrapes made %d calls, want 1", scrapes, calls)
	}
}

func TestFailureLogNamesTheResultAndNeverTheToken(t *testing.T) {
	var logs bytes.Buffer
	s := newStub(t, fixture(t, "userinfo_login_failed.json"))
	c, _ := testCollector(t, s.URL, &logs)
	testutil.CollectAndCount(c)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedURL := "http://" + ln.Addr().String()
	_ = ln.Close()
	c2, _ := testCollector(t, closedURL, &logs)
	testutil.CollectAndCount(c2)

	out := logs.String()
	if !strings.Contains(out, "result=2000") || !strings.Contains(out, "Log in failed.") {
		t.Errorf("log lacks pCloud's result and message:\n%s", out)
	}
	if strings.Count(out, "pcloud userinfo failed") != 2 {
		t.Errorf("want one log line per failed call, got:\n%s", out)
	}
	if strings.Contains(out, testToken) {
		t.Errorf("log holds the access token:\n%s", out)
	}
}
