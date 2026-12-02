package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	publicCookie      = "__Host-rplay-session"
	publicSessionTTL  = 12 * time.Hour
	maxPublicSessions = 32
)

type publicSession struct {
	context.Context
	cancel context.CancelFunc
}

type publicSessionKey struct{}

// PublicLogin protects a single HTTPS origin using a deployment password.
// The reverse proxy must preserve Host and protect the connection to RPlay.
type PublicLogin struct {
	origin   string
	host     string
	password [sha256.Size]byte

	mu       sync.Mutex
	sessions map[string]publicSession
	attempts int
	refillAt time.Time
}

func NewPublicLogin(origin, password string) (*PublicLogin, error) {
	origin = strings.TrimSuffix(strings.TrimSpace(origin), "/")
	if err := ValidateOrigin(origin); err != nil {
		return nil, err
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.Port() == "443" ||
		u.ForceQuery || strings.ToLower(u.Host) != u.Host || origin != "https://"+u.Host {
		return nil, errors.New("public origin must be a canonical HTTPS origin, such as https://play.example.com")
	}
	if len(password) < 16 || len(password) > 256 || strings.ContainsAny(password, "\r\n") {
		return nil, errors.New("public login requires a single-line password of 16–256 bytes")
	}
	return &PublicLogin{
		origin: origin, host: u.Host, password: sha256.Sum256([]byte(password)),
		sessions: make(map[string]publicSession), attempts: 5,
	}, nil
}

func (login *PublicLogin) session(r *http.Request) (publicSession, bool) {
	cookie, err := r.Cookie(publicCookie)
	if err != nil {
		return publicSession{}, false
	}
	login.mu.Lock()
	defer login.mu.Unlock()
	session, ok := login.sessions[cookie.Value]
	return session, ok && session.Err() == nil
}

// Rate-limit the installation as a whole. Behind a third-party tunnel the
// socket address is shared, and request-supplied client-IP headers are untrusted.
func (login *PublicLogin) allowAttempt(now time.Time) bool {
	const refill = 10 * time.Second
	login.mu.Lock()
	defer login.mu.Unlock()
	if login.refillAt.IsZero() {
		login.refillAt = now
	}
	if elapsed := now.Sub(login.refillAt) / refill; elapsed > 0 {
		login.attempts = min(5, login.attempts+int(elapsed))
		login.refillAt = login.refillAt.Add(elapsed * refill)
	}
	if login.attempts == 0 {
		return false
	}
	login.attempts--
	return true
}

func (login *PublicLogin) issueSession() (string, bool) {
	login.mu.Lock()
	defer login.mu.Unlock()
	for key, session := range login.sessions {
		if session.Err() != nil {
			delete(login.sessions, key)
		}
	}
	if len(login.sessions) >= maxPublicSessions {
		return "", false
	}
	var random [32]byte
	_, _ = rand.Read(random[:])
	key := base64.RawURLEncoding.EncodeToString(random[:])
	ctx, cancel := context.WithTimeout(context.Background(), publicSessionTTL)
	login.sessions[key] = publicSession{Context: ctx, cancel: cancel}
	return key, true
}

func setPublicCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: publicCookie, Value: value, Path: "/", MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>登录 RPlay</title>
<h1>登录 RPlay</h1>
{{if .}}<p role="alert">{{.}}</p>{{end}}
<form action="/login" method="post">
  <label for="password">访问密码</label>
  <input id="password" name="password" type="password" required autocomplete="current-password" maxlength="256">
  <button type="submit">登录</button>
</form>
</html>`))

func renderLogin(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; form-action 'self'")
	w.WriteHeader(status)
	_ = loginPage.Execute(w, message)
}

func (login *PublicLogin) signIn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if _, ok := login.session(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if r.Method == http.MethodGet {
		renderLogin(w, http.StatusOK, "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		renderLogin(w, http.StatusBadRequest, "无法读取登录表单。")
		return
	}
	if !login.allowAttempt(time.Now()) {
		w.Header().Set("Retry-After", "10")
		renderLogin(w, http.StatusTooManyRequests, "尝试次数过多，请稍后再试。")
		return
	}
	digest := sha256.Sum256([]byte(r.PostForm.Get("password")))
	if subtle.ConstantTimeCompare(digest[:], login.password[:]) != 1 {
		renderLogin(w, http.StatusUnauthorized, "访问密码错误。")
		return
	}
	key, ok := login.issueSession()
	if !ok {
		renderLogin(w, http.StatusServiceUnavailable, "会话数量已达上限，请退出其他会话后重试。")
		return
	}
	setPublicCookie(w, key, int(publicSessionTTL.Seconds()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (login *PublicLogin) signOut(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(publicCookie); err == nil {
		login.mu.Lock()
		if session, ok := login.sessions[cookie.Value]; ok {
			session.cancel()
			delete(login.sessions, cookie.Value)
		}
		login.mu.Unlock()
	}
	w.Header().Set("Cache-Control", "no-store")
	setPublicCookie(w, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (login *PublicLogin) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, login.host) {
			writeError(w, http.StatusForbidden, "invalid public Host")
			return
		}
		isAPI := strings.HasPrefix(r.URL.Path, "/api/")
		isWS := strings.HasPrefix(r.URL.Path, "/ws/")
		if isAPI || isWS {
			w.Header().Set("Cache-Control", "no-store")
		}
		if (isWS || (r.Method != http.MethodGet && r.Method != http.MethodHead)) && r.Header.Get("Origin") != login.origin {
			writeError(w, http.StatusForbidden, "invalid public Origin")
			return
		}
		switch {
		case r.URL.Path == "/login" && (r.Method == http.MethodGet || r.Method == http.MethodPost):
			login.signIn(w, r)
			return
		case r.URL.Path == "/logout" && r.Method == http.MethodPost:
			login.signOut(w, r)
			return
		}
		session, ok := login.session(r)
		if !ok {
			w.Header().Set("Cache-Control", "no-store")
			if isAPI || isWS {
				writeError(w, http.StatusUnauthorized, "登录已失效，请重新登录。")
			} else {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			}
			return
		}
		if isWS {
			ctx, cancel := context.WithCancel(context.WithValue(r.Context(), publicSessionKey{}, session.Context))
			defer cancel()
			stop := context.AfterFunc(session, cancel)
			defer stop()
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}
