package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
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

// version and sourceURL are set at link time:
//
//	-ldflags "-X main.version=v1.2.3 -X main.sourceURL=https://example.com/rplay"
//
// sourceURL is where users of this server can get the source of the running
// build, as the AGPL requires for network use. --source-url overrides it.
var (
	version   = "dev"
	sourceURL = ""
)

func main() {
	var (
		listenAddr      string
		dataDir         string
		udpPort         int
		tcpPort         int
		stunServers     string
		directUDP       bool
		publicOrigin    string
		tailscaleIP     string
		allowedUsers    string
		allowAnonymous  bool
		allowedHosts    string
		allowedOrigins  string
		mockMode        bool
		webDir          string
		tsnetMode       bool
		tsnetHostname   string
		tsnetStateDir   string
		tsnetAuthKey    string
		tsnetEphemeral  bool
		tsnetControlURL string
		sourceURLFlag   string
		showVersion     bool
		logLevel        string
	)

	flag.StringVar(&listenAddr, "listen", envString("RPLAY_LISTEN", "127.0.0.1:8080"), "HTTP listen address (when --tsnet is false)")
	flag.StringVar(&dataDir, "data-dir", envString("RPLAY_DATA_DIR", defaultDataDir()), "Directory for persisted consoles and controller profiles")
	flag.IntVar(&udpPort, "udp-port", envInt("RPLAY_UDP_PORT", 41642), "WebRTC ICE UDP mux port")
	flag.IntVar(&tcpPort, "tcp-port", envInt("RPLAY_TCP_PORT", 41643), "WebRTC ICE TCP mux port")
	flag.StringVar(&stunServers, "stun-servers", envString("RPLAY_STUN_SERVERS", ""), "Comma-separated stun:host[:port] URLs for direct UDP mode")
	flag.BoolVar(&directUDP, "direct-udp", envBool("RPLAY_DIRECT_UDP", false), "Require UDP WebRTC without relay or Tailscale media")
	flag.StringVar(&publicOrigin, "public-origin", envString("RPLAY_PUBLIC_ORIGIN", ""), "HTTPS origin for single-password browser login")
	flag.StringVar(&tailscaleIP, "tailscale-ip", envString("RPLAY_TAILSCALE_IP", ""), "Explicit Tailscale 100.x IP to advertise in WebRTC ICE candidates")
	flag.StringVar(&allowedUsers, "allowed-users", envString("RPLAY_ALLOWED_USERS", ""), "Comma-separated list of allowed Tailscale user logins")
	flag.BoolVar(&allowAnonymous, "allow-anonymous", envBool("RPLAY_ALLOW_ANONYMOUS", false), "Serve requests that carry no Tailscale identity (local development or LAN-only use)")
	flag.StringVar(&allowedHosts, "allowed-hosts", envString("RPLAY_ALLOWED_HOSTS", ""), "Comma-separated extra hostnames RPlay may be reached under (e.g. rplay.example.com, *.example.com)")
	flag.StringVar(&allowedOrigins, "allowed-origins", envString("RPLAY_ALLOWED_ORIGINS", ""), "Comma-separated extra browser origins trusted for API writes and WebSockets (e.g. https://rplay.example.com)")
	flag.BoolVar(&mockMode, "mock", envBool("RPLAY_MOCK", false), "Force mock Remote Play engine even if libchiaki is available")
	flag.StringVar(&webDir, "web-dir", envString("RPLAY_WEB_DIR", ""), "Optional directory serving frontend SPA assets instead of embedded dist/")
	flag.BoolVar(&tsnetMode, "tsnet", envBool("RPLAY_TSNET", false), "Run embedded Tailscale tsnet node with native HTTPS TLS (:443) and WhoIs auth")
	flag.StringVar(&tsnetHostname, "tsnet-hostname", envString("RPLAY_TSNET_HOSTNAME", "rplay"), "Tailnet hostname when --tsnet is enabled")
	flag.StringVar(&tsnetStateDir, "tsnet-state-dir", envString("RPLAY_TSNET_STATE_DIR", ""), "State directory for embedded tsnet node (default <data-dir>/tsnet)")
	flag.StringVar(&tsnetAuthKey, "tsnet-authkey", envString("RPLAY_TSNET_AUTHKEY", envString("TS_AUTHKEY", "")), "Tailscale auth key for headless --tsnet enrollment (falls back to TS_AUTHKEY)")
	flag.BoolVar(&tsnetEphemeral, "tsnet-ephemeral", envBool("RPLAY_TSNET_EPHEMERAL", false), "Register --tsnet node as ephemeral")
	flag.StringVar(&tsnetControlURL, "tsnet-control-url", envString("RPLAY_TSNET_CONTROL_URL", ""), "Optional Tailscale/Headscale control server URL for --tsnet")
	flag.StringVar(&sourceURLFlag, "source-url", envString("RPLAY_SOURCE_URL", sourceURL), "URL where users can get the source code of this build (shown in the UI; AGPL section 13)")
	flag.BoolVar(&showVersion, "version", false, "Print the version and exit")
	flag.StringVar(&logLevel, "log-level", envString("RPLAY_LOG_LEVEL", "info"), "libchiaki log detail: "+strings.Join(chiaki.LogLevels, ", "))
	flag.Parse()

	if showVersion {
		fmt.Println(version)
		return
	}
	sourceURLFlag = strings.TrimSpace(sourceURLFlag)
	if sourceURLFlag != "" {
		if u, err := url.Parse(sourceURLFlag); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			log.Fatalf("--source-url must be an http(s) URL, got %q", sourceURLFlag)
		}
	}

	if err := chiaki.SetLogLevel(logLevel); err != nil {
		log.Fatalf("--log-level: %v", err)
	}

	extraOrigins := splitCSV(allowedOrigins)
	for _, origin := range extraOrigins {
		if err := server.ValidateOrigin(origin); err != nil {
			log.Fatalf("--allowed-origins: %v", err)
		}
	}

	var publicLogin *server.PublicLogin
	publicOrigin = strings.TrimSuffix(strings.TrimSpace(publicOrigin), "/")
	passwordFile := envString("RPLAY_PASSWORD_FILE", "")
	if publicOrigin != "" || passwordFile != "" {
		if publicOrigin == "" || passwordFile == "" || !directUDP || allowAnonymous {
			log.Fatal("public login requires --public-origin, RPLAY_PASSWORD_FILE, --direct-udp and anonymous access disabled")
		}
		password, err := os.ReadFile(passwordFile)
		if err != nil {
			log.Fatalf("read RPLAY_PASSWORD_FILE: %v", err)
		}
		publicLogin, err = server.NewPublicLogin(publicOrigin, strings.TrimRight(string(password), "\r\n"))
		if err != nil {
			log.Fatalf("configure public login: %v", err)
		}
		origin, _ := url.Parse(publicOrigin)
		allowedHosts += "," + origin.Hostname()
		extraOrigins = append(extraOrigins, publicOrigin)
	}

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

	if directUDP && (tsnetMode || strings.TrimSpace(tailscaleIP) != "") {
		log.Fatal("--direct-udp cannot be combined with --tsnet or --tailscale-ip")
	}
	stunURLs := splitCSV(stunServers)
	if directUDP != (len(stunURLs) > 0) {
		log.Fatal("--direct-udp and at least one --stun-servers URL must be configured together")
	}
	if directUDP {
		tsStatus = protocol.TailscaleStatus{Mode: "direct-udp"}
	} else if tsnetMode {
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

	// Without Tailscale there is no identity to check, so a loopback-only
	// listener stays usable for local development. Every other setup has to opt
	// in to anonymous access explicitly.
	localLoopbackOnly := !tsnetMode && !tsStatus.Detected && isLoopbackListenAddr(listenAddr)
	tsCfg.AllowAnonymous = publicLogin == nil && (allowAnonymous || localLoopbackOnly)
	switch {
	case publicLogin != nil:
		log.Printf("access: browser login required for %s", publicOrigin)
	case len(tsCfg.AllowedUsers) > 0:
		log.Printf("access: limited to %d allowed Tailscale user(s)", len(tsCfg.AllowedUsers))
	case !tsCfg.AllowAnonymous:
		log.Printf("access: any identified user on the tailnet; requests without a Tailscale identity are rejected (--allow-anonymous to change)")
	case tsnetMode || !isLoopbackListenAddr(listenAddr):
		log.Printf("WARNING: anonymous access is enabled; anyone who can reach this server can pair with and control your consoles")
	default:
		log.Printf("access: anonymous on loopback only (no Tailscale detected)")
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
		DirectUDP:   directUDP,
		STUNServers: stunURLs,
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
		SourceURL:       sourceURLFlag,
		Store:           store,
		Engine:          engine,
		WebRTC:          rtcMgr,
		TailscaleCfg:    tsCfg,
		TailscaleStatus: tsStatus,
		WebDir:          webDir,
		AllowedHosts:    splitCSV(allowedHosts),
		AllowedOrigins:  extraOrigins,
		DirectUDP:       directUDP,
		STUNServers:     stunURLs,
		PublicLogin:     publicLogin,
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

// isLoopbackListenAddr reports whether addr binds only the loopback interface.
func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func envString(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// envInt and envBool refuse to start on an unparseable value: silently using
// the default would, for example, turn RPLAY_ALLOW_ANONYMOUS=yes into "false"
// or RPLAY_TSNET=on into a server on the wrong listener.
func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		log.Fatalf("%s=%q is not a whole number", key, v)
	}
	return n
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		log.Fatalf("%s=%q is not a boolean (use true or false)", key, v)
	}
	return b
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
