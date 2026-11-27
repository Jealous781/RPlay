package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"rplay/internal/chiaki"
	"rplay/internal/config"
	"rplay/internal/protocol"
	"rplay/internal/remoteplay"
	"rplay/internal/remoteplay/mock"
	"rplay/internal/server"
	"rplay/internal/tailscale"
	"rplay/internal/webrtc"
)

// version can be overridden at link time via -ldflags "-X main.version=..."
var version = "dev"

func main() {
	var (
		listenAddr      string
		dataDir         string
		udpPort         int
		tcpPort         int
		tailscaleIP     string
		allowedUsers    string
		mockMode        bool
		webDir          string
		tsnetMode       bool
		tsnetHostname   string
		tsnetStateDir   string
		tsnetAuthKey    string
		tsnetEphemeral  bool
		tsnetControlURL string
	)

	flag.StringVar(&listenAddr, "listen", envString("RPLAY_LISTEN", "127.0.0.1:8080"), "HTTP listen address (when --tsnet is false)")
	flag.StringVar(&dataDir, "data-dir", envString("RPLAY_DATA_DIR", defaultDataDir()), "Directory for persisted consoles and controller profiles")
	flag.IntVar(&udpPort, "udp-port", envInt("RPLAY_UDP_PORT", 41642), "WebRTC ICE UDP mux port")
	flag.IntVar(&tcpPort, "tcp-port", envInt("RPLAY_TCP_PORT", 41643), "WebRTC ICE TCP mux port")
	flag.StringVar(&tailscaleIP, "tailscale-ip", envString("RPLAY_TAILSCALE_IP", ""), "Explicit Tailscale 100.x IP to advertise in WebRTC ICE candidates")
	flag.StringVar(&allowedUsers, "allowed-users", envString("RPLAY_ALLOWED_USERS", ""), "Comma-separated list of allowed Tailscale user logins")
	flag.BoolVar(&mockMode, "mock", envBool("RPLAY_MOCK", false), "Force mock Remote Play engine even if libchiaki is available")
	flag.StringVar(&webDir, "web-dir", envString("RPLAY_WEB_DIR", ""), "Optional directory serving frontend SPA assets instead of embedded dist/")
	flag.BoolVar(&tsnetMode, "tsnet", envBool("RPLAY_TSNET", false), "Run embedded Tailscale tsnet node with native HTTPS TLS (:443) and WhoIs auth")
	flag.StringVar(&tsnetHostname, "tsnet-hostname", envString("RPLAY_TSNET_HOSTNAME", "rplay"), "Tailnet hostname when --tsnet is enabled")
	flag.StringVar(&tsnetStateDir, "tsnet-state-dir", envString("RPLAY_TSNET_STATE_DIR", ""), "State directory for embedded tsnet node (default <data-dir>/tsnet)")
	flag.StringVar(&tsnetAuthKey, "tsnet-authkey", envString("RPLAY_TSNET_AUTHKEY", envString("TS_AUTHKEY", "")), "Tailscale auth key for headless --tsnet enrollment (falls back to TS_AUTHKEY)")
	flag.BoolVar(&tsnetEphemeral, "tsnet-ephemeral", envBool("RPLAY_TSNET_EPHEMERAL", false), "Register --tsnet node as ephemeral")
	flag.StringVar(&tsnetControlURL, "tsnet-control-url", envString("RPLAY_TSNET_CONTROL_URL", ""), "Optional Tailscale/Headscale control server URL for --tsnet")
	flag.Parse()

	store, err := config.NewStore(dataDir)
	if err != nil {
		log.Fatalf("initialize config store (%s): %v", dataDir, err)
	}

	var engine remoteplay.Engine
	if chiaki.Available() && !mockMode {
		eng, err := chiaki.NewEngine()
		if err != nil {
			log.Fatalf("initialize chiaki engine: %v", err)
		}
		engine = eng
	} else {
		engine = mock.NewEngine()
	}

	sigCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	tsCfg := tailscale.Config{
		ExplicitIP:   strings.TrimSpace(tailscaleIP),
		AllowedUsers: splitCSV(allowedUsers),
	}

	var (
		tsStatus  protocol.TailscaleStatus
		tsnetNode *tailscale.TSNetNode
		udpConn   net.PacketConn
		tcpLn     net.Listener
	)

	if tsnetMode {
		stateDir := strings.TrimSpace(tsnetStateDir)
		if stateDir == "" {
			stateDir = filepath.Join(dataDir, "tsnet")
		}
		log.Printf("starting embedded tsnet node (hostname=%s, state=%s)...", tsnetHostname, stateDir)
		node, err := tailscale.StartTSNet(sigCtx, tailscale.TSNetConfig{
			Hostname:   tsnetHostname,
			StateDir:   stateDir,
			AuthKey:    tsnetAuthKey,
			Ephemeral:  tsnetEphemeral,
			ControlURL: tsnetControlURL,
		})
		if err != nil {
			if errors.Is(err, context.Canceled) {
				log.Printf("tsnet startup interrupted")
				return
			}
			log.Fatalf("start embedded tsnet: %v", err)
		}
		tsnetNode = node
		defer func() {
			if closeErr := tsnetNode.Close(); closeErr != nil {
				log.Printf("error closing tsnet node: %v", closeErr)
			}
		}()

		tsCfg.Mode = "tsnet"
		tsCfg.WhoIs = tsnetNode.WhoIs
		tsStatus = protocol.TailscaleStatus{
			Detected: true,
			Mode:     "tsnet",
			IP:       tsnetNode.IPv4,
			Hostname: tsnetNode.DNSName,
		}

		udpConn, err = tsnetNode.ListenUDP(udpPort)
		if err != nil {
			log.Fatalf("bind tsnet WebRTC UDP mux: %v", err)
		}
		tcpLn, err = tsnetNode.ListenTCP(tcpPort)
		if err != nil {
			_ = udpConn.Close()
			log.Fatalf("bind tsnet WebRTC TCP mux: %v", err)
		}
	} else {
		detectCtx, cancelDetect := context.WithTimeout(sigCtx, 3*time.Second)
		tsStatus = tailscale.DetectStatus(detectCtx, tsCfg)
		cancelDetect()
	}

	rtcTailscaleIP := strings.TrimSpace(tailscaleIP)
	if rtcTailscaleIP == "" && tsStatus.Detected {
		rtcTailscaleIP = tsStatus.IP
	}

	rtcMgr, err := webrtc.NewManager(webrtc.ManagerConfig{
		TailscaleIP: rtcTailscaleIP,
		UDPPort:     udpPort,
		TCPPort:     tcpPort,
		UDPConn:     udpConn,
		TCPListener: tcpLn,
	}, engine)
	if err != nil {
		if udpConn != nil {
			_ = udpConn.Close()
		}
		if tcpLn != nil {
			_ = tcpLn.Close()
		}
		log.Fatalf("initialize webrtc manager: %v", err)
	}
	defer func() {
		if closeErr := rtcMgr.Close(); closeErr != nil {
			log.Printf("error closing webrtc manager: %v", closeErr)
		}
	}()

	handler := server.NewHandler(server.Options{
		Version:         version,
		Store:           store,
		Engine:          engine,
		WebRTC:          rtcMgr,
		TailscaleCfg:    tsCfg,
		TailscaleStatus: tsStatus,
		WebDir:          webDir,
	})

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	var redirectSrv *http.Server
	if tsnetNode != nil && tsnetNode.HTTPLn != nil {
		targetHost := tsnetNode.DNSName
		if targetHost == "" {
			targetHost = tsnetNode.IPv4
		}
		redirectSrv = &http.Server{
			ReadHeaderTimeout: 10 * time.Second,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				target := "https://" + targetHost + r.URL.RequestURI()
				http.Redirect(w, r, target, http.StatusMovedPermanently)
			}),
		}
		go func() {
			if err := redirectSrv.Serve(tsnetNode.HTTPLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("tsnet HTTP redirect server error: %v", err)
			}
		}()
	}

	errCh := make(chan error, 1)
	go func() {
		if tsnetNode != nil {
			log.Printf("rplay %s listening via embedded tsnet at https://%s (engine=%s, ip=%s, udp=%d, tcp=%d, data=%s)",
				version, tsnetNode.DNSName, engine.Name(), rtcTailscaleIP, udpPort, tcpPort, dataDir)
			if err := srv.Serve(tsnetNode.HTTPSLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
				return
			}
			errCh <- nil
			return
		}

		log.Printf("rplay %s listening on %s (engine=%s, tailscale=%v mode=%s ip=%s, udp=%d, tcp=%d, data=%s)",
			version, listenAddr, engine.Name(), tsStatus.Detected, tsStatus.Mode, rtcTailscaleIP, udpPort, tcpPort, dataDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-sigCtx.Done():
		log.Printf("shutdown signal received, stopping server...")
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelShutdown()
		if redirectSrv != nil {
			_ = redirectSrv.Shutdown(shutdownCtx)
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("http server shutdown error: %v", err)
		}
		if err := <-errCh; err != nil {
			log.Fatalf("http server error: %v", err)
		}
	case err := <-errCh:
		if redirectSrv != nil {
			_ = redirectSrv.Close()
		}
		if err != nil {
			log.Fatalf("http server failed: %v", err)
		}
	}
}

func defaultDataDir() string {
	info, err := os.Stat("/data")
	if err == nil && info.IsDir() {
		f, err := os.CreateTemp("/data", ".rplay-write-check-*")
		if err == nil {
			name := f.Name()
			_ = f.Close()
			_ = os.Remove(name)
			return "/data"
		}
	}
	return "./data"
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
