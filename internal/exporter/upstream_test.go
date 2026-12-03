package exporter

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUpstreamURL(t *testing.T) {
	ok := map[string]string{
		"https://api.example.com":        "https://api.example.com",
		"https://api.example.com/":       "https://api.example.com",
		"https://plex.example.com:32400": "https://plex.example.com:32400",
		"http://127.0.0.1:8080":          "http://127.0.0.1:8080",
		"http://localhost:8080":          "http://localhost:8080",
		"http://[::1]:8080":              "http://[::1]:8080",
	}
	for raw, want := range ok {
		u, err := UpstreamURL(raw, "API URL", "https://api.example.com")
		if err != nil {
			t.Errorf("UpstreamURL(%q) = %v, want no error", raw, err)
			continue
		}
		if u.String() != want {
			t.Errorf("UpstreamURL(%q) = %q, want %q", raw, u, want)
		}
	}

	bad := map[string]string{
		"":                                         "scheme and host only",
		"api.example.com":                          "scheme and host only",
		"http://api.example.com":                   "must use https",
		"http://10.0.0.1":                          "must use https",
		"http://localhost.example.com":             "must use https",
		"ftp://api.example.com":                    "must be https",
		"https://api.example.com/userinfo":         "scheme and host only",
		"https://api.example.com?token=s3cr3t":     "no user, path, query",
		"https://user:s3cr3t@api.example.com":      "no user",
		"https://api.example.com/#top":             "scheme and host only",
		"https://user:s3cr3t@api.example.com:port": "not a valid URL",
	}
	for raw, want := range bad {
		_, err := UpstreamURL(raw, "API URL", "https://api.example.com")
		if err == nil {
			t.Errorf("UpstreamURL(%q) returned no error", raw)
			continue
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("UpstreamURL(%q) = %q, want it to say %q", raw, err, want)
		}
		if strings.Contains(err.Error(), "s3cr3t") {
			t.Errorf("UpstreamURL(%q) = %q, which quotes the secret", raw, err)
		}
	}
}

func TestNoRedirects(t *testing.T) {
	elsewhere := 0
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere++ }))
	t.Cleanup(target.Close)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(s.Close)

	orig := &http.Client{}
	resp, err := NoRedirects(orig).Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || elsewhere != 0 {
		t.Errorf("got HTTP %d with %d requests to the redirect's target, want 302 and 0", resp.StatusCode, elsewhere)
	}
	if orig.CheckRedirect != nil {
		t.Error("NoRedirects changed the client it was given")
	}
}
