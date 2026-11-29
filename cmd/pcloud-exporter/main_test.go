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

const testToken = "fake-access-token"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"PCLOUD_ACCESS_TOKEN": testToken}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{
		accessToken:     testToken,
		apiURL:          "https://api.pcloud.com",
		listenAddress:   ":10064",
		refreshInterval: time.Minute,
	}
	if cfg != want {
		t.Errorf("loadConfig() = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{
		"PCLOUD_ACCESS_TOKEN":            testToken,
		"PCLOUD_API_URL":                 "https://eapi.pcloud.com",
		"PCLOUD_EXPORTER_LISTEN_ADDRESS": "127.0.0.1:9999",
		"PCLOUD_REFRESH_INTERVAL":        "5m",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{
		accessToken:     testToken,
		apiURL:          "https://eapi.pcloud.com",
		listenAddress:   "127.0.0.1:9999",
		refreshInterval: 5 * time.Minute,
	}
	if cfg != want {
		t.Errorf("loadConfig() = %+v, want %+v", cfg, want)
	}
}

func TestLoadConfigTrimsTheToken(t *testing.T) {
	cfg, err := loadConfig(env(map[string]string{"PCLOUD_ACCESS_TOKEN": " " + testToken + "\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.accessToken != testToken {
		t.Errorf("accessToken = %q, want %q", cfg.accessToken, testToken)
	}
	if _, err := loadConfig(env(map[string]string{"PCLOUD_ACCESS_TOKEN": " \n"})); err == nil {
		t.Error("a token of only whitespace was accepted")
	}
}

func TestRunRefusesBadConfiguration(t *testing.T) {
	tests := []struct {
		name   string
		env    map[string]string
		want   string
		secret string // a part of the input the log must not hold
	}{
		{name: "no token", env: map[string]string{}, want: "PCLOUD_ACCESS_TOKEN is not set"},
		{name: "bad interval", env: map[string]string{"PCLOUD_ACCESS_TOKEN": testToken, "PCLOUD_REFRESH_INTERVAL": "60"}, want: "PCLOUD_REFRESH_INTERVAL"},
		{name: "zero interval", env: map[string]string{"PCLOUD_ACCESS_TOKEN": testToken, "PCLOUD_REFRESH_INTERVAL": "0s"}, want: "must be positive"},
		{name: "plain http", env: map[string]string{"PCLOUD_ACCESS_TOKEN": testToken, "PCLOUD_API_URL": "http://api.pcloud.com"}, want: "must use https"},
		{name: "URL with a path", env: map[string]string{"PCLOUD_ACCESS_TOKEN": testToken, "PCLOUD_API_URL": "https://api.pcloud.com/userinfo"}, want: "scheme and host only"},
		{name: "URL with a password", env: map[string]string{"PCLOUD_ACCESS_TOKEN": testToken, "PCLOUD_API_URL": "https://user:secret-password@api.pcloud.com"}, want: "no user", secret: "secret-password"},
		{name: "URL with a token in its query", env: map[string]string{"PCLOUD_ACCESS_TOKEN": testToken, "PCLOUD_API_URL": "https://api.pcloud.com/?access_token=secret-token"}, want: "no user, path, query", secret: "secret-token"},
		{name: "unparsable URL with a password", env: map[string]string{"PCLOUD_ACCESS_TOKEN": testToken, "PCLOUD_API_URL": "https://user:secret-password@api.pcloud.com:port"}, want: "not a valid URL", secret: "secret-password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			code := run(context.Background(), env(tt.env), &logs, nil)
			if code != 2 {
				t.Errorf("run() = %d, want 2", code)
			}
			if !strings.Contains(logs.String(), tt.want) {
				t.Errorf("log lacks %q:\n%s", tt.want, logs.String())
			}
			if strings.Contains(logs.String(), testToken) {
				t.Errorf("log holds the access token:\n%s", logs.String())
			}
			if tt.secret != "" && strings.Contains(logs.String(), tt.secret) {
				t.Errorf("log holds %q from PCLOUD_API_URL:\n%s", tt.secret, logs.String())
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

func TestRunServesPCloudUsage(t *testing.T) {
	fixtureBody, err := os.ReadFile("../../internal/pcloud/testdata/userinfo_ok.json")
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fixtureBody)
	}))
	t.Cleanup(api.Close)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var logs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, env(map[string]string{
			"PCLOUD_ACCESS_TOKEN": testToken,
			"PCLOUD_API_URL":      api.URL,
		}), &logs, ln)
	}()

	resp, err := http.Get("http://" + ln.Addr().String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	for _, want := range []string{
		"pcloud_up 1\n",
		"pcloud_quota_bytes 2.199023255552e+12\n",
		"pcloud_used_bytes 1.234567890123e+12\n",
		"pcloud_scrape_duration_seconds ",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("/metrics lacks %q", want)
		}
	}
	if strings.Contains(string(body), testToken) {
		t.Error("/metrics holds the access token")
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
		t.Errorf("log holds the access token:\n%s", logs.String())
	}
}
