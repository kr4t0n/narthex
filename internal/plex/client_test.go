package plex

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "fake-plex-token"

// stub is a fake Plex Media Server. It answers each path from answers, 404
// for any other, and records every request it gets.
type stub struct {
	*httptest.Server

	mu       sync.Mutex
	answers  map[string]answer
	requests []*http.Request
}

type answer struct {
	status int
	body   []byte
	header http.Header
}

// okAnswers is a server with three library sections, six sessions and the
// bandwidth statistics of a few seconds.
func okAnswers(t *testing.T) map[string]answer {
	t.Helper()
	return map[string]answer{
		"/":                       {body: fixture(t, "root.json")},
		"/status/sessions":        {body: fixture(t, "sessions.json")},
		"/library/sections/all":   {body: fixture(t, "sections.json")},
		"/library/sections/1/all": {body: fixture(t, "section_1_all.json")},
		"/library/sections/2/all": {body: fixture(t, "section_2_all.json")},
		"/library/sections/3/all": {body: fixture(t, "section_3_all.json")},
		"/statistics/bandwidth":   {body: fixture(t, "statistics_bandwidth.json")},
	}
}

// bandwidthRows is what statistics_bandwidth.json holds, from 2026-01-01
// 00:00:00 UTC.
var bandwidthRows = []Bandwidth{
	{At: 1767225600, Location: "wan", Bytes: 28},
	{At: 1767225602, Location: "lan", Bytes: 397},
	{At: 1767225610, Location: "wan", Bytes: 28},
	{At: 1767225612, Location: "lan", Bytes: 397},
	{At: 1767225615, Location: "wan", Bytes: 5636096},
	{At: 1767225615, Location: "lan", Bytes: 38532},
	{At: 1767225616, Location: "wan", Bytes: 2031616},
}

func newStub(t *testing.T, answers map[string]answer) *stub {
	t.Helper()
	s := &stub{answers: answers}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *stub) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.Clone(context.Background()))
	a, ok := s.answers[r.URL.Path]
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	for k, v := range a.header {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "application/json")
	if a.status != 0 {
		w.WriteHeader(a.status)
	}
	_, _ = w.Write(a.body)
}

func (s *stub) set(path string, a answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[path] = a
}

func (s *stub) calls() int {
	return len(s.recorded())
}

func (s *stub) recorded() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*http.Request(nil), s.requests...)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestClient(t *testing.T, plexURL string, timeout time.Duration) *Client {
	t.Helper()
	c, err := NewClient(plexURL, testToken, "", &http.Client{Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// closedURL is a loopback URL nothing listens on.
func closedURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := "http://" + ln.Addr().String()
	_ = ln.Close()
	return u
}

func TestSnapshotReadsTheServer(t *testing.T) {
	s := newStub(t, okAnswers(t))
	got, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "1.40.2.8395-c67dce28e" {
		t.Errorf("Version = %q", got.Version)
	}
	wantSessions := []Session{
		{Kind: "directplay", State: "playing", Location: "lan", BandwidthKbps: 5212},
		{Kind: "directstream", State: "paused", Location: "wan", BandwidthKbps: 3000},
		{Kind: "transcode", State: "playing", Location: "wan", BandwidthKbps: 8000},
		{Kind: "transcode", State: "buffering", Location: "lan", BandwidthKbps: 4000},
		{Kind: "directplay", State: "playing", Location: "lan", BandwidthKbps: 320},
		{Kind: "unknown", State: "other", Location: "unknown"},
	}
	if len(got.Sessions) != len(wantSessions) {
		t.Fatalf("got %d sessions, want %d: %+v", len(got.Sessions), len(wantSessions), got.Sessions)
	}
	for i, w := range wantSessions {
		if got.Sessions[i] != w {
			t.Errorf("session %d = %+v, want %+v", i, got.Sessions[i], w)
		}
	}
	wantLibraries := []Library{
		{Title: "Movies", Type: "movie", Items: 1234},
		{Title: "TV Shows", Type: "show", Items: 210},
		{Title: "Music", Type: "artist", Items: 57},
	}
	if len(got.Libraries) != len(wantLibraries) {
		t.Fatalf("got libraries %+v, want %+v", got.Libraries, wantLibraries)
	}
	for i, w := range wantLibraries {
		if got.Libraries[i] != w {
			t.Errorf("library %d = %+v, want %+v", i, got.Libraries[i], w)
		}
	}
	if got.BandwidthErr != nil {
		t.Errorf("BandwidthErr = %v", got.BandwidthErr)
	}
	if !slices.Equal(got.Bandwidth, bandwidthRows) {
		t.Errorf("Bandwidth = %+v, want %+v", got.Bandwidth, bandwidthRows)
	}
}

func TestBandwidthReadsTheLanFlag(t *testing.T) {
	tests := []struct {
		lan  string
		want string
	}{
		{`"lan": true,`, "lan"},
		{`"lan": false,`, "wan"},
		{`"lan": 1,`, "lan"},
		{`"lan": 0,`, "wan"},
		{``, "unknown"},
		{`"lan": null,`, "unknown"},
		{`"lan": "yes",`, "unknown"},
	}
	for _, tt := range tests {
		a := okAnswers(t)
		a["/statistics/bandwidth"] = answer{body: []byte(`{"MediaContainer": {"size": 1, "StatisticsBandwidth": [
			{"accountID": 1, "deviceID": 2, "timespan": 6, "at": 1767225600, ` + tt.lan + ` "bytes": 5}]}}`)}
		s := newStub(t, a)
		got, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background())
		if err != nil || got.BandwidthErr != nil {
			t.Fatalf("%s: Snapshot() = %v, BandwidthErr = %v", tt.lan, err, got.BandwidthErr)
		}
		want := []Bandwidth{{At: 1767225600, Location: tt.want, Bytes: 5}}
		if !slices.Equal(got.Bandwidth, want) {
			t.Errorf("%s: Bandwidth = %+v, want %+v", tt.lan, got.Bandwidth, want)
		}
	}
}

func TestBandwidthTakesAnAnswerWithNoRows(t *testing.T) {
	a := okAnswers(t)
	a["/statistics/bandwidth"] = answer{body: []byte(`{"MediaContainer": {"size": 0}}`)}
	s := newStub(t, a)
	got, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background())
	if err != nil || got.BandwidthErr != nil {
		t.Fatalf("Snapshot() = %v, BandwidthErr = %v", err, got.BandwidthErr)
	}
	if len(got.Bandwidth) != 0 {
		t.Errorf("Bandwidth = %+v, want none", got.Bandwidth)
	}
}

func TestKindOf(t *testing.T) {
	stream := func(decisions ...string) []struct {
		Decision string `json:"decision"`
	} {
		out := make([]struct {
			Decision string `json:"decision"`
		}, len(decisions))
		for i, d := range decisions {
			out[i].Decision = d
		}
		return out
	}
	tests := []struct {
		name  string
		parts []part
		want  string
	}{
		{"direct play", []part{{Decision: "directplay"}}, "directplay"},
		{"container change only", []part{{Decision: "transcode", Stream: stream("copy", "copy")}}, "directstream"},
		{"video transcoded", []part{{Decision: "transcode", Stream: stream("transcode", "copy")}}, "transcode"},
		{"audio transcoded", []part{{Decision: "transcode", Stream: stream("copy", "transcode")}}, "transcode"},
		{"subtitle burned in", []part{{Decision: "transcode", Stream: stream("copy", "copy", "burn")}}, "transcode"},
		{"transcode with no stream decisions", []part{{Decision: "transcode", Stream: stream("", "")}}, "unknown"},
		{"transcode with no streams", []part{{Decision: "transcode"}}, "unknown"},
		{"no decision", []part{{}}, "unknown"},
		{"no parts", nil, "unknown"},
		{"first part with a decision wins", []part{{}, {Decision: "directplay"}, {Decision: "transcode", Stream: stream("transcode")}}, "directplay"},
	}
	for _, tt := range tests {
		if got := kindOf(tt.parts); got != tt.want {
			t.Errorf("%s: kindOf = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestSnapshotSendsTheTokenOnlyInItsHeader(t *testing.T) {
	s := newStub(t, okAnswers(t))
	if _, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	requests := s.recorded()
	if len(requests) != 7 {
		t.Fatalf("one snapshot made %d requests, want 7: /, sessions, sections, one per section and bandwidth", len(requests))
	}
	if last := requests[len(requests)-1].URL.Path; last != "/statistics/bandwidth" {
		t.Errorf("the last request was for %s, want /statistics/bandwidth", last)
	}
	for _, r := range requests {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s, want GET", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("X-Plex-Token"); got != testToken {
			t.Errorf("%s: X-Plex-Token = %q, want the token", r.URL.Path, got)
		}
		wantQuery := ""
		if r.URL.Path == "/statistics/bandwidth" {
			wantQuery = "timespan=6"
		}
		if r.URL.RawQuery != wantQuery {
			t.Errorf("%s: query %q, want %q", r.URL.Path, r.URL.RawQuery, wantQuery)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("%s: Accept = %q, want application/json", r.URL.Path, got)
		}
		if r.Header.Get("X-Plex-Client-Identifier") == "" {
			t.Errorf("%s: no X-Plex-Client-Identifier", r.URL.Path)
		}
		for name, values := range r.Header {
			if name == "X-Plex-Token" {
				continue
			}
			if strings.Contains(strings.Join(values, " "), testToken) {
				t.Errorf("%s: header %s holds the token", r.URL.Path, name)
			}
		}
		if strings.HasSuffix(r.URL.Path, "/all") && r.URL.Path != "/library/sections/all" {
			if r.Header.Get("X-Plex-Container-Start") != "0" || r.Header.Get("X-Plex-Container-Size") != "0" {
				t.Errorf("%s: container start %q and size %q, want 0 and 0", r.URL.Path,
					r.Header.Get("X-Plex-Container-Start"), r.Header.Get("X-Plex-Container-Size"))
			}
		}
	}
}

func TestItemsReadsTheTotalSize(t *testing.T) {
	tests := []struct {
		name   string
		answer answer
		want   int64
	}{
		{name: "totalSize in the body",
			answer: answer{body: []byte(`{"MediaContainer": {"size": 0, "totalSize": 42, "offset": 0}}`)}, want: 42},
		{name: "total size only in the header",
			answer: answer{body: []byte(`{"MediaContainer": {"size": 0, "offset": 0}}`),
				header: http.Header{"X-Plex-Container-Start": {"0"}, "X-Plex-Container-Total-Size": {"17"}}}, want: 17},
		{name: "not paginated: size counts every item",
			answer: answer{body: []byte(`{"MediaContainer": {"size": 2, "Metadata": [{"key": "a"}, {"key": "b"}]}}`)}, want: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := okAnswers(t)
			a["/library/sections/1/all"] = tt.answer
			s := newStub(t, a)
			got, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if got.Libraries[0].Items != tt.want {
				t.Errorf("Items = %d, want %d", got.Libraries[0].Items, tt.want)
			}
		})
	}
}

// failures are the answers each of which fails a snapshot.
func failures(t *testing.T) []struct {
	name string
	path string
	a    answer
} {
	t.Helper()
	return []struct {
		name string
		path string
		a    answer
	}{
		{"bad token", "/", answer{status: http.StatusUnauthorized, body: []byte("<html>401 Unauthorized</html>")}},
		{"sessions refused with 403", "/status/sessions", answer{status: http.StatusForbidden}},
		{"HTTP 500 on the sections", "/library/sections/all", answer{status: http.StatusInternalServerError}},
		{"a section gone", "/library/sections/2/all", answer{status: http.StatusNotFound}},
		{"XML instead of JSON", "/", answer{body: []byte(`<MediaContainer version="1.40.2.8395-c67dce28e"/>`)}},
		{"truncated JSON", "/status/sessions", answer{body: []byte(`{"MediaContainer": {"size": 1, "Metadata": [`)}},
		{"no MediaContainer", "/", answer{body: []byte(`{}`)}},
		{"no version", "/", answer{body: []byte(`{"MediaContainer": {"size": 1}}`)}},
		{"sessions without MediaContainer", "/status/sessions", answer{body: []byte(`{}`)}},
		{"negative bandwidth", "/status/sessions", answer{body: []byte(`{"MediaContainer": {"Metadata": [{"Session": {"bandwidth": -1}}]}}`)}},
		{"sections without MediaContainer", "/library/sections/all", answer{body: []byte(`{}`)}},
		{"section without a key", "/library/sections/all", answer{body: []byte(`{"MediaContainer": {"Directory": [{"title": "Movies", "type": "movie"}]}}`)}},
		{"paginated with no total size", "/library/sections/1/all", answer{body: []byte(`{"MediaContainer": {"size": 0, "offset": 0}}`)}},
		{"total size header not a number", "/library/sections/1/all", answer{body: []byte(`{"MediaContainer": {"size": 0, "offset": 0}}`),
			header: http.Header{"X-Plex-Container-Total-Size": {"many"}}}},
		{"negative total size", "/library/sections/1/all", answer{body: []byte(`{"MediaContainer": {"totalSize": -3}}`)}},
		{"answer over the size cap", "/status/sessions", answer{body: append([]byte(`{"MediaContainer": {"x": "`),
			append([]byte(strings.Repeat("a", maxBodyBytes)), []byte(`"}}`)...)...)}},
	}
}

func TestSnapshotFailures(t *testing.T) {
	for _, tt := range failures(t) {
		t.Run(tt.name, func(t *testing.T) {
			a := okAnswers(t)
			a[tt.path] = tt.a
			s := newStub(t, a)
			_, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background())
			if err == nil {
				t.Fatal("Snapshot() returned no error")
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("error %q holds the token", err)
			}
		})
	}
}

// bandwidthFailures are the bandwidth answers each of which fails only the
// bandwidth statistics.
func bandwidthFailures() []struct {
	name string
	a    answer
} {
	return []struct {
		name string
		a    answer
	}{
		{"no Plex Pass: 404", answer{status: http.StatusNotFound}},
		{"refused with 401", answer{status: http.StatusUnauthorized, body: []byte("<html>401 Unauthorized</html>")}},
		{"XML instead of JSON", answer{body: []byte(`<MediaContainer size="0"/>`)}},
		{"truncated JSON", answer{body: []byte(`{"MediaContainer": {"size": 1, "StatisticsBandwidth": [`)}},
		{"no MediaContainer", answer{body: []byte(`{}`)}},
		{"a row without at", answer{body: []byte(`{"MediaContainer": {"StatisticsBandwidth": [{"lan": true, "bytes": 5}]}}`)}},
		{"a row without bytes", answer{body: []byte(`{"MediaContainer": {"StatisticsBandwidth": [{"at": 1767225600, "lan": true}]}}`)}},
		{"negative bytes", answer{body: []byte(`{"MediaContainer": {"StatisticsBandwidth": [{"at": 1767225600, "lan": true, "bytes": -5}]}}`)}},
		{"answer over the size cap", answer{body: append([]byte(`{"MediaContainer": {"x": "`),
			append([]byte(strings.Repeat("a", maxBodyBytes)), []byte(`"}}`)...)...)}},
	}
}

func TestSnapshotKeepsTheRestWhenBandwidthFails(t *testing.T) {
	for _, tt := range bandwidthFailures() {
		t.Run(tt.name, func(t *testing.T) {
			a := okAnswers(t)
			a["/statistics/bandwidth"] = tt.a
			s := newStub(t, a)
			got, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background())
			if err != nil {
				t.Fatalf("Snapshot() = %v, want no error", err)
			}
			if got.Version == "" || len(got.Sessions) != 6 || len(got.Libraries) != 3 {
				t.Errorf("Snapshot() = %+v, want the version, 6 sessions and 3 libraries", got)
			}
			if got.BandwidthErr == nil {
				t.Fatal("BandwidthErr is nil")
			}
			msg := got.BandwidthErr.Error()
			if !strings.Contains(msg, "GET /statistics/bandwidth") || strings.Contains(msg, "timespan") {
				t.Errorf("BandwidthErr = %q, want one naming the path without its query", msg)
			}
			if strings.Contains(msg, testToken) {
				t.Errorf("BandwidthErr %q holds the token", msg)
			}
		})
	}
}

func TestSnapshotKeepsTheRestWhenBandwidthHangs(t *testing.T) {
	release := make(chan struct{})
	ok := newStub(t, okAnswers(t))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/statistics/bandwidth" {
			ok.serve(w, r)
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(release) })

	got, err := newTestClient(t, s.URL, 200*time.Millisecond).Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot() = %v, want no error", err)
	}
	if got.BandwidthErr == nil || len(got.Sessions) != 6 {
		t.Errorf("BandwidthErr = %v with %d sessions, want a timeout and 6 sessions", got.BandwidthErr, len(got.Sessions))
	}
	if got.BandwidthErr != nil && strings.Contains(got.BandwidthErr.Error(), testToken) {
		t.Errorf("BandwidthErr %q holds the token", got.BandwidthErr)
	}
}

func TestSnapshotFollowsNoRedirect(t *testing.T) {
	elsewhere := newStub(t, okAnswers(t))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(s.Close)

	_, err := newTestClient(t, s.URL, time.Second).Snapshot(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Errorf("Snapshot() error = %v, want one naming HTTP 307", err)
	}
	if n := elsewhere.calls(); n != 0 {
		t.Errorf("the redirect target got %d requests, want 0", n)
	}
}

func TestSnapshotTimesOut(t *testing.T) {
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
	_, err := newTestClient(t, s.URL, 100*time.Millisecond).Snapshot(context.Background())
	if err == nil {
		t.Fatal("Snapshot() against a server that never answers returned no error")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("Snapshot() took %s, want about the 100ms timeout", elapsed)
	}
}

func TestSnapshotErrorsNeverHoldTheToken(t *testing.T) {
	_, err := newTestClient(t, closedURL(t), time.Second).Snapshot(context.Background())
	if err == nil {
		t.Fatal("Snapshot() against a closed port returned no error")
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("error %q holds the token", err)
	}
}

// plexDirectServer is a fake Plex on HTTPS whose certificate, like Plex's own,
// names only *.<hash>.plex.direct. It returns the server and a client that
// trusts that certificate.
func plexDirectServer(t *testing.T) (*stub, *http.Client) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "*.0123456789abcdef.plex.direct"},
		DNSNames:              []string{"*.0123456789abcdef.plex.direct"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	s := &stub{answers: okAnswers(t)}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	s.StartTLS()
	t.Cleanup(s.Close)

	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return s, &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}},
	}
}

func TestTLSServerNameChecksPlexDirectCertificate(t *testing.T) {
	s, hc := plexDirectServer(t)
	tests := []struct {
		serverName string
		ok         bool
	}{
		{serverName: "127-0-0-1.0123456789abcdef.plex.direct", ok: true},
		{serverName: "", ok: false},                                       // checked against 127.0.0.1
		{serverName: "127-0-0-1.fedcba9876543210.plex.direct", ok: false}, // another server's hash
	}
	for _, tt := range tests {
		c, err := NewClient(s.URL, testToken, tt.serverName, hc)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Snapshot(context.Background())
		if tt.ok && err != nil {
			t.Errorf("server name %q: Snapshot() = %v, want no error", tt.serverName, err)
		}
		if !tt.ok && err == nil {
			t.Errorf("server name %q: Snapshot() succeeded, want a certificate error", tt.serverName)
		}
	}
	if hc.Transport.(*http.Transport).TLSClientConfig.ServerName != "" {
		t.Error("NewClient changed the transport it was given")
	}
}

func TestNewClientChecks(t *testing.T) {
	ok := []struct{ url, serverName string }{
		{"http://127.0.0.1:32400", ""},
		{"http://localhost:32400", ""},
		{"http://[::1]:32400", ""},
		{"https://plex.example.com", ""},
		{"https://10.0.0.5:32400", "abc.0123456789abcdef.plex.direct"},
	}
	for _, tt := range ok {
		if _, err := NewClient(tt.url, testToken, tt.serverName, http.DefaultClient); err != nil {
			t.Errorf("NewClient(%q, %q) = %v, want no error", tt.url, tt.serverName, err)
		}
	}
	bad := []struct{ url, serverName string }{
		{"", ""},
		{"http://plex.example.com:32400", ""},
		{"http://10.0.0.5:32400", ""},
		{"https://plex.example.com/library", ""},
		{"https://plex.example.com/?X-Plex-Token=secret", ""},
		{"https://user:secret@plex.example.com", ""},
		{"http://127.0.0.1:32400", "abc.0123456789abcdef.plex.direct"},
		{"https://10.0.0.5:32400", "https://abc.plex.direct"},
		{"https://10.0.0.5:32400", "abc.plex.direct:32400"},
		{"https://10.0.0.5:32400", "-abc.plex.direct"},
		{"https://10.0.0.5:32400", "abc..plex.direct"},
	}
	for _, tt := range bad {
		if _, err := NewClient(tt.url, testToken, tt.serverName, http.DefaultClient); err == nil {
			t.Errorf("NewClient(%q, %q) returned no error", tt.url, tt.serverName)
		}
	}
	if _, err := NewClient("http://127.0.0.1:32400", "", "", http.DefaultClient); err == nil {
		t.Error("NewClient with an empty token returned no error")
	}
}
