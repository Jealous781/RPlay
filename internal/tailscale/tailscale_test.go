package tailscale

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestIsTailscaleIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{ip: "100.64.0.1", want: true},
		{ip: "100.100.100.100", want: true},
		{ip: "100.127.255.254", want: true},
		{ip: "100.63.255.255", want: false},
		{ip: "100.128.0.0", want: false},
		{ip: "192.168.1.50", want: false},
		{ip: "127.0.0.1", want: false},
		{ip: "fd7a:115c:a1e0::1", want: false},
	}

	for _, tc := range cases {
		parsed := net.ParseIP(tc.ip)
		if got := IsTailscaleIP(parsed); got != tc.want {
			t.Errorf("IsTailscaleIP(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}

	if IsTailscaleIP(nil) {
		t.Errorf("IsTailscaleIP(nil) = true, want false")
	}
}

func TestDetectStatusExplicitAndLocalAPI(t *testing.T) {
	status := DetectStatus(context.Background(), Config{
		ExplicitIP: "100.99.88.77",
		Mode:       "tsnet",
	})
	if !status.Detected || status.IP != "100.99.88.77" || status.Mode != "tsnet" {
		t.Fatalf("ExplicitIP DetectStatus = %+v", status)
	}

	sockPath := filepath.Join(t.TempDir(), "tailscaled.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix socket: %v", err)
	}
	defer ln.Close()

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/localapi/v0/status" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Self": map[string]any{
					"DNSName":  "rplay-host.tail1234.ts.net.",
					"HostName": "rplay-host",
					"TailscaleIPs": []string{
						"fd7a:115c:a1e0::1",
						"100.77.12.34",
					},
				},
			})
		}),
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer srv.Close()

	got := DetectStatus(context.Background(), Config{SocketPath: sockPath})
	if !got.Detected {
		t.Fatalf("expected Detected=true from mock localapi, got %+v", got)
	}
	if got.IP != "100.77.12.34" {
		t.Fatalf("IP = %q, want 100.77.12.34", got.IP)
	}
	if got.Hostname != "rplay-host.tail1234.ts.net" {
		t.Fatalf("Hostname = %q, want rplay-host.tail1234.ts.net", got.Hostname)
	}
	if got.Mode != "serve" {
		t.Fatalf("Mode = %q, want serve", got.Mode)
	}
}

func TestAuthMiddlewareLoopbackTrustAndAllowedUsers(t *testing.T) {
	captureHandler := func(seenLogin, seenName, seenAvatar *string, seenOK *bool, headerLogin *string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			*seenLogin, *seenName, *seenAvatar, *seenOK = UserFromContext(r.Context())
			*headerLogin = r.Header.Get(headerUserLogin)
			w.WriteHeader(http.StatusOK)
		})
	}

	t.Run("loopback IPv4 trusts Tailscale Serve headers", func(t *testing.T) {
		var login, name, avatar, hdr string
		var ok bool
		mw := AuthMiddleware(Config{}, captureHandler(&login, &name, &avatar, &ok, &hdr))

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.RemoteAddr = "127.0.0.1:41234"
		req.Header.Set(headerUserLogin, "alice@example.com")
		req.Header.Set(headerUserName, "Alice")
		req.Header.Set(headerUserProfilePic, "https://example.com/a.png")

		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !ok || login != "alice@example.com" || name != "Alice" || avatar != "https://example.com/a.png" {
			t.Fatalf("unexpected user context: ok=%v login=%q name=%q avatar=%q", ok, login, name, avatar)
		}
	})

	t.Run("loopback IPv6 trusts Tailscale Serve headers", func(t *testing.T) {
		var login, name, avatar, hdr string
		var ok bool
		mw := AuthMiddleware(Config{}, captureHandler(&login, &name, &avatar, &ok, &hdr))

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.RemoteAddr = "[::1]:54321"
		req.Header.Set(headerUserLogin, "bob@example.com")

		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK || !ok || login != "bob@example.com" {
			t.Fatalf("unexpected IPv6 loopback result: code=%d ok=%v login=%q", rec.Code, ok, login)
		}
	})

	t.Run("non-loopback strips spoofed headers", func(t *testing.T) {
		var login, name, avatar, hdr string
		var ok bool
		mw := AuthMiddleware(Config{}, captureHandler(&login, &name, &avatar, &ok, &hdr))

		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.RemoteAddr = "192.168.1.99:55555"
		req.Header.Set(headerUserLogin, "spoofed@example.com")
		req.Header.Set(headerUserName, "Spoofed")
		req.Header.Set(headerUserProfilePic, "https://evil.example/x.png")

		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 when AllowedUsers is empty", rec.Code)
		}
		if ok || login != "" || hdr != "" {
			t.Fatalf("expected spoofed headers to be ignored and stripped, got ok=%v login=%q hdr=%q", ok, login, hdr)
		}
	})

	t.Run("AllowedUsers enforces case-insensitive loopback login", func(t *testing.T) {
		cfg := Config{AllowedUsers: []string{"Alice@Example.com"}}
		mw := AuthMiddleware(cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		// Allowed user from loopback
		reqOK := httptest.NewRequest(http.MethodGet, "/api/consoles", nil)
		reqOK.RemoteAddr = "127.0.0.1:9000"
		reqOK.Header.Set(headerUserLogin, "alice@example.com")
		recOK := httptest.NewRecorder()
		mw.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("allowed loopback user status = %d, want 200", recOK.Code)
		}

		// Disallowed user from loopback
		reqDeny := httptest.NewRequest(http.MethodGet, "/api/consoles", nil)
		reqDeny.RemoteAddr = "127.0.0.1:9000"
		reqDeny.Header.Set(headerUserLogin, "mallory@example.com")
		recDeny := httptest.NewRecorder()
		mw.ServeHTTP(recDeny, reqDeny)
		if recDeny.Code != http.StatusForbidden {
			t.Fatalf("disallowed user status = %d, want 403", recDeny.Code)
		}
		if ct := recDeny.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("403 Content-Type = %q, want application/json", ct)
		}

		// Spoofed allowed user from non-loopback must be rejected with 403
		reqSpoof := httptest.NewRequest(http.MethodGet, "/api/consoles", nil)
		reqSpoof.RemoteAddr = "10.0.0.25:44444"
		reqSpoof.Header.Set(headerUserLogin, "alice@example.com")
		recSpoof := httptest.NewRecorder()
		mw.ServeHTTP(recSpoof, reqSpoof)
		if recSpoof.Code != http.StatusForbidden {
			t.Fatalf("spoofed non-loopback user status = %d, want 403", recSpoof.Code)
		}

		// Missing header from loopback must be rejected with 403
		reqMissing := httptest.NewRequest(http.MethodGet, "/api/consoles", nil)
		reqMissing.RemoteAddr = "127.0.0.1:9000"
		recMissing := httptest.NewRecorder()
		mw.ServeHTTP(recMissing, reqMissing)
		if recMissing.Code != http.StatusForbidden {
			t.Fatalf("missing login status = %d, want 403", recMissing.Code)
		}
	})

	t.Run("WhoIs mode resolves identity, ignores spoofed headers, and enforces AllowedUsers", func(t *testing.T) {
		var login, name, avatar, hdr string
		var ok bool

		cfg := Config{
			AllowedUsers: []string{"alice@example.com"},
			WhoIs: func(_ context.Context, remoteAddr string) (UserIdentity, bool) {
				switch remoteAddr {
				case "100.64.1.10:51234":
					return UserIdentity{
						Login:  "Alice@Example.com",
						Name:   "Alice",
						Avatar: "https://example.com/alice.png",
					}, true
				case "100.64.1.20:51234":
					return UserIdentity{
						Login: "mallory@example.com",
						Name:  "Mallory",
					}, true
				default:
					return UserIdentity{}, false
				}
			},
		}

		mw := AuthMiddleware(cfg, captureHandler(&login, &name, &avatar, &ok, &hdr))

		// Allowed peer succeeds and spoofed headers are stripped even from 127.0.0.1
		reqOK := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		reqOK.RemoteAddr = "100.64.1.10:51234"
		reqOK.Header.Set(headerUserLogin, "spoofed@example.com")
		recOK := httptest.NewRecorder()
		mw.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK {
			t.Fatalf("WhoIs allowed peer status = %d, want 200", recOK.Code)
		}
		if !ok || login != "Alice@Example.com" || name != "Alice" || avatar != "https://example.com/alice.png" || hdr != "" {
			t.Fatalf("unexpected WhoIs context: ok=%v login=%q name=%q avatar=%q hdr=%q", ok, login, name, avatar, hdr)
		}

		// Loopback spoofed header must not bypass WhoIs
		reqSpoof := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		reqSpoof.RemoteAddr = "127.0.0.1:9999"
		reqSpoof.Header.Set(headerUserLogin, "alice@example.com")
		recSpoof := httptest.NewRecorder()
		mw.ServeHTTP(recSpoof, reqSpoof)
		if recSpoof.Code != http.StatusForbidden {
			t.Fatalf("loopback spoof under WhoIs status = %d, want 403", recSpoof.Code)
		}

		// Disallowed WhoIs user must return 403
		reqDeny := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		reqDeny.RemoteAddr = "100.64.1.20:51234"
		recDeny := httptest.NewRecorder()
		mw.ServeHTTP(recDeny, reqDeny)
		if recDeny.Code != http.StatusForbidden {
			t.Fatalf("disallowed WhoIs peer status = %d, want 403", recDeny.Code)
		}
	})
}
