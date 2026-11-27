package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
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
	Version         string
	Store           *config.Store
	Engine          remoteplay.Engine
	WebRTC          *webrtc.Manager
	PSN             *psn.Client
	TailscaleCfg    tailscale.Config
	TailscaleStatus protocol.TailscaleStatus
	WebDir          string
}

type server struct {
	opts     Options
	psn      *psn.Client
	staticFS fs.FS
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

	s := &server{
		opts:     opts,
		psn:      psnClient,
		staticFS: staticFS,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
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
	mux.HandleFunc("GET /api/profiles", s.handleListProfiles)
	mux.HandleFunc("PUT /api/profiles", s.handleReplaceProfiles)
	mux.HandleFunc("GET /ws/session/{id}", s.handleSessionWS)
	mux.HandleFunc("GET /", s.handleStatic)

	return tailscale.AuthMiddleware(opts.TailscaleCfg, mux)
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
		OK:        true,
		Version:   s.opts.Version,
		Engine:    engineName,
		Tailscale: ts,
	})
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
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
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
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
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

func (s *server) handleListConsoles(w http.ResponseWriter, _ *http.Request) {
	consoles := s.opts.Store.ListConsoles()
	if consoles == nil {
		consoles = []protocol.ConsoleRecord{}
	}
	writeJSON(w, http.StatusOK, consoles)
}

func (s *server) handleDiscoverConsoles(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), discoverTimeout)
	defer cancel()

	discovered, err := s.opts.Engine.Discover(ctx, discoverTimeout)
	if err != nil {
		writeError(w, http.StatusBadGateway, "console discovery failed: "+err.Error())
		return
	}

	existing := s.opts.Store.ListConsoles()
	byHostID := make(map[string]protocol.ConsoleRecord, len(existing))
	byHost := make(map[string]protocol.ConsoleRecord, len(existing))
	for _, rec := range existing {
		if rec.HostID != "" {
			byHostID[rec.HostID] = rec
		}
		if rec.Host != "" {
			byHost[rec.Host] = rec
		}
	}

	now := time.Now().UTC()
	for _, d := range discovered {
		var rec protocol.ConsoleRecord
		var matched bool
		if d.HostID != "" {
			rec, matched = byHostID[d.HostID]
		}
		if !matched && d.Host != "" {
			rec, matched = byHost[d.Host]
		}

		if !matched {
			rec = protocol.ConsoleRecord{
				CreatedAt: now,
			}
		}
		if d.Name != "" {
			rec.Name = d.Name
		}
		if d.Host != "" {
			rec.Host = d.Host
		}
		if d.Type != "" {
			rec.Type = d.Type
		}
		if d.HostID != "" {
			rec.HostID = d.HostID
		}
		if d.SystemVer != "" {
			rec.SystemVer = d.SystemVer
		}
		if d.Status != "" {
			rec.Status = d.Status
		} else if rec.Status == "" {
			rec.Status = protocol.StatusUnknown
		}
		rec.LastSeen = now

		saved, err := s.opts.Store.UpsertConsole(rec)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to store discovered console: "+err.Error())
			return
		}
		if saved.HostID != "" {
			byHostID[saved.HostID] = saved
		}
		if saved.Host != "" {
			byHost[saved.Host] = saved
		}
	}

	consoles := s.opts.Store.ListConsoles()
	if consoles == nil {
		consoles = []protocol.ConsoleRecord{}
	}
	writeJSON(w, http.StatusOK, consoles)
}

func (s *server) handleManualConsole(w http.ResponseWriter, r *http.Request) {
	var req protocol.ManualConsoleRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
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

	writeJSON(w, http.StatusCreated, saved)
}

func (s *server) handleRegisterConsole(w http.ResponseWriter, r *http.Request) {
	var req protocol.RegisterRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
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

	writeJSON(w, http.StatusOK, saved)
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

func (s *server) handleListProfiles(w http.ResponseWriter, _ *http.Request) {
	profiles := s.opts.Store.ListProfiles()
	if profiles == nil {
		profiles = []protocol.ControllerProfile{}
	}
	writeJSON(w, http.StatusOK, profiles)
}

func (s *server) handleReplaceProfiles(w http.ResponseWriter, r *http.Request) {
	var profiles []protocol.ControllerProfile
	if err := decodeJSON(r, &profiles); err != nil {
		writeError(w, http.StatusBadRequest, "invalid profiles payload: "+err.Error())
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

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
