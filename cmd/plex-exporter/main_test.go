package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "fake-plex-token"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"PLEX_TOKEN": testToken}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{
		token:           testToken,
		plexURL:         "http://127.0.0.1:32400",
		listenAddress:   ":10065",
		refreshInterval: time.Minute,
	}
	if cfg != want {
		t.Errorf("loadConfig() = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"PLEX_TOKEN":                   testToken,
		"PLEX_URL":                     "https://10.0.0.5:32400",
		"PLEX_TLS_SERVER_NAME":         "abc.0123456789abcdef.plex.direct",
		"PLEX_EXPORTER_LISTEN_ADDRESS": "127.0.0.1:9999",
		"PLEX_REFRESH_INTERVAL":        "2m",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{
		token:           testToken,
		plexURL:         "https://10.0.0.5:32400",
		tlsServerName:   "abc.0123456789abcdef.plex.direct",
		listenAddress:   "127.0.0.1:9999",
		refreshInterval: 2 * time.Minute,
	}
	if cfg != want {
		t.Errorf("loadConfig() = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigTrimsTheToken(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"PLEX_TOKEN": " " + testToken + "\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.token != testToken {
		t.Errorf("token = %q, want %q", cfg.token, testToken)
	}
}

func TestRunRefusesBadConfiguration(t *testing.T) {
	withToken := func(m map[string]string) map[string]string {
		m["PLEX_TOKEN"] = testToken
		return m
	}
	tests := []struct {
		name   string
		env    map[string]string
		want   string
		secret string
	}{
		{name: "no token", env: map[string]string{}, want: "PLEX_TOKEN is not set"},
		{name: "blank token", env: map[string]string{"PLEX_TOKEN": " \n"}, want: "PLEX_TOKEN is not set"},
		{name: "bad interval", env: withToken(map[string]string{"PLEX_REFRESH_INTERVAL": "60"}), want: "PLEX_REFRESH_INTERVAL"},
		{name: "zero interval", env: withToken(map[string]string{"PLEX_REFRESH_INTERVAL": "0s"}), want: "must be positive"},
		{name: "plain http off loopback", env: withToken(map[string]string{"PLEX_URL": "http://plex.example.com:32400"}), want: "must use https"},
		{name: "URL with a path", env: withToken(map[string]string{"PLEX_URL": "https://plex.example.com/library"}), want: "scheme and host only"},
		{name: "URL with a password", env: withToken(map[string]string{"PLEX_URL": "https://user:secret-password@plex.example.com"}), want: "no user", secret: "secret-password"},
		{name: "URL with a token in its query", env: withToken(map[string]string{"PLEX_URL": "https://plex.example.com/?X-Plex-Token=secret-token"}), want: "no user, path, query", secret: "secret-token"},
		{name: "unparsable URL with a password", env: withToken(map[string]string{"PLEX_URL": "https://user:secret-password@plex.example.com:port"}), want: "not a valid URL", secret: "secret-password"},
		{name: "TLS server name on http", env: withToken(map[string]string{"PLEX_TLS_SERVER_NAME": "abc.0123456789abcdef.plex.direct"}), want: "needs an https"},
		{name: "TLS server name with a scheme", env: withToken(map[string]string{"PLEX_URL": "https://10.0.0.5:32400", "PLEX_TLS_SERVER_NAME": "https://abc.plex.direct"}), want: "host name only"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			if code := run(context.Background(), env(tt.env), &logs, nil); code != 2 {
				t.Errorf("run() = %d, want 2", code)
			}
			if !strings.Contains(logs.String(), tt.want) {
				t.Errorf("log lacks %q:\n%s", tt.want, logs.String())
			}
			if strings.Contains(logs.String(), testToken) {
				t.Errorf("log holds the token:\n%s", logs.String())
			}
			if tt.secret != "" && strings.Contains(logs.String(), tt.secret) {
				t.Errorf("log holds %q from the URL:\n%s", tt.secret, logs.String())
			}
		})
	}
}

// syncBuffer lets the test read the log while run writes it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRunServesPlexMetrics(t *testing.T) {
	answers := map[string]string{
		"/":                       "root.json",
		"/status/sessions":        "sessions.json",
		"/library/sections/all":   "sections.json",
		"/library/sections/1/all": "section_1_all.json",
		"/library/sections/2/all": "section_2_all.json",
		"/library/sections/3/all": "section_3_all.json",
		"/statistics/bandwidth":   "statistics_bandwidth.json",
	}
	queries := map[string]string{"/statistics/bandwidth": "timespan=6"}
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, ok := answers[r.URL.Path]
		if !ok || r.URL.RawQuery != queries[r.URL.Path] || r.Header.Get("X-Plex-Token") != testToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := os.ReadFile("../../internal/plex/testdata/" + name)
		if err != nil {
			t.Error(err)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(plex.Close)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var logs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, env(map[string]string{
			"PLEX_TOKEN": testToken,
			"PLEX_URL":   plex.URL,
		}), &logs, ln)
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	for _, want := range []string{
		"plex_up 1\n",
		`plex_server_info{version="1.40.2.8395-c67dce28e"} 1` + "\n",
		`plex_sessions{kind="directplay",state="playing"} 2` + "\n",
		`plex_sessions_bandwidth_bytes_per_second{location="wan"} 1.375e+06` + "\n",
		`plex_library_items{section="Movies",type="movie"} 1234` + "\n",
		`plex_sent_bytes_total{location="wan"} 0` + "\n",
		"plex_scrape_duration_seconds ",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/metrics lacks %q", want)
		}
	}
	// The fixtures name an account, a server, viewers, titles, players and
	// devices; none of it may reach /metrics.
	for _, leak := range []string{testToken, "owner@example.com", "eng-1", "viewer-one", "viewer-two", "Example Movie",
		"192.0.2.10", "living-room", "phone-of-viewer-two", "device-four-identifier", "session-one"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("/metrics holds %q", leak)
		}
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("run() after cancel = %d, want 0; log:\n%s", code, logs.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run() still running 15s after its context ended")
	}
	if strings.Contains(logs.String(), testToken) {
		t.Errorf("log holds the token:\n%s", logs.String())
	}
}
