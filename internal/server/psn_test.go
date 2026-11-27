package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"rplay/internal/config"
	"rplay/internal/protocol"
	"rplay/internal/psn"
	"rplay/internal/tailscale"
)

func TestPSNEndpointsAndPersistence(t *testing.T) {
	wantB64, wantNum, _ := psn.EncodeAccountID("1234567890123456789")

	mockSony := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
			_, _ = w.Write([]byte(`{"access_token":"tok-123"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/oauth/token/tok-123":
			_, _ = w.Write([]byte(`{"user_id":"1234567890123456789","online_id":"SignInUser"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/lookup":
			_, _ = w.Write([]byte(`{"encoded_id":"` + wantB64 + `","online_id":"LookupUser"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockSony.Close()

	store, err := config.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	psnClient := psn.NewClient()
	psnClient.TokenURL = mockSony.URL + "/oauth/token"
	psnClient.LookupURL = mockSony.URL + "/lookup"

	handler := NewHandler(Options{
		Store: store,
		PSN:   psnClient,
		TailscaleCfg: tailscale.Config{
			Mode:           "local",
			AllowAnonymous: true,
		},
	})

	// 1. GET /api/psn/login-url returns official Sony OAuth URL
	req := newLocalRequest(http.MethodGet, "/api/psn/login-url", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/psn/login-url status = %d", rec.Code)
	}
	var loginURLResp protocol.PSNLoginURLResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &loginURLResp); err != nil {
		t.Fatalf("decode login-url: %v", err)
	}
	if !strings.Contains(loginURLResp.LoginURL, psn.DefaultClientID) {
		t.Fatalf("unexpected loginUrl: %q", loginURLResp.LoginURL)
	}

	// 2. Fallback to existing console account ID if psn.json not saved yet
	if _, err := store.UpsertConsole(protocol.ConsoleRecord{
		Name:         "PS5",
		Host:         "192.168.1.50",
		Type:         protocol.ConsolePS5,
		PSNAccountID: "AAAAAAAAAAA=",
	}); err != nil {
		t.Fatalf("UpsertConsole failed: %v", err)
	}
	req = newLocalRequest(http.MethodGet, "/api/psn/account", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var fallbackAcc protocol.PSNAccount
	_ = json.Unmarshal(rec.Body.Bytes(), &fallbackAcc)
	if fallbackAcc.PSNAccountID != "AAAAAAAAAAA=" || fallbackAcc.Source != "console" {
		t.Fatalf("expected console fallback account, got %+v", fallbackAcc)
	}

	// 3. POST /api/psn/exchange persists linked account
	body := bytes.NewBufferString(`{"redirectUrl":"https://remoteplay.dl.playstation.net/remoteplay/redirect?code=abc123"}`)
	req = newLocalRequest(http.MethodPost, "/api/psn/exchange", body)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/psn/exchange status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var oauthAcc protocol.PSNAccount
	_ = json.Unmarshal(rec.Body.Bytes(), &oauthAcc)
	if oauthAcc.PSNAccountID != wantB64 || oauthAcc.NumericID != wantNum || oauthAcc.OnlineID != "SignInUser" {
		t.Fatalf("unexpected exchange result: %+v", oauthAcc)
	}

	// 4. GET /api/psn/account returns persisted oauth account
	req = newLocalRequest(http.MethodGet, "/api/psn/account", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var savedAcc protocol.PSNAccount
	_ = json.Unmarshal(rec.Body.Bytes(), &savedAcc)
	if savedAcc.PSNAccountID != wantB64 || savedAcc.Source != "oauth" {
		t.Fatalf("unexpected saved account: %+v", savedAcc)
	}

	// 5. POST /api/psn/lookup resolves and persists username lookup
	body = bytes.NewBufferString(`{"username":"LookupUser"}`)
	req = newLocalRequest(http.MethodPost, "/api/psn/lookup", body)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/psn/lookup status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var lookupAcc protocol.PSNAccount
	_ = json.Unmarshal(rec.Body.Bytes(), &lookupAcc)
	if lookupAcc.PSNAccountID != wantB64 || lookupAcc.OnlineID != "LookupUser" || lookupAcc.Source != "lookup" {
		t.Fatalf("unexpected lookup result: %+v", lookupAcc)
	}

	// 6. Bad redirect URL returns 400
	body = bytes.NewBufferString(`{"redirectUrl":"https://remoteplay.dl.playstation.net/remoteplay/redirect"}`)
	req = newLocalRequest(http.MethodPost, "/api/psn/exchange", body)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing code, got %d", rec.Code)
	}

	// 7. DELETE /api/psn/account clears saved account
	req = newLocalRequest(http.MethodDelete, "/api/psn/account", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/psn/account status = %d", rec.Code)
	}
	if _, ok := store.GetPSNAccount(); ok {
		t.Fatalf("expected saved PSN account cleared from store")
	}
}
