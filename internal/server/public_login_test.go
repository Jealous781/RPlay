package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	testPublicOrigin   = "https://play.example.com"
	testPublicPassword = "test-password-only-93b84a"
)

func publicRequest(handler http.Handler, method, target, origin string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestPublicLoginProtectsAPIAndSignaling(t *testing.T) {
	login, err := NewPublicLogin(testPublicOrigin, testPublicPassword)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(Options{
		PublicLogin: login, AllowedHosts: []string{"play.example.com"}, AllowedOrigins: []string{testPublicOrigin},
		DirectUDP: true, STUNServers: []string{"stun:example.com:3478"},
	})
	api := testPublicOrigin + "/api/health"
	ws := testPublicOrigin + "/ws/session/console"
	loginURL := testPublicOrigin + "/login"
	form := url.Values{"password": {testPublicPassword}}

	if res := publicRequest(handler, http.MethodGet, testPublicOrigin+"/", "", nil, nil); res.Code != 303 || res.Header().Get("Location") != "/login" {
		t.Fatalf("anonymous page: HTTP %d", res.Code)
	}
	for _, target := range []string{api, ws} {
		if res := publicRequest(handler, http.MethodGet, target, testPublicOrigin, nil, nil); res.Code != 401 {
			t.Fatalf("anonymous request to %s: HTTP %d", target, res.Code)
		}
	}
	if res := publicRequest(handler, http.MethodPost, loginURL, "https://different.example.net", form, nil); res.Code != 403 {
		t.Fatalf("cross-origin login: HTTP %d", res.Code)
	}
	if res := publicRequest(handler, http.MethodPost, loginURL, testPublicOrigin, url.Values{"password": {"wrong"}}, nil); res.Code != 401 {
		t.Fatalf("wrong password: HTTP %d", res.Code)
	}

	res := publicRequest(handler, http.MethodPost, loginURL, testPublicOrigin, form, nil)
	cookies := res.Result().Cookies()
	if res.Code != 303 || len(cookies) != 1 {
		t.Fatalf("login: HTTP %d, cookies %d", res.Code, len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != publicCookie || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Domain != "" || cookie.Path != "/" {
		t.Fatal("session cookie is missing security attributes")
	}
	if res := publicRequest(handler, http.MethodGet, api, "", nil, cookie); res.Code != 200 ||
		res.Header().Get("Cache-Control") != "no-store" || !strings.Contains(res.Body.String(), "stun:example.com:3478") {
		t.Fatalf("authenticated ICE configuration: HTTP %d, %s", res.Code, res.Body)
	}
	if res := publicRequest(handler, http.MethodGet, testPublicOrigin+"/api/speedtest?bytes=32", "", nil, cookie); res.Code != 404 {
		t.Fatalf("direct mode speed test: HTTP %d", res.Code)
	}
	if res := publicRequest(handler, http.MethodGet, "https://198.51.100.11/api/health", "", nil, cookie); res.Code != 403 {
		t.Fatalf("wrong Host on tunnel origin: HTTP %d", res.Code)
	}
	if res := publicRequest(handler, http.MethodGet, ws, "https://different.example.net", nil, cookie); res.Code != 403 {
		t.Fatalf("cross-origin WebSocket: HTTP %d", res.Code)
	}
	req := httptest.NewRequest(http.MethodGet, api, nil)
	req.AddCookie(cookie)
	session, ok := login.session(req)
	if !ok {
		t.Fatal("session is missing")
	}
	if res := publicRequest(handler, http.MethodPost, testPublicOrigin+"/logout", testPublicOrigin, nil, cookie); res.Code != 303 {
		t.Fatalf("logout: HTTP %d", res.Code)
	}
	if session.Err() == nil {
		t.Fatal("logout did not cancel the session used by open WebSockets")
	}
	if res := publicRequest(handler, http.MethodGet, api, "", nil, cookie); res.Code != 401 {
		t.Fatalf("replayed cookie after logout: HTTP %d", res.Code)
	}
}

func TestPublicLoginRateLimit(t *testing.T) {
	login, err := NewPublicLogin(testPublicOrigin, testPublicPassword)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for range 5 {
		if !login.allowAttempt(now) {
			t.Fatal("rate limit exhausted prematurely")
		}
	}
	if login.allowAttempt(now.Add(9*time.Second)) || !login.allowAttempt(now.Add(10*time.Second)) {
		t.Fatal("rate limit did not refill within its configured window")
	}
}
