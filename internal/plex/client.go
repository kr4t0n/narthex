// Package plex reads a Plex Media Server's version, playback sessions, library
// sizes and the bytes it sends from its HTTP API and exposes them as
// Prometheus metrics.
package plex

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/kr4t0n/narthex/internal/exporter"
)

// maxBodyBytes caps how much of an answer is read. A sessions answer carries
// each session's metadata, a few kilobytes apiece.
const maxBodyBytes = 8 << 20

// clientIdentifier and product name this exporter to Plex, which expects an
// X-Plex-Client-Identifier on every request.
const (
	clientIdentifier = "narthex-plex-exporter"
	product          = "narthex plex-exporter"
)

// Snapshot is what one refresh reads from the server.
type Snapshot struct {
	Version   string
	Sessions  []Session
	Libraries []Library
	// Bandwidth is the server's bandwidth statistics, unless BandwidthErr
	// says why they couldn't be read.
	Bandwidth    []Bandwidth
	BandwidthErr error
}

// Bandwidth is the bytes the server sent in one second to one account's
// device, on the local network or remotely.
type Bandwidth struct {
	At       int64  // the second, in Unix time
	Location string // lan, wan or unknown
	Bytes    uint64
}

// Session is one playback session, reduced to what the metrics report.
type Session struct {
	Kind          string // directplay, directstream, transcode or unknown
	State         string // playing, paused, buffering or other
	Location      string // lan, wan or unknown
	BandwidthKbps int64
}

// Library is one library section and how many top-level items it holds.
type Library struct {
	Title string
	Type  string
	Items int64
}

// Client calls a Plex Media Server with a token.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient returns a client for the server at rawURL, such as
// http://127.0.0.1:32400 from inside the server's own pod. rawURL must be
// HTTPS, except on a loopback host, and name only a scheme, host and port.
// tlsServerName, when set, is the name the server's certificate is checked
// against instead of rawURL's host. httpClient sets the timeout; NewClient
// copies it and turns off redirects.
func NewClient(rawURL, token, tlsServerName string, httpClient *http.Client) (*Client, error) {
	u, err := exporter.UpstreamURL(rawURL, "Plex URL", "https://plex.example.com:32400")
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("token is empty")
	}
	hc := exporter.NoRedirects(httpClient)
	if tlsServerName != "" {
		if u.Scheme != "https" {
			return nil, errors.New("a TLS server name needs an https Plex URL")
		}
		if !isHostname(tlsServerName) {
			return nil, errors.New("TLS server name must be a host name only, such as abc.0123456789abcdef.plex.direct")
		}
		if hc.Transport, err = withServerName(hc.Transport, tlsServerName); err != nil {
			return nil, err
		}
	}
	return &Client{base: u.String(), token: token, http: hc}, nil
}

// withServerName returns a copy of rt that checks the server's certificate
// against name.
func withServerName(rt http.RoundTripper, name string) (http.RoundTripper, error) {
	if rt == nil {
		rt = http.DefaultTransport
	}
	t, ok := rt.(*http.Transport)
	if !ok {
		return nil, errors.New("a TLS server name needs an *http.Transport")
	}
	t = t.Clone()
	if t.TLSClientConfig == nil {
		t.TLSClientConfig = new(tls.Config)
	}
	t.TLSClientConfig.ServerName = name
	return t, nil
}

func isHostname(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// Snapshot reads the server's version, its sessions, its library sections
// and the size of each, and fails if any of those calls fails. Last it reads
// the bandwidth statistics, whose failure doesn't fail the snapshot but goes in
// BandwidthErr: they need Plex Pass, and Plex's API spec doesn't define them.
func (c *Client) Snapshot(ctx context.Context) (Snapshot, error) {
	var root struct {
		MediaContainer *struct {
			Version string `json:"version"`
		} `json:"MediaContainer"`
	}
	if _, err := c.get(ctx, "/", nil, nil, &root); err != nil {
		return Snapshot{}, err
	}
	if root.MediaContainer == nil || root.MediaContainer.Version == "" {
		return Snapshot{}, errors.New("GET / answer lacks MediaContainer.version")
	}

	sessions, err := c.sessions(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	libraries, err := c.libraries(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	s := Snapshot{Version: root.MediaContainer.Version, Sessions: sessions, Libraries: libraries}
	s.Bandwidth, s.BandwidthErr = c.bandwidth(ctx)
	return s, nil
}

// bandwidth reads the bytes the server sent in each second of the last couple
// of minutes, the dashboard's real-time bandwidth graph. Each row is one
// second, account, device and network; the account and device are not
// decoded, so no viewer or player is kept.
func (c *Client) bandwidth(ctx context.Context) ([]Bandwidth, error) {
	const path = "/statistics/bandwidth"
	var a struct {
		MediaContainer *struct {
			StatisticsBandwidth []struct {
				At    *int64          `json:"at"`
				LAN   json.RawMessage `json:"lan"`
				Bytes *int64          `json:"bytes"`
			} `json:"StatisticsBandwidth"`
		} `json:"MediaContainer"`
	}
	// timespan 6 asks for one row per second, rather than per hour, day, week
	// or month.
	if _, err := c.get(ctx, path, url.Values{"timespan": {"6"}}, nil, &a); err != nil {
		return nil, err
	}
	if a.MediaContainer == nil {
		return nil, fmt.Errorf("GET %s answer lacks MediaContainer", path)
	}
	rows := make([]Bandwidth, 0, len(a.MediaContainer.StatisticsBandwidth))
	for _, r := range a.MediaContainer.StatisticsBandwidth {
		if r.At == nil || r.Bytes == nil {
			return nil, fmt.Errorf("GET %s answer has a row without at or bytes", path)
		}
		if *r.Bytes < 0 {
			return nil, fmt.Errorf("GET %s answer has negative bytes", path)
		}
		rows = append(rows, Bandwidth{At: *r.At, Location: lanLocation(r.LAN), Bytes: uint64(*r.Bytes)})
	}
	return rows, nil
}

// lanLocation reads a bandwidth row's lan flag, which Plex answers as true or
// false; 1 and 0 are taken too, since its filter of the same name takes them.
func lanLocation(raw json.RawMessage) string {
	switch string(raw) {
	case "true", "1":
		return "lan"
	case "false", "0":
		return "wan"
	}
	return "unknown"
}

func (c *Client) sessions(ctx context.Context) ([]Session, error) {
	var a struct {
		MediaContainer *struct {
			Metadata []struct {
				Media []struct {
					Part []part `json:"Part"`
				} `json:"Media"`
				Player *struct {
					State string `json:"state"`
				} `json:"Player"`
				Session *struct {
					Bandwidth *int64 `json:"bandwidth"`
					Location  string `json:"location"`
				} `json:"Session"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	if _, err := c.get(ctx, "/status/sessions", nil, nil, &a); err != nil {
		return nil, err
	}
	if a.MediaContainer == nil {
		return nil, errors.New("GET /status/sessions answer lacks MediaContainer")
	}
	sessions := make([]Session, 0, len(a.MediaContainer.Metadata))
	for _, m := range a.MediaContainer.Metadata {
		var parts []part
		for _, media := range m.Media {
			parts = append(parts, media.Part...)
		}
		s := Session{Kind: kindOf(parts), State: "other", Location: "unknown"}
		if m.Player != nil {
			switch m.Player.State {
			case "playing", "paused", "buffering":
				s.State = m.Player.State
			}
		}
		if m.Session != nil {
			switch m.Session.Location {
			case "lan", "wan":
				s.Location = m.Session.Location
			}
			if m.Session.Bandwidth != nil {
				if *m.Session.Bandwidth < 0 {
					return nil, errors.New("GET /status/sessions answer has a negative bandwidth")
				}
				s.BandwidthKbps = *m.Session.Bandwidth
			}
		}
		sessions = append(sessions, s)
	}
	return sessions, nil
}

type part struct {
	Decision string `json:"decision"`
	Stream   []struct {
		Decision string `json:"decision"`
	} `json:"Stream"`
}

// kindOf tells how a session's media reaches the player from its first part
// whose decision is directplay or transcode. A part transcodes when one of its streams is
// transcoded, or is a subtitle burned into the video, which transcodes the
// video too. Otherwise a part with a "transcode" decision only changes its
// container: a direct stream. Anything else is unknown, so a shape the
// exporter doesn't expect shows instead of landing in the wrong kind.
func kindOf(parts []part) string {
	for _, p := range parts {
		switch p.Decision {
		case "directplay":
			return "directplay"
		case "transcode":
			copied := false
			for _, s := range p.Stream {
				switch s.Decision {
				case "transcode", "burn":
					return "transcode"
				case "copy":
					copied = true
				}
			}
			if copied {
				return "directstream"
			}
			return "unknown"
		}
	}
	return "unknown"
}

func (c *Client) libraries(ctx context.Context) ([]Library, error) {
	var a struct {
		MediaContainer *struct {
			Directory []struct {
				Key   string `json:"key"`
				Title string `json:"title"`
				Type  string `json:"type"`
			} `json:"Directory"`
		} `json:"MediaContainer"`
	}
	if _, err := c.get(ctx, "/library/sections/all", nil, nil, &a); err != nil {
		return nil, err
	}
	if a.MediaContainer == nil {
		return nil, errors.New("GET /library/sections/all answer lacks MediaContainer")
	}
	libraries := make([]Library, 0, len(a.MediaContainer.Directory))
	for _, d := range a.MediaContainer.Directory {
		if d.Key == "" {
			return nil, errors.New("GET /library/sections/all answer has a section without a key")
		}
		n, err := c.items(ctx, d.Key)
		if err != nil {
			return nil, err
		}
		libraries = append(libraries, Library{Title: d.Title, Type: d.Type, Items: n})
	}
	return libraries, nil
}

// items asks for a page of size 0, which Plex answers with the section's
// total size and no items.
func (c *Client) items(ctx context.Context, key string) (int64, error) {
	path := "/library/sections/" + url.PathEscape(key) + "/all"
	var a struct {
		MediaContainer *struct {
			Size      *int64 `json:"size"`
			TotalSize *int64 `json:"totalSize"`
			Offset    *int64 `json:"offset"`
		} `json:"MediaContainer"`
	}
	h, err := c.get(ctx, path, nil, map[string]string{
		"X-Plex-Container-Start": "0",
		"X-Plex-Container-Size":  "0",
	}, &a)
	if err != nil {
		return 0, err
	}
	mc := a.MediaContainer
	if mc == nil {
		return 0, fmt.Errorf("GET %s answer lacks MediaContainer", path)
	}
	var n int64
	switch {
	case mc.TotalSize != nil:
		n = *mc.TotalSize
	case h.Get("X-Plex-Container-Total-Size") != "":
		if n, err = strconv.ParseInt(h.Get("X-Plex-Container-Total-Size"), 10, 64); err != nil {
			return 0, fmt.Errorf("GET %s answered X-Plex-Container-Total-Size that isn't a number", path)
		}
	case mc.Offset == nil && h.Get("X-Plex-Container-Start") == "" && mc.Size != nil:
		// Not paginated: the answer holds every item, and size counts them.
		n = *mc.Size
	default:
		return 0, fmt.Errorf("GET %s answer gives no total size", path)
	}
	if n < 0 {
		return 0, fmt.Errorf("GET %s answer has a negative total size", path)
	}
	return n, nil
}

// get calls path with query and decodes its JSON answer into v. The token goes
// only in the X-Plex-Token header, so it never sits in a URL that an error
// message, a proxy or an access log could print. Errors name path without the
// query.
func (c *Client) get(ctx context.Context, path string, query url.Values, headers map[string]string, v any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Token", c.token)
	req.Header.Set("X-Plex-Client-Identifier", clientIdentifier)
	req.Header.Set("X-Plex-Product", product)
	req.Header.Set("User-Agent", clientIdentifier)
	for k, val := range headers {
		req.Header.Set(k, val)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s answered HTTP %d", path, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s body: %w", path, err)
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("GET %s answer is over %d bytes", path, maxBodyBytes)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return nil, fmt.Errorf("GET %s answer is not the expected JSON: %w", path, err)
	}
	return resp.Header, nil
}
