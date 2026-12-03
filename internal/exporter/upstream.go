package exporter

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
)

// UpstreamURL checks an upstream's base URL and returns it as scheme and
// host only. It must be HTTPS, except on a loopback host, and name no user,
// path, query or fragment. name is what errors call the URL, such as
// "API URL", and example is a valid one they quote.
//
// No error quotes raw: a pasted URL can hold a password or a token. Scheme
// and host are quoted only once the URL is known to hold neither.
func UpstreamURL(raw, name, example string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid URL", name)
	}
	if u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%s must be a scheme and host only, with no user, path, query or fragment, such as %s", name, example)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return nil, fmt.Errorf("%s for host %q must use https unless the host is loopback", name, u.Host)
		}
	default:
		return nil, fmt.Errorf("%s scheme %q must be https", name, u.Scheme)
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// NoRedirects returns a copy of hc that follows no redirect: one would carry
// the request, and its credential, to a host nobody configured.
func NoRedirects(hc *http.Client) *http.Client {
	c := *hc
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
