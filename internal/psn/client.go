package psn

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"rplay/internal/protocol"
)

const (
	// Sony Remote Play OAuth client credentials matching upstream chiaki-ng.
	DefaultClientID     = "ba495a24-818c-472b-b12d-ff231c1b5745"
	DefaultClientSecret = "mvaiZkRsAsI1IBkY"
	DefaultAuthURL      = "https://auth.api.sonyentertainmentnetwork.com/2.0/oauth/authorize"
	DefaultTokenURL     = "https://auth.api.sonyentertainmentnetwork.com/2.0/oauth/token"
	DefaultRedirectURI  = "https://remoteplay.dl.playstation.net/remoteplay/redirect"
	DefaultLookupURL    = "https://psn.flipscreen.games/search.php"
)

// ErrNotFound indicates a PSN Online ID lookup did not resolve an account.
var ErrNotFound = errors.New("psn account not found")

// ValidationError indicates client-supplied input failed validation.
type ValidationError struct {
	Msg string
}

func (e *ValidationError) Error() string {
	return e.Msg
}

// Client resolves 8-byte Base64 PSN Account IDs via official Sony OAuth or public username lookup.
type Client struct {
	HTTPClient   *http.Client
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
	RedirectURI  string
	LookupURL    string
}

// NewClient constructs a PSN Account ID helper with production defaults.
func NewClient() *Client {
	return &Client{
		HTTPClient:   &http.Client{Timeout: 12 * time.Second},
		ClientID:     DefaultClientID,
		ClientSecret: DefaultClientSecret,
		AuthURL:      DefaultAuthURL,
		TokenURL:     DefaultTokenURL,
		RedirectURI:  DefaultRedirectURI,
		LookupURL:    DefaultLookupURL,
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 12 * time.Second}
}

// LoginURL returns Sony's official Remote Play OAuth sign-in URL.
func (c *Client) LoginURL() string {
	return fmt.Sprintf(
		"%s?service_entity=urn:service-entity:psn&response_type=code&client_id=%s&redirect_uri=%s&scope=psn:clientapp&request_locale=en_US&ui=pr&service_logo=ps&layout_type=popup&smcid=remoteplay&prompt=always&PlatformPrivacyWs1=minimal&",
		c.AuthURL,
		url.QueryEscape(c.ClientID),
		c.RedirectURI,
	)
}

// EncodeAccountID parses a decimal or 0x-hex 64-bit unsigned PSN account ID and returns its
// 8-byte little-endian Base64 representation alongside the normalized decimal string.
func EncodeAccountID(raw string) (string, string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "", "", &ValidationError{Msg: "account id is empty"}
	}
	if strings.HasPrefix(cleaned, "0X") {
		cleaned = "0x" + cleaned[2:]
	}

	uid, err := strconv.ParseUint(cleaned, 0, 64)
	if err != nil {
		return "", "", &ValidationError{Msg: "invalid 64-bit numeric PSN account id"}
	}

	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uid)
	return base64.StdEncoding.EncodeToString(buf[:]), strconv.FormatUint(uid, 10), nil
}

// DecodeAccountID validates and decodes an 8-byte little-endian Base64 PSN account ID.
func DecodeAccountID(base64ID string) (uint64, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(base64ID))
	if err != nil {
		return 0, &ValidationError{Msg: "invalid Base64 PSN account id"}
	}
	if len(raw) != 8 {
		return 0, &ValidationError{Msg: fmt.Sprintf("decoded PSN account id must be 8 bytes, got %d", len(raw))}
	}
	return binary.LittleEndian.Uint64(raw), nil
}

// ExtractCode extracts the OAuth authorization code from Sony's final redirect URL or accepts a raw code.
func ExtractCode(redirectOrCode string) (string, error) {
	s := strings.TrimSpace(redirectOrCode)
	s = strings.Trim(s, `"'`)
	s = strings.TrimSpace(s)
	if s == "" {
		return "", &ValidationError{Msg: "paste the PlayStation redirect URL or authorization code"}
	}

	if strings.Contains(s, "://") || strings.Contains(s, "?") || strings.Contains(s, "code=") || strings.Contains(s, "error=") {
		var q url.Values
		var parsedHost string

		if strings.Contains(s, "://") || strings.Contains(s, "?") {
			u, err := url.Parse(s)
			if err != nil {
				return "", &ValidationError{Msg: "invalid redirect URL format"}
			}
			parsedHost = strings.ToLower(u.Host)
			q = u.Query()
			if q.Get("code") == "" && q.Get("error") == "" && u.Fragment != "" {
				if fragQ, fragErr := url.ParseQuery(u.Fragment); fragErr == nil {
					q = fragQ
				}
			}
		} else {
			var err error
			q, err = url.ParseQuery(s)
			if err != nil {
				return "", &ValidationError{Msg: "invalid redirect query string"}
			}
		}

		if oauthErr := strings.TrimSpace(q.Get("error")); oauthErr != "" {
			if desc := strings.TrimSpace(q.Get("error_description")); desc != "" {
				return "", &ValidationError{Msg: fmt.Sprintf("PlayStation sign-in returned error %q: %s", oauthErr, desc)}
			}
			return "", &ValidationError{Msg: fmt.Sprintf("PlayStation sign-in returned error %q", oauthErr)}
		}

		code := strings.TrimSpace(q.Get("code"))
		if code == "" {
			if strings.EqualFold(q.Get("response_type"), "code") ||
				strings.Contains(parsedHost, "sonyentertainmentnetwork.com") ||
				strings.Contains(parsedHost, "ca.account.sony.com") {
				return "", &ValidationError{
					Msg: "that looks like the PlayStation sign-in page URL rather than the final redirect URL — finish signing in until you reach the blank 'redirect' page, then copy that page's URL",
				}
			}
			return "", &ValidationError{Msg: "redirect URL does not contain a 'code' parameter"}
		}
		return code, nil
	}

	if strings.ContainsAny(s, " \t\r\n") || len(s) < 4 {
		return "", &ValidationError{Msg: "paste the full redirect URL shown after PlayStation sign-in"}
	}
	return s, nil
}

// ExchangeRedirect exchanges Sony's Remote Play redirect URL (or authorization code) for an 8-byte
// Base64 PSN Account ID. Temporary OAuth tokens are discarded immediately and never persisted.
func (c *Client) ExchangeRedirect(ctx context.Context, redirectOrCode string) (protocol.PSNAccount, error) {
	code, err := ExtractCode(redirectOrCode)
	if err != nil {
		return protocol.PSNAccount{}, err
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.RedirectURI)

	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return protocol.PSNAccount{}, err
	}
	tokenReq.SetBasicAuth(c.ClientID, c.ClientSecret)
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")

	tokenResp, err := c.httpClient().Do(tokenReq)
	if err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("contact PlayStation OAuth token endpoint: %w", err)
	}
	defer tokenResp.Body.Close()

	tokenBody, err := io.ReadAll(io.LimitReader(tokenResp.Body, 1<<20))
	if err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("read PlayStation OAuth token response: %w", err)
	}

	var tokenPayload struct {
		AccessToken      string `json:"access_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(tokenBody, &tokenPayload)

	if tokenResp.StatusCode != http.StatusOK || strings.TrimSpace(tokenPayload.AccessToken) == "" {
		if strings.EqualFold(tokenPayload.Error, "invalid_grant") {
			return protocol.PSNAccount{}, &ValidationError{
				Msg: "PlayStation authorization code expired or already used — click Open PlayStation Sign-In again and paste the new redirect URL immediately",
			}
		}
		if tokenPayload.ErrorDescription != "" {
			return protocol.PSNAccount{}, fmt.Errorf("PlayStation OAuth error (%s): %s", tokenPayload.Error, tokenPayload.ErrorDescription)
		}
		if tokenPayload.Error != "" {
			return protocol.PSNAccount{}, fmt.Errorf("PlayStation OAuth error: %s", tokenPayload.Error)
		}
		return protocol.PSNAccount{}, fmt.Errorf("PlayStation OAuth token request failed (HTTP %d)", tokenResp.StatusCode)
	}

	infoURL := strings.TrimRight(c.TokenURL, "/") + "/" + url.PathEscape(tokenPayload.AccessToken)
	infoReq, err := http.NewRequestWithContext(ctx, http.MethodGet, infoURL, nil)
	if err != nil {
		return protocol.PSNAccount{}, err
	}
	infoReq.SetBasicAuth(c.ClientID, c.ClientSecret)
	infoReq.Header.Set("Accept", "application/json")

	infoResp, err := c.httpClient().Do(infoReq)
	if err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("fetch PlayStation account info: %w", err)
	}
	defer infoResp.Body.Close()

	infoBody, err := io.ReadAll(io.LimitReader(infoResp.Body, 1<<20))
	if err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("read PlayStation account info: %w", err)
	}

	if infoResp.StatusCode != http.StatusOK {
		return protocol.PSNAccount{}, fmt.Errorf("PlayStation account info request failed (HTTP %d)", infoResp.StatusCode)
	}

	var infoPayload struct {
		UserID   json.RawMessage `json:"user_id"`
		OnlineID string          `json:"online_id"`
	}
	if err := json.Unmarshal(infoBody, &infoPayload); err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("decode PlayStation account info: %w", err)
	}

	rawUserID := parseJSONScalar(infoPayload.UserID)
	b64ID, numericID, err := EncodeAccountID(rawUserID)
	if err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("PlayStation response missing valid user_id: %w", err)
	}

	return protocol.PSNAccount{
		PSNAccountID: b64ID,
		NumericID:    numericID,
		OnlineID:     strings.TrimSpace(infoPayload.OnlineID),
		Source:       "oauth",
		UpdatedAt:    time.Now().UTC(),
	}, nil
}

// LookupUsername resolves a public PSN Online ID into its 8-byte Base64 Account ID.
func (c *Client) LookupUsername(ctx context.Context, username string) (protocol.PSNAccount, error) {
	clean := strings.TrimSpace(username)
	if err := validatePSNUsername(clean); err != nil {
		return protocol.PSNAccount{}, err
	}

	lookupURL := c.LookupURL + "?username=" + url.QueryEscape(clean)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, lookupURL, nil)
	if err != nil {
		return protocol.PSNAccount{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "RPlay/1.0")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("PSN lookup request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("read PSN lookup response: %w", err)
	}

	var payload struct {
		EncodedID   string          `json:"encoded_id"`
		EncodedAlt  string          `json:"encodedId"`
		UserID      json.RawMessage `json:"user_id"`
		AccountID   json.RawMessage `json:"account_id"`
		AccountAlt  json.RawMessage `json:"accountId"`
		OnlineID    string          `json:"online_id"`
		OnlineAlt   string          `json:"onlineId"`
		Username    string          `json:"username"`
		Error       string          `json:"error"`
		Message     string          `json:"message"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return protocol.PSNAccount{}, fmt.Errorf("decode PSN lookup response (HTTP %d): %w", resp.StatusCode, err)
	}

	errMsg := firstNonEmpty(payload.Error, payload.Message)
	encoded := firstNonEmpty(payload.EncodedID, payload.EncodedAlt)
	rawNumeric := firstNonEmpty(
		parseJSONScalar(payload.UserID),
		parseJSONScalar(payload.AccountID),
		parseJSONScalar(payload.AccountAlt),
	)

	if errMsg != "" || (resp.StatusCode != http.StatusOK && encoded == "" && rawNumeric == "") {
		detail := errMsg
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return protocol.PSNAccount{}, fmt.Errorf(
			"%w: %s (if your PSN profile privacy hides search results, use PlayStation Sign-In instead)",
			ErrNotFound,
			detail,
		)
	}

	var numericID string
	if encoded != "" {
		uid, decErr := DecodeAccountID(encoded)
		if decErr != nil {
			return protocol.PSNAccount{}, fmt.Errorf("invalid encoded_id returned by lookup service: %w", decErr)
		}
		encoded = strings.TrimSpace(encoded)
		numericID = strconv.FormatUint(uid, 10)
	} else if rawNumeric != "" {
		var encErr error
		encoded, numericID, encErr = EncodeAccountID(rawNumeric)
		if encErr != nil {
			return protocol.PSNAccount{}, fmt.Errorf("invalid numeric id returned by lookup service: %w", encErr)
		}
	} else {
		return protocol.PSNAccount{}, fmt.Errorf(
			"%w: lookup response contained no encoded_id or account_id (use PlayStation Sign-In instead)",
			ErrNotFound,
		)
	}

	onlineID := firstNonEmpty(payload.OnlineID, payload.OnlineAlt, payload.Username, clean)

	return protocol.PSNAccount{
		PSNAccountID: encoded,
		NumericID:    numericID,
		OnlineID:     onlineID,
		Source:       "lookup",
		UpdatedAt:    time.Now().UTC(),
	}, nil
}

func validatePSNUsername(username string) error {
	if username == "" {
		return &ValidationError{Msg: "PSN username is required"}
	}
	if len(username) > 32 {
		return &ValidationError{Msg: "PSN username must be 32 characters or fewer"}
	}
	for i := 0; i < len(username); i++ {
		ch := username[i]
		isValid := (ch >= 'a' && ch <= 'z') ||
			(ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '_' ||
			ch == '-'
		if !isValid {
			return &ValidationError{Msg: "PSN username may only contain letters, numbers, underscores, and hyphens"}
		}
	}
	return nil
}

func parseJSONScalar(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		return strings.TrimSpace(asStr)
	}
	return trimmed
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
