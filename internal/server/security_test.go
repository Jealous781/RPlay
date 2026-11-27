package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"rplay/internal/config"
	"rplay/internal/protocol"
	"rplay/internal/remoteplay/mock"
	"rplay/internal/tailscale"
)

func newTestHandler(t *testing.T, mutate func(*Options)) (http.Handler, *config.Store) {
	t.Helper()
	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	opts := Options{
		Store:  store,
		Engine: mock.NewEngine(),
		TailscaleCfg: tailscale.Config{
			Mode:           "local",
			AllowAnonymous: true,
		},
	}
	if mutate != nil {
		mutate(&opts)
	}
	return NewHandler(opts), store
}

// newLocalRequest builds a request addressed to a loopback Host, as a client
// talking to RPlay directly would send. httptest's default Host is example.com,
// which the Host allowlist rejects.
func newLocalRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.Host = "127.0.0.1:8080"
	return req
}

func doJSON(handler http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := newLocalRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

const registerBody = `{"host":"192.168.1.50","type":"PS5","psnAccountId":"AAAAAAAAAAA=","pin":"12345678"}`

func TestConsoleResponsesOmitPairingKeys(t *testing.T) {
	handler, store := newTestHandler(t, nil)

	rec := doJSON(handler, http.MethodPost, "/api/consoles/register", registerBody, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("register status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var registered protocol.ConsoleRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &registered); err != nil {
		t.Fatalf("decode register response: %v", err)
	}
	if !registered.Registered {
		t.Fatalf("expected registered console, got %+v", registered)
	}

	stored, ok := store.GetConsole(registered.ID)
	if !ok || stored.RegistKey == "" || stored.RPKey == "" {
		t.Fatalf("store must keep the pairing keys, got ok=%v registKey=%q rpKey=%q", ok, stored.RegistKey, stored.RPKey)
	}

	responses := map[string]*httptest.ResponseRecorder{
		"register": rec,
		"list":     doJSON(handler, http.MethodGet, "/api/consoles", "", nil),
		"discover": doJSON(handler, http.MethodPost, "/api/consoles/discover", "", nil),
		"manual": doJSON(handler, http.MethodPost, "/api/consoles/manual",
			`{"name":"Renamed","host":"192.168.1.50","type":"PS5"}`, nil),
	}
	for name, resp := range responses {
		if resp.Code != http.StatusOK && resp.Code != http.StatusCreated {
			t.Fatalf("%s status = %d, body = %s", name, resp.Code, resp.Body.String())
		}
		body := resp.Body.String()
		for _, secret := range []string{stored.RegistKey, stored.RPKey, "registKey", "rpKey"} {
			if strings.Contains(body, secret) {
				t.Errorf("%s response leaks %q: %s", name, secret, body)
			}
		}
	}

	// The keys must survive an update that went through the redacted API shape.
	after, _ := store.GetConsole(registered.ID)
	if after.RegistKey != stored.RegistKey || after.RPKey != stored.RPKey || after.Name != "Renamed" {
		t.Fatalf("manual update lost pairing keys or name: %+v", after)
	}
}

func TestCrossOriginWritesAreRejected(t *testing.T) {
	handler, _ := newTestHandler(t, func(o *Options) {
		o.AllowedOrigins = []string{"https://proxy.example.com"}
	})

	cases := []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"no browser headers (curl)", nil, http.StatusCreated},
		{"same-origin fetch metadata", map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusCreated},
		{"same-origin by Origin and Host", map[string]string{"Host": "rplay.tail1234.ts.net", "Origin": "https://rplay.tail1234.ts.net"}, http.StatusCreated},
		{"cross-site fetch metadata", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}, http.StatusForbidden},
		{"same-site sibling host", map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://other.tail1234.ts.net"}, http.StatusForbidden},
		{"foreign Origin without fetch metadata", map[string]string{"Host": "rplay.tail1234.ts.net", "Origin": "https://evil.example"}, http.StatusForbidden},
		{"configured origin behind a Host-rewriting proxy", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://proxy.example.com"}, http.StatusCreated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(handler, http.MethodPost, "/api/consoles/manual",
				`{"name":"PS5","host":"192.168.1.60","type":"PS5"}`, tc.headers)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	// Reads stay available cross-origin; the browser's same-origin policy is what
	// keeps another site from seeing the response.
	rec := doJSON(handler, http.MethodGet, "/api/consoles", "", map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != http.StatusOK {
		t.Fatalf("cross-site GET status = %d, want 200", rec.Code)
	}
}

func TestJSONBodiesRequireJSONContentType(t *testing.T) {
	handler, store := newTestHandler(t, nil)

	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		req := newLocalRequest(http.MethodPost, "/api/consoles/register", strings.NewReader(registerBody))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("Content-Type %q: status = %d, want 415", contentType, rec.Code)
		}
	}
	if got := len(store.ListConsoles()); got != 0 {
		t.Fatalf("rejected requests must not register consoles, store has %d", got)
	}

	req := newLocalRequest(http.MethodPost, "/api/consoles/register", strings.NewReader(registerBody))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("application/json with charset: status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestHostHeaderAllowlist(t *testing.T) {
	handler, _ := newTestHandler(t, func(o *Options) {
		o.TailscaleStatus = protocol.TailscaleStatus{Detected: true, Mode: "serve", Hostname: "rplay.headscale.example.org"}
		o.AllowedHosts = []string{"play.example.com", "*.corp.example.net"}
	})

	cases := map[string]int{
		"127.0.0.1:8080":              http.StatusOK,
		"[::1]:8080":                  http.StatusOK,
		"localhost:8080":              http.StatusOK,
		"192.168.1.10:8080":           http.StatusOK,
		"100.101.102.103":             http.StatusOK,
		"nas:8080":                    http.StatusOK,
		"nas.local:8080":              http.StatusOK,
		"rplay.tail1234.ts.net":       http.StatusOK,
		"RPlay.Tail1234.TS.net.":      http.StatusOK,
		"rplay.headscale.example.org": http.StatusOK, // detected tailnet name
		"play.example.com":            http.StatusOK, // --allowed-hosts exact
		"a.corp.example.net:8443":     http.StatusOK, // --allowed-hosts wildcard
		"evil.example:8080":           http.StatusForbidden,
		"corp.example.net":            http.StatusForbidden, // wildcard does not match the apex
		"ts.net.evil.example":         http.StatusForbidden,
		"play.example.com.evil.org":   http.StatusForbidden,
	}
	for host, want := range cases {
		rec := doJSON(handler, http.MethodGet, "/api/health", "", map[string]string{"Host": host})
		if rec.Code != want {
			t.Errorf("Host %q: status = %d, want %d", host, rec.Code, want)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler, _ := newTestHandler(t, nil)
	rec := doJSON(handler, http.MethodGet, "/api/health", "", nil)
	want := map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Content-Security-Policy":      "frame-ancestors 'none'",
		"Referrer-Policy":              "no-referrer",
		"Cross-Origin-Resource-Policy": "same-origin",
	}
	for name, value := range want {
		if got := rec.Header().Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
}

func TestWebSocketRejectsForeignOrigin(t *testing.T) {
	handler, _ := newTestHandler(t, func(o *Options) {
		o.AllowedOrigins = []string{"https://proxy.example.com"}
	})
	srv := httptest.NewServer(handler)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/session/unknown-console"
	host := strings.TrimPrefix(srv.URL, "http://")

	dial := func(origin string) (*websocket.Conn, *http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		header := http.Header{}
		if origin != "" {
			header.Set("Origin", origin)
		}
		return websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: header})
	}

	conn, resp, err := dial("https://evil.example")
	if err == nil {
		conn.CloseNow()
		t.Fatalf("foreign Origin was accepted")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Origin: response = %v, want 403", resp)
	}

	for _, origin := range []string{"", "http://" + host, "https://proxy.example.com"} {
		conn, _, err := dial(origin)
		if err != nil {
			t.Fatalf("Origin %q should be accepted: %v", origin, err)
		}
		conn.CloseNow()
	}
}

func TestValidateOrigin(t *testing.T) {
	for _, ok := range []string{"https://rplay.example.com", "http://localhost:5173", "https://rplay.example.com/"} {
		if err := ValidateOrigin(ok); err != nil {
			t.Errorf("ValidateOrigin(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "rplay.example.com", "ftp://x", "https://x/path", "https://user@x", "https://x?q=1"} {
		if err := ValidateOrigin(bad); err == nil {
			t.Errorf("ValidateOrigin(%q) = nil, want error", bad)
		}
	}
}

func TestHealthReportsBuildLicenseAndSource(t *testing.T) {
	webDir := t.TempDir()
	writeIndex := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte(body), 0o600); err != nil {
			t.Fatalf("write index.html: %v", err)
		}
	}
	health := func() protocol.HealthResponse {
		t.Helper()
		handler, _ := newTestHandler(t, func(o *Options) {
			o.Version = "v1.2.3"
			o.SourceURL = "https://example.com/rplay"
			o.WebDir = webDir
		})
		rec := doJSON(handler, http.MethodGet, "/api/health", "", nil)
		var h protocol.HealthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
			t.Fatalf("decode health: %v", err)
		}
		return h
	}

	writeIndex(`<script src="/assets/index-AAAA.js"></script>`)
	first := health()
	if first.Version != "v1.2.3" || first.SourceURL != "https://example.com/rplay" || first.License == "" {
		t.Fatalf("health = %+v", first)
	}
	if first.Build == "" {
		t.Fatalf("health carries no build fingerprint")
	}
	if again := health(); again.Build != first.Build {
		t.Fatalf("build fingerprint is not stable: %q then %q", first.Build, again.Build)
	}

	// A new bundle changes index.html, which is how open pages learn to reload.
	writeIndex(`<script src="/assets/index-BBBB.js"></script>`)
	if next := health(); next.Build == first.Build {
		t.Fatalf("build fingerprint did not change with the web app")
	}
}
