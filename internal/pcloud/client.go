// Package pcloud reads a pCloud account's storage usage from pCloud's HTTP
// JSON API and exposes it as Prometheus metrics.
package pcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// maxBodyBytes caps how much of a response is read. A userinfo answer is a few
// hundred bytes.
const maxBodyBytes = 1 << 20

// UserInfo is the part of pCloud's userinfo answer the exporter reports.
type UserInfo struct {
	QuotaBytes int64
	UsedBytes  int64
}

// APIError is an answer whose result field is not 0. pCloud reports errors in
// the body, with the code in result and a message in error.
type APIError struct {
	Result  int64
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("pcloud answered result %d: %s", e.Result, e.Message)
}

// Client calls pCloud's API with an OAuth access token.
type Client struct {
	endpoint string
	token    string
	http     *http.Client
}

// NewClient returns a client for the API at apiURL, such as
// https://api.pcloud.com or https://eapi.pcloud.com. apiURL must be HTTPS,
// except on a loopback host, and name only a scheme, host and port.
// httpClient sets the timeout; NewClient copies it and turns off redirects.
func NewClient(apiURL, token string, httpClient *http.Client) (*Client, error) {
	// No error quotes apiURL: a pasted URL can hold a password or a token.
	// Scheme and host are quoted only once the URL is known to hold neither.
	u, err := url.Parse(apiURL)
	if err != nil {
		return nil, errors.New("API URL is not a valid URL")
	}
	if u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("API URL must be a scheme and host only, with no user, path, query or fragment, such as https://api.pcloud.com")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return nil, fmt.Errorf("API URL for host %q must use https unless the host is loopback", u.Host)
		}
	default:
		return nil, fmt.Errorf("API URL scheme %q must be https", u.Scheme)
	}
	if token == "" {
		return nil, errors.New("access token is empty")
	}

	hc := *httpClient
	// A redirect would carry the request to a host nobody configured.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{
		endpoint: u.Scheme + "://" + u.Host + "/userinfo",
		token:    token,
		http:     &hc,
	}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// UserInfo calls userinfo and returns the account's quota and used space.
func (c *Client) UserInfo(ctx context.Context) (UserInfo, error) {
	// The token goes in a POST body, which pCloud's HTTP JSON protocol accepts
	// like a query parameter, so it never sits in a URL that an error message,
	// a proxy or an access log could print.
	form := url.Values{"access_token": {c.token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return UserInfo{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "narthex-pcloud-exporter")

	resp, err := c.http.Do(req)
	if err != nil {
		return UserInfo{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return UserInfo{}, fmt.Errorf("userinfo answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return UserInfo{}, fmt.Errorf("userinfo body: %w", err)
	}
	return parseUserInfo(body)
}

func parseUserInfo(body []byte) (UserInfo, error) {
	// Pointers tell a missing field from a zero. int64 because pCloud's docs
	// require 64-bit numbers for quotas and file sizes.
	var r struct {
		Result    *int64 `json:"result"`
		Error     string `json:"error"`
		Quota     *int64 `json:"quota"`
		UsedQuota *int64 `json:"usedquota"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return UserInfo{}, fmt.Errorf("userinfo body is not the expected JSON: %w", err)
	}
	switch {
	case r.Result == nil:
		return UserInfo{}, errors.New("userinfo answer has no result field")
	case *r.Result != 0:
		return UserInfo{}, &APIError{Result: *r.Result, Message: r.Error}
	case r.Quota == nil || r.UsedQuota == nil:
		return UserInfo{}, errors.New("userinfo answer lacks quota or usedquota")
	case *r.Quota < 0 || *r.UsedQuota < 0:
		return UserInfo{}, errors.New("userinfo answer has a negative quota or usedquota")
	}
	return UserInfo{QuotaBytes: *r.Quota, UsedBytes: *r.UsedQuota}, nil
}
