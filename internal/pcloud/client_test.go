package pcloud

import (
	"context"
	"errors"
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

// stub is a fake pCloud API. It answers /userinfo with body and status and
// records every request it gets.
type stub struct {
	*httptest.Server

	mu       sync.Mutex
	body     []byte
	status   int
	requests []recorded
}

type recorded struct {
	method      string
	path        string
	rawQuery    string
	contentType string
	token       string
}

func newStub(t *testing.T, body []byte) *stub {
	t.Helper()
	s := &stub{body: body, status: http.StatusOK}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("stub: parsing form: %v", err)
		}
		s.mu.Lock()
		s.requests = append(s.requests, recorded{
			method:      r.Method,
			path:        r.URL.Path,
			rawQuery:    r.URL.RawQuery,
			contentType: r.Header.Get("Content-Type"),
			token:       r.PostForm.Get("access_token"),
		})
		body, status := s.body, s.status
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *stub) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestClient(t *testing.T, apiURL string, timeout time.Duration) *Client {
	t.Helper()
	c, err := NewClient(apiURL, testToken, &http.Client{Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUserInfoReadsQuotaAndUsedAs64Bit(t *testing.T) {
	s := newStub(t, fixture(t, "userinfo_ok.json"))
	got, err := newTestClient(t, s.URL, time.Second).UserInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := UserInfo{QuotaBytes: 2199023255552, UsedBytes: 1234567890123}
	if got != want {
		t.Errorf("UserInfo() = %+v, want %+v", got, want)
	}
}

func TestUserInfoSendsTokenInPostBody(t *testing.T) {
	s := newStub(t, fixture(t, "userinfo_ok.json"))
	if _, err := newTestClient(t, s.URL, time.Second).UserInfo(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.requests) != 1 {
		t.Fatalf("stub got %d requests, want 1", len(s.requests))
	}
	r := s.requests[0]
	if r.method != http.MethodPost || r.path != "/userinfo" {
		t.Errorf("request = %s %s, want POST /userinfo", r.method, r.path)
	}
	if r.contentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q, want application/x-www-form-urlencoded", r.contentType)
	}
	if r.token != testToken {
		t.Errorf("access_token in body = %q, want %q", r.token, testToken)
	}
	if r.rawQuery != "" {
		t.Errorf("URL query = %q, want none: the token must stay out of the URL", r.rawQuery)
	}
}

func TestUserInfoFailures(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		status int
		want   string
		result int64 // the APIError's result, or 0 when it isn't one
	}{
		{name: "login failed", body: string(fixture(t, "userinfo_login_failed.json")), want: "Log in failed.", result: 2000},
		{name: "rate limited", body: string(fixture(t, "userinfo_rate_limited.json")), want: "Too many login tries", result: 4000},
		{name: "HTTP 500", body: "{}", status: http.StatusInternalServerError, want: "HTTP 500"},
		{name: "truncated JSON", body: `{"result": 0, "quota": 21990`, want: "not the expected JSON"},
		{name: "quota as a string", body: `{"result": 0, "quota": "2199023255552", "usedquota": 1}`, want: "not the expected JSON"},
		{name: "no result", body: `{"quota": 1, "usedquota": 1}`, want: "no result field"},
		{name: "no quota", body: `{"result": 0, "usedquota": 1}`, want: "lacks quota or usedquota"},
		{name: "no usedquota", body: `{"result": 0, "quota": 1}`, want: "lacks quota or usedquota"},
		{name: "negative quota", body: `{"result": 0, "quota": -1, "usedquota": 1}`, want: "negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStub(t, []byte(tt.body))
			if tt.status != 0 {
				s.status = tt.status
			}
			_, err := newTestClient(t, s.URL, time.Second).UserInfo(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("UserInfo() error = %v, want one containing %q", err, tt.want)
			}
			var apiErr *APIError
			if got := errors.As(err, &apiErr); got != (tt.result != 0) || (got && apiErr.Result != tt.result) {
				t.Errorf("error %v: APIError result = %v, want %d", err, apiErr, tt.result)
			}
		})
	}
}

func TestUserInfoFollowsNoRedirect(t *testing.T) {
	elsewhere := newStub(t, fixture(t, "userinfo_ok.json"))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/userinfo", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(s.Close)

	_, err := newTestClient(t, s.URL, time.Second).UserInfo(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Errorf("UserInfo() error = %v, want one naming HTTP 307", err)
	}
	if n := elsewhere.calls(); n != 0 {
		t.Errorf("the redirect target got %d requests, want 0", n)
	}
}

func TestUserInfoTimesOut(t *testing.T) {
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(release) })

	start := time.Now()
	_, err := newTestClient(t, s.URL, 100*time.Millisecond).UserInfo(context.Background())
	if err == nil {
		t.Fatal("UserInfo() against a server that never answers returned no error")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("UserInfo() took %s, want about the 100ms timeout", elapsed)
	}
}

func TestUserInfoErrorsNeverHoldTheToken(t *testing.T) {
	// A port nothing listens on: the dial fails, and the error names the URL.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedURL := "http://" + ln.Addr().String()
	_ = ln.Close()

	_, err = newTestClient(t, closedURL, time.Second).UserInfo(context.Background())
	if err == nil {
		t.Fatal("UserInfo() against a closed port returned no error")
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error %q holds the access token", err)
	}
}

func TestNewClientChecksTheURL(t *testing.T) {
	ok := []string{
		"https://api.pcloud.com",
		"https://eapi.pcloud.com/",
		"http://127.0.0.1:8080",
		"http://localhost:8080",
		"http://[::1]:8080",
	}
	for _, u := range ok {
		if _, err := NewClient(u, testToken, http.DefaultClient); err != nil {
			t.Errorf("NewClient(%q) = %v, want no error", u, err)
		}
	}
	bad := []string{
		"",
		"api.pcloud.com",
		"http://api.pcloud.com",
		"http://10.0.0.1",
		"ftp://api.pcloud.com",
		"https://api.pcloud.com/userinfo",
		"https://api.pcloud.com?x=1",
		"https://user:pass@api.pcloud.com",
		"https://api.pcloud.com/#top",
		"http://localhost.example.com",
	}
	for _, u := range bad {
		if _, err := NewClient(u, testToken, http.DefaultClient); err == nil {
			t.Errorf("NewClient(%q) returned no error", u)
		}
	}
	if _, err := NewClient("https://api.pcloud.com", "", http.DefaultClient); err == nil {
		t.Error("NewClient with an empty token returned no error")
	}
}
