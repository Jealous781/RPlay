package psn

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEncodeAndDecodeAccountID(t *testing.T) {
	// Test unsigned 64-bit value larger than math.MaxInt64
	rawDecimal := "12345678901234567890"
	b64, num, err := EncodeAccountID(rawDecimal)
	if err != nil {
		t.Fatalf("EncodeAccountID failed: %v", err)
	}
	if num != rawDecimal {
		t.Fatalf("numericID = %q, want %q", num, rawDecimal)
	}

	decodedBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(decodedBytes) != 8 {
		t.Fatalf("decoded length = %d, err = %v", len(decodedBytes), err)
	}
	if got := binary.LittleEndian.Uint64(decodedBytes); got != 12345678901234567890 {
		t.Fatalf("LittleEndian uint64 = %d, want 12345678901234567890", got)
	}

	roundTrip, err := DecodeAccountID(b64)
	if err != nil {
		t.Fatalf("DecodeAccountID failed: %v", err)
	}
	if roundTrip != 12345678901234567890 {
		t.Fatalf("DecodeAccountID = %d, want 12345678901234567890", roundTrip)
	}

	// Zero & hex inputs
	zeroB64, _, err := EncodeAccountID("0")
	if err != nil || zeroB64 != "AAAAAAAAAAA=" {
		t.Fatalf("EncodeAccountID(0) = (%q, %v), want AAAAAAAAAAA=", zeroB64, err)
	}
	hexB64, hexNum, err := EncodeAccountID("0x0102030405060708")
	if err != nil {
		t.Fatalf("EncodeAccountID hex failed: %v", err)
	}
	if hexNum != "72623859790382856" {
		t.Fatalf("hexNum = %q", hexNum)
	}
	if uid, err := DecodeAccountID(hexB64); err != nil || uid != 0x0102030405060708 {
		t.Fatalf("hex roundTrip = (%#x, %v)", uid, err)
	}

	if _, err := DecodeAccountID("AAAA"); err == nil {
		t.Fatalf("expected error for non-8-byte Base64")
	}
}

func TestExtractCode(t *testing.T) {
	code, err := ExtractCode("https://remoteplay.dl.playstation.net/remoteplay/redirect?code=v3.abc123XYZ&cid=foo")
	if err != nil || code != "v3.abc123XYZ" {
		t.Fatalf("ExtractCode full URL = (%q, %v)", code, err)
	}

	raw, err := ExtractCode("v3.rawAuthCode99")
	if err != nil || raw != "v3.rawAuthCode99" {
		t.Fatalf("ExtractCode raw code = (%q, %v)", raw, err)
	}

	// Reject accidentally pasted sign-in URL
	_, err = ExtractCode(NewClient().LoginURL())
	var valErr *ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for authorize URL, got %v", err)
	}

	// Reject OAuth error param
	_, err = ExtractCode("https://remoteplay.dl.playstation.net/remoteplay/redirect?error=access_denied&error_description=User%20cancelled")
	if err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("expected OAuth error message, got %v", err)
	}
}

func TestExchangeRedirectSuccessAndExpiredCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != DefaultClientID || pass != DefaultClientSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		if r.Method == http.MethodPost && r.URL.Path == "/oauth/token" {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm: %v", err)
			}
			switch r.Form.Get("code") {
			case "valid-code":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"secret-tok-123","refresh_token":"never-saved"}`))
			case "expired-code":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"code expired"}`))
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}

		if r.Method == http.MethodGet && r.URL.Path == "/oauth/token/secret-tok-123" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"user_id":"1234567890123456789","online_id":"PlayerOne"}`))
			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	client := NewClient()
	client.TokenURL = srv.URL + "/oauth/token"

	acc, err := client.ExchangeRedirect(
		context.Background(),
		"https://remoteplay.dl.playstation.net/remoteplay/redirect?code=valid-code",
	)
	if err != nil {
		t.Fatalf("ExchangeRedirect failed: %v", err)
	}

	wantB64, wantNum, _ := EncodeAccountID("1234567890123456789")
	if acc.PSNAccountID != wantB64 || acc.NumericID != wantNum {
		t.Fatalf("got (%q, %q), want (%q, %q)", acc.PSNAccountID, acc.NumericID, wantB64, wantNum)
	}
	if acc.OnlineID != "PlayerOne" || acc.Source != "oauth" {
		t.Fatalf("unexpected metadata: %+v", acc)
	}

	_, err = client.ExchangeRedirect(
		context.Background(),
		"https://remoteplay.dl.playstation.net/remoteplay/redirect?code=expired-code",
	)
	var valErr *ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for invalid_grant, got %v", err)
	}
}

func TestLookupUsername(t *testing.T) {
	wantB64, wantNum, _ := EncodeAccountID("987654321098765432")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("username") {
		case "PublicPlayer":
			_, _ = w.Write([]byte(`{"encoded_id":"` + wantB64 + `","online_id":"PublicPlayer"}`))
		case "NumericOnly":
			_, _ = w.Write([]byte(`{"account_id":"` + wantNum + `"}`))
		case "PrivateUser":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"User not found or profile private"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := NewClient()
	client.LookupURL = srv.URL

	acc, err := client.LookupUsername(context.Background(), "PublicPlayer")
	if err != nil {
		t.Fatalf("LookupUsername PublicPlayer failed: %v", err)
	}
	if acc.PSNAccountID != wantB64 || acc.NumericID != wantNum || acc.Source != "lookup" {
		t.Fatalf("unexpected lookup result: %+v", acc)
	}

	accNum, err := client.LookupUsername(context.Background(), "NumericOnly")
	if err != nil {
		t.Fatalf("LookupUsername NumericOnly failed: %v", err)
	}
	if accNum.PSNAccountID != wantB64 || accNum.OnlineID != "NumericOnly" {
		t.Fatalf("unexpected numeric fallback result: %+v", accNum)
	}

	_, err = client.LookupUsername(context.Background(), "PrivateUser")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for private user, got %v", err)
	}

	_, err = client.LookupUsername(context.Background(), "bad user!")
	var valErr *ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for bad username, got %v", err)
	}
}
