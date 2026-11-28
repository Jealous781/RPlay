package server

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestSpeedtestStreamsRequestedBytes(t *testing.T) {
	handler, _ := newTestHandler(t, nil)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newLocalRequest(http.MethodGet, "/api/speedtest?bytes=2048", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if rec.Body.Len() != 2048 {
		t.Fatalf("body length = %d, want 2048", rec.Body.Len())
	}
	if got := rec.Header().Get("Content-Length"); got != "2048" {
		t.Fatalf("Content-Length = %q, want 2048", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

func TestSpeedtestDefaultsToEmptyBody(t *testing.T) {
	handler, _ := newTestHandler(t, nil)

	for _, target := range []string{
		"/api/speedtest",
		"/api/speedtest?bytes=abc",
		"/api/speedtest?bytes=-5",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want %d", target, rec.Code, http.StatusOK)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("%s: body length = %d, want 0", target, rec.Body.Len())
		}
	}
}

func TestSpeedtestCapsLargeRequests(t *testing.T) {
	handler, _ := newTestHandler(t, nil)

	req := newLocalRequest(http.MethodGet, "/api/speedtest?bytes=999999999999", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	want := strconv.Itoa(speedtestMaxBytes)
	if got := rec.Header().Get("Content-Length"); got != want {
		t.Fatalf("Content-Length = %q, want %q", got, want)
	}
}
