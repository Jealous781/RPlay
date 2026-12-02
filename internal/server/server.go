package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"rplay/internal/config"
	"rplay/internal/protocol"
	"rplay/internal/psn"
	"rplay/internal/remoteplay"
	"rplay/internal/tailscale"
	"rplay/internal/webrtc"
	"rplay/web"
)

const discoverTimeout = 3 * time.Second

// Options configures the HTTP API, WebSocket signaling, and static SPA handler.
type Options struct {
	Version string
	// SourceURL is where users can get the source code of this build.
	SourceURL       string
	Store           *config.Store
	Engine          remoteplay.Engine
	WebRTC          *webrtc.Manager
	PSN             *psn.Client
	TailscaleCfg    tailscale.Config
	TailscaleStatus protocol.TailscaleStatus
	WebDir          string
	// AllowedHosts lists extra Host header names served beyond IP literals,
	// single-label names and private suffixes (see hostPolicy).
	AllowedHosts []string
	// AllowedOrigins lists extra browser origins (scheme://host[:port]) trusted for
	// state-changing requests and WebSocket upgrades, for reverse proxies that
	// rewrite the Host header.
	AllowedOrigins []string
	DirectUDP      bool
	STUNServers    []string
	PublicLogin    *PublicLogin
}

type server struct {
	opts     Options
	psn      *psn.Client
	staticFS fs.FS
	hosts    *hostPolicy
	presence *presence
	waker    *waker
	// buildID fingerprints the served web app (see HealthResponse.Build).
	buildID string
}

// NewHandler constructs the HTTP handler for the RPlay API, WebSocket signaling,
// and embedded or disk-backed SPA assets, wrapped in Tailscale auth middleware.
func NewHandler(opts Options) http.Handler {
	if opts.Version == "" {
		opts.Version = "dev"
	}

	psnClient := opts.PSN
	if psnClient == nil {
		psnClient = psn.NewClient()
	}

	var staticFS fs.FS
	if opts.WebDir != "" {
		staticFS = os.DirFS(opts.WebDir)
	} else {
		sub, err := fs.Sub(web.DistFS, "dist")
		if err == nil {
			staticFS = sub
		}
	}

	// The detected tailnet name is always served, which covers Headscale
	// deployments whose base domain is not under ts.net.
	allowedHosts := append([]string{opts.TailscaleStatus.Hostname}, opts.AllowedHosts...)

	s := &server{
		opts:     opts,
		psn:      psnClient,
		staticFS: staticFS,
		hosts:    newHostPolicy(allowedHosts...),
		presence: newPresence(opts.Engine, opts.Store),
	}
	if s.presence != nil {
		s.waker = newWaker(s.presence)
	}
	if staticFS != nil {
		// index.html names the content-hashed bundles, so it changes whenever
		// any part of the web app does.
		if index, err := fs.ReadFile(staticFS, "index.html"); err == nil {
			sum := sha256.Sum256(index)
			s.buildID = hex.EncodeToString(sum[:6])
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/speedtest", s.handleSpeedtest)
	mux.HandleFunc("GET /api/psn/account", s.handleGetPSNAccount)
	mux.HandleFunc("DELETE /api/psn/account", s.handleClearPSNAccount)
	mux.HandleFunc("GET /api/psn/login-url", s.handlePSNLoginURL)
	mux.HandleFunc("POST /api/psn/exchange", s.handlePSNExchange)
	mux.HandleFunc("POST /api/psn/lookup", s.handlePSNLookup)
	mux.HandleFunc("GET /api/consoles", s.handleListConsoles)
	mux.HandleFunc("POST /api/consoles/discover", s.handleDiscoverConsoles)
	mux.HandleFunc("POST /api/consoles/manual", s.handleManualConsole)
	mux.HandleFunc("POST /api/consoles/register", s.handleRegisterConsole)
	mux.HandleFunc("DELETE /api/consoles/{id}", s.handleDeleteConsole)
	mux.HandleFunc("POST /api/consoles/{id}/wake", s.handleWakeConsole)
	mux.HandleFunc("POST /api/consoles/{id}/awake", s.handleEnsureAwake)
	mux.HandleFunc("GET /api/profiles", s.handleListProfiles)
	mux.HandleFunc("PUT /api/profiles", s.handleReplaceProfiles)
	mux.HandleFunc("PUT /api/profiles/{id}", s.handleUpsertProfile)
	mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	mux.HandleFunc("GET /ws/session/{id}", s.handleSessionWS)
	mux.HandleFunc("GET /", s.handleStatic)

	// Reject state-changing requests that a browser sends from another site.
	// Safe methods pass through; the WebSocket upgrade checks Origin itself.
	crossOrigin := http.NewCrossOriginProtection()
	for _, origin := range opts.AllowedOrigins {
		if err := ValidateOrigin(origin); err != nil {
			continue
		}
		_ = crossOrigin.AddTrustedOrigin(strings.TrimSuffix(strings.TrimSpace(origin), "/"))
	}
	crossOrigin.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusForbidden, "cross-origin request rejected")
	}))

	var handler http.Handler = mux
	if opts.PublicLogin != nil {
		handler = opts.PublicLogin.protect(handler)
	} else {
		handler = tailscale.AuthMiddleware(opts.TailscaleCfg, handler)
	}
	handler = crossOrigin.Handler(handler)
	handler = s.guardHost(handler)
	return securityHeaders(handler)
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ts := s.opts.TailscaleStatus
	if ts.Mode == "" {
		ts.Mode = "local"
	}
	if login, name, avatar, ok := tailscale.UserFromContext(r.Context()); ok {
		ts.UserLogin = login
		ts.UserName = name
		ts.AvatarURL = avatar
		if login != "" {
			ts.Detected = true
		}
	}

	engineName := ""
	if s.opts.Engine != nil {
		engineName = s.opts.Engine.Name()
	}

	writeJSON(w, http.StatusOK, protocol.HealthResponse{
		OK:          true,
		Version:     s.opts.Version,
		Build:       s.buildID,
		Engine:      engineName,
		License:     "AGPL-3.0-only WITH openssl-exception",
		SourceURL:   s.opts.SourceURL,
		Tailscale:   ts,
		DirectUDP:   s.opts.DirectUDP,
		STUNServers: s.opts.STUNServers,
		PublicLogin: s.opts.PublicLogin != nil,
	})
}

// speedtestMaxBytes caps a single dashboard speed-test download.
const speedtestMaxBytes = 32 << 20

// handleSpeedtest streams a capped amount of zeroes so the dashboard can
// measure the server → device link while no stream is running.
func (s *server) handleSpeedtest(w http.ResponseWriter, r *http.Request) {
	if s.opts.DirectUDP {
		http.NotFound(w, r)
		return
	}
	n, err := strconv.ParseInt(strings.TrimSpace(r.URL.Query().Get("bytes")), 10, 64)
	if err != nil || n < 0 {
		n = 0
	}
	if n > speedtestMaxBytes {
		n = speedtestMaxBytes
	}

	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Type", "application/octet-stream")
	header.Set("Content-Length", strconv.FormatInt(n, 10))
	if n == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}

	// The body is never inspected by the client; zeroes keep the test cheap.
	buf := make([]byte, 64<<10)
	for n > 0 {
		chunk := int64(len(buf))
		if n < chunk {
			chunk = n
		}
		if _, err := w.Write(buf[:chunk]); err != nil {
			return
		}
		n -= chunk
	}
}

func (s *server) handleGetPSNAccount(w http.ResponseWriter, _ *http.Request) {
	if s.opts.Store != nil {
		if acc, ok := s.opts.Store.GetPSNAccount(); ok {
			writeJSON(w, http.StatusOK, acc)
			return
		}
		consoles := s.opts.Store.ListConsoles()
		for i := len(consoles) - 1; i >= 0; i-- {
			if id := strings.TrimSpace(consoles[i].PSNAccountID); id != "" {
				writeJSON(w, http.StatusOK, protocol.PSNAccount{
					PSNAccountID: id,
					Source:       "console",
				})
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, protocol.PSNAccount{})
}

func (s *server) handleClearPSNAccount(w http.ResponseWriter, _ *http.Request) {
	if s.opts.Store != nil {
		if err := s.opts.Store.ClearPSNAccount(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to clear saved PSN account: "+err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handlePSNLoginURL(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, protocol.PSNLoginURLResponse{
		LoginURL:       s.psn.LoginURL(),
		RedirectPrefix: s.psn.RedirectURI,
	})
}

func (s *server) handlePSNExchange(w http.ResponseWriter, r *http.Request) {
	var req protocol.PSNExchangeRequest
	if !readJSON(w, r, &req) {
		return
	}

	acc, err := s.psn.ExchangeRedirect(r.Context(), req.RedirectURL)
	if err != nil {
		var valErr *psn.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	if s.opts.Store != nil {
		if saveErr := s.opts.Store.SavePSNAccount(acc); saveErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to save PSN account: "+saveErr.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, acc)
}

func (s *server) handlePSNLookup(w http.ResponseWriter, r *http.Request) {
	var req protocol.PSNLookupRequest
	if !readJSON(w, r, &req) {
		return
	}

	acc, err := s.psn.LookupUsername(r.Context(), req.Username)
	if err != nil {
		var valErr *psn.ValidationError
		if errors.As(err, &valErr) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, psn.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	if s.opts.Store != nil {
		if saveErr := s.opts.Store.SavePSNAccount(acc); saveErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to save PSN account: "+saveErr.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, acc)
}

func (s *server) handleListConsoles(w http.ResponseWriter, r *http.Request) {
	s.presence.ensureFresh(r.Context())
	writeJSON(w, http.StatusOK, s.viewConsoles(s.opts.Store.ListConsoles()))
}

func (s *server) handleDiscoverConsoles(w http.ResponseWriter, r *http.Request) {
	if s.presence == nil {
		writeError(w, http.StatusServiceUnavailable, "console discovery is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), discoverTimeout+2*time.Second)
	defer cancel()

	if _, err := s.presence.probe(ctx, discoverTimeout); err != nil {
		writeError(w, http.StatusBadGateway, "console discovery failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.viewConsoles(s.opts.Store.ListConsoles()))
}

func (s *server) handleManualConsole(w http.ResponseWriter, r *http.Request) {
	var req protocol.ManualConsoleRequest
	if !readJSON(w, r, &req) {
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Host = strings.TrimSpace(req.Host)
	req.Type = protocol.ConsoleType(strings.ToUpper(strings.TrimSpace(string(req.Type))))

	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.Host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	if req.Type != protocol.ConsolePS4 && req.Type != protocol.ConsolePS5 {
		writeError(w, http.StatusBadRequest, "type must be PS4 or PS5")
		return
	}

	var rec protocol.ConsoleRecord
	for _, existing := range s.opts.Store.ListConsoles() {
		if existing.Host == req.Host {
			rec = existing
			break
		}
	}
	if rec.Status == "" {
		rec.Status = protocol.StatusUnknown
	}
	rec.Name = req.Name
	rec.Host = req.Host
	rec.Type = req.Type

	saved, err := s.opts.Store.UpsertConsole(rec)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save console: "+err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, s.viewConsole(saved))
}

func (s *server) handleRegisterConsole(w http.ResponseWriter, r *http.Request) {
	var req protocol.RegisterRequest
	if !readJSON(w, r, &req) {
		return
	}

	req.Host = strings.TrimSpace(req.Host)
	req.PSNAccountID = strings.TrimSpace(req.PSNAccountID)
	req.PIN = strings.TrimSpace(req.PIN)
	req.Name = strings.TrimSpace(req.Name)
	req.Type = protocol.ConsoleType(strings.ToUpper(strings.TrimSpace(string(req.Type))))

	if req.Host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	if req.Type != protocol.ConsolePS4 && req.Type != protocol.ConsolePS5 {
		writeError(w, http.StatusBadRequest, "type must be PS4 or PS5")
		return
	}
	if req.PSNAccountID == "" {
		writeError(w, http.StatusBadRequest, "psnAccountId is required")
		return
	}
	if req.PIN == "" {
		writeError(w, http.StatusBadRequest, "pin is required")
		return
	}

	creds, err := s.opts.Engine.Register(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "console registration failed: "+err.Error())
		return
	}

	var rec protocol.ConsoleRecord
	for _, existing := range s.opts.Store.ListConsoles() {
		if (creds.HostID != "" && existing.HostID == creds.HostID) || existing.Host == req.Host {
			rec = existing
			break
		}
	}

	if req.Name != "" {
		rec.Name = req.Name
	} else if creds.ConsoleName != "" {
		rec.Name = creds.ConsoleName
	} else if rec.Name == "" {
		rec.Name = req.Host
	}

	rec.Host = req.Host
	if creds.Type != "" {
		rec.Type = creds.Type
	} else {
		rec.Type = req.Type
	}
	if creds.HostID != "" {
		rec.HostID = creds.HostID
	}
	rec.Status = protocol.StatusReady
	rec.Registered = true
	rec.PSNAccountID = req.PSNAccountID
	rec.RegistKey = hex.EncodeToString(creds.RegistKey)
	rec.RPKey = hex.EncodeToString(creds.RPKey)
	rec.LastSeen = time.Now().UTC()

	saved, err := s.opts.Store.UpsertConsole(rec)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save registered console: "+err.Error())
		return
	}

	if savedAcc, ok := s.opts.Store.GetPSNAccount(); !ok || savedAcc.PSNAccountID != req.PSNAccountID {
		_ = s.opts.Store.SavePSNAccount(protocol.PSNAccount{
			PSNAccountID: req.PSNAccountID,
			Source:       "manual",
			UpdatedAt:    time.Now().UTC(),
		})
	}

	writeJSON(w, http.StatusOK, s.viewConsole(saved))
}

func (s *server) handleDeleteConsole(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "console id is required")
		return
	}

	if s.opts.WebRTC != nil {
		s.opts.WebRTC.HandleStop(id, "")
	}

	if err := s.opts.Store.DeleteConsole(id); err != nil {
		if errors.Is(err, config.ErrNotFound) {
			writeError(w, http.StatusNotFound, "console not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete console: "+err.Error())
		return
	}
	s.presence.forget(id)

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleWakeConsole(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, ok := s.opts.Store.GetConsole(id)
	if !ok {
		writeError(w, http.StatusNotFound, "console not found")
		return
	}

	if rec.RegistKey == "" {
		writeError(w, http.StatusBadRequest, "console is not registered")
		return
	}
	registKey, err := hex.DecodeString(rec.RegistKey)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid stored registration key")
		return
	}

	if err := s.opts.Engine.Wakeup(r.Context(), rec.Host, registKey, rec.Type); err != nil {
		writeError(w, http.StatusBadGateway, "wakeup failed: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleEnsureAwake wakes a console from rest mode if needed and answers once it
// can accept a session. The browser calls it before opening the stream.
func (s *server) handleEnsureAwake(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, ok := s.opts.Store.GetConsole(id)
	if !ok {
		writeError(w, http.StatusNotFound, "console not found")
		return
	}
	if s.waker == nil || (s.opts.WebRTC != nil && s.opts.WebRTC.HasSession(id)) {
		// A live session means the console is on; so does having nothing to probe with.
		writeJSON(w, http.StatusOK, awakeResult{Status: protocol.StatusReady})
		return
	}

	result, err := s.waker.ensureAwake(r.Context(), rec)
	if err != nil {
		if r.Context().Err() != nil {
			return // the browser gave up; nobody is listening
		}
		status := http.StatusBadGateway
		if errors.Is(err, errWakeTimeout) {
			status = http.StatusGatewayTimeout
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	sessions := []protocol.SessionInfo{}
	if s.opts.WebRTC != nil {
		sessions = s.opts.WebRTC.Sessions()
	}
	writeJSON(w, http.StatusOK, sessions)
}

func (s *server) handleListProfiles(w http.ResponseWriter, _ *http.Request) {
	profiles := s.opts.Store.ListProfiles()
	if profiles == nil {
		profiles = []protocol.ControllerProfile{}
	}
	writeJSON(w, http.StatusOK, profiles)
}

func (s *server) handleReplaceProfiles(w http.ResponseWriter, r *http.Request) {
	var profiles []protocol.ControllerProfile
	if !readJSON(w, r, &profiles) {
		return
	}

	if err := s.opts.Store.ReplaceProfiles(profiles); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save profiles: "+err.Error())
		return
	}

	updated := s.opts.Store.ListProfiles()
	if updated == nil {
		updated = []protocol.ControllerProfile{}
	}
	writeJSON(w, http.StatusOK, updated)
}

// handleUpsertProfile saves a single controller profile and returns the full list.
func (s *server) handleUpsertProfile(w http.ResponseWriter, r *http.Request) {
	var profile protocol.ControllerProfile
	if !readJSON(w, r, &profile) {
		return
	}
	id := r.PathValue("id")
	if profile.ID == "" {
		profile.ID = id
	}
	if profile.ID != id {
		writeError(w, http.StatusBadRequest, "profile id does not match the URL")
		return
	}
	if err := s.opts.Store.UpsertProfile(profile); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save profile: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.opts.Store.ListProfiles())
}

func (s *server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if s.staticFS == nil {
		http.NotFound(w, r)
		return
	}

	cleanPath := path.Clean("/" + r.URL.Path)
	relPath := strings.TrimPrefix(cleanPath, "/")
	if relPath == "" || relPath == "." {
		relPath = "index.html"
	}

	if info, err := fs.Stat(s.staticFS, relPath); err == nil && !info.IsDir() {
		switch {
		case relPath == "sw.js" || relPath == "manifest.webmanifest":
			w.Header().Set("Cache-Control", "no-cache")
		case relPath == "index.html":
			s.serveIndexHTML(w, r)
			return
		case strings.HasPrefix(relPath, "assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, s.staticFS, relPath)
		return
	}

	// Do not serve SPA HTML for missing immutable asset files.
	if strings.HasPrefix(relPath, "assets/") {
		http.NotFound(w, r)
		return
	}

	s.serveIndexHTML(w, r)
}

func (s *server) serveIndexHTML(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.staticFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

// viewConsole returns a record as sent to API clients: with its live power
// state, and without the pairing keys, which only the server needs.
func (s *server) viewConsole(rec protocol.ConsoleRecord) protocol.ConsoleRecord {
	return s.presence.apply(rec).Public()
}

// viewConsoles is viewConsole for a list; the result is never nil.
func (s *server) viewConsoles(records []protocol.ConsoleRecord) []protocol.ConsoleRecord {
	out := make([]protocol.ConsoleRecord, len(records))
	for i, rec := range records {
		out[i] = s.viewConsole(rec)
	}
	return out
}

// readJSON decodes a JSON request body into dst. On failure it writes the error
// response itself and returns false.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := requireJSONContentType(r); err != nil {
		writeError(w, http.StatusUnsupportedMediaType, err.Error())
		return false
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
