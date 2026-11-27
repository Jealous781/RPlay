package tailscale

import (
	"context"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"strings"
	"time"

	"rplay/internal/protocol"
)

const (
	defaultSocketPath    = "/var/run/tailscale/tailscaled.sock"
	localAPITimeout      = 1500 * time.Millisecond
	headerUserLogin      = "Tailscale-User-Login"
	headerUserName       = "Tailscale-User-Name"
	headerUserProfilePic = "Tailscale-User-Profile-Pic"
	// headerFunnelRequest is set by Tailscale Serve on requests that arrived from
	// the public internet through Funnel. Those carry no user identity.
	headerFunnelRequest = "Tailscale-Funnel-Request"
)

var cgnatNet = func() *net.IPNet {
	_, ipNet, err := net.ParseCIDR("100.64.0.0/10")
	if err != nil {
		panic(err)
	}
	return ipNet
}()

// UserIdentity identifies an authenticated Tailscale peer user.
type UserIdentity struct {
	Login  string
	Name   string
	Avatar string
}

// WhoIsFunc resolves a Tailscale user identity directly from a connection RemoteAddr (used by embedded tsnet).
type WhoIsFunc func(ctx context.Context, remoteAddr string) (UserIdentity, bool)

// Config configures Tailscale status detection and Serve / tsnet identity middleware.
type Config struct {
	ExplicitIP   string
	Mode         string
	AllowedUsers []string
	// AllowAnonymous lets requests without a Tailscale identity through when
	// AllowedUsers is empty. It is meant for local development and LAN-only use;
	// with it off, every request must come from an identified tailnet user.
	AllowAnonymous bool
	SocketPath     string
	WhoIs          WhoIsFunc
}

type userContextKey struct{}

type localAPIStatus struct {
	Self *struct {
		DNSName      string   `json:"DNSName"`
		HostName     string   `json:"HostName"`
		TailscaleIPs []string `json:"TailscaleIPs"`
	} `json:"Self"`
}

// IsTailscaleIP reports whether ip is an IPv4 address within Tailscale's CGNAT range (100.64.0.0/10).
func IsTailscaleIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return cgnatNet.Contains(ip4)
}

func modeOrDefault(configured, fallback string) string {
	if m := strings.TrimSpace(configured); m != "" {
		return m
	}
	return fallback
}

// DetectStatus determines whether Tailscale is available via ExplicitIP, tailscaled local API, or network interfaces.
func DetectStatus(ctx context.Context, cfg Config) protocol.TailscaleStatus {
	if explicit := strings.TrimSpace(cfg.ExplicitIP); explicit != "" {
		return protocol.TailscaleStatus{
			Detected: true,
			Mode:     modeOrDefault(cfg.Mode, "serve"),
			IP:       explicit,
		}
	}

	sockPath := strings.TrimSpace(cfg.SocketPath)
	if sockPath == "" {
		sockPath = defaultSocketPath
	}

	if ip, hostname, ok := detectViaLocalAPI(ctx, sockPath); ok {
		return protocol.TailscaleStatus{
			Detected: true,
			Mode:     modeOrDefault(cfg.Mode, "serve"),
			IP:       ip,
			Hostname: hostname,
		}
	}

	if ip, ok := detectFromInterfaces(); ok {
		return protocol.TailscaleStatus{
			Detected: true,
			Mode:     modeOrDefault(cfg.Mode, "serve"),
			IP:       ip,
		}
	}

	return protocol.TailscaleStatus{
		Detected: false,
		Mode:     modeOrDefault(cfg.Mode, "local"),
	}
}

func detectViaLocalAPI(ctx context.Context, sockPath string) (ip string, hostname string, ok bool) {
	reqCtx, cancel := context.WithTimeout(ctx, localAPITimeout)
	defer cancel()

	dialer := &net.Dialer{Timeout: localAPITimeout}
	client := &http.Client{
		Timeout: localAPITimeout,
		Transport: &http.Transport{
			DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(dialCtx, "unix", sockPath)
			},
		},
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://local-tailscaled.sock/localapi/v0/status", nil)
	if err != nil {
		return "", "", false
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", "", false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", "", false
	}

	var status localAPIStatus
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return "", "", false
	}
	if status.Self == nil {
		return "", "", false
	}

	var detectedIP string
	for _, rawIP := range status.Self.TailscaleIPs {
		parsed := net.ParseIP(strings.TrimSpace(rawIP))
		if IsTailscaleIP(parsed) {
			detectedIP = parsed.To4().String()
			break
		}
	}
	if detectedIP == "" {
		return "", "", false
	}

	host := strings.TrimSuffix(strings.TrimSpace(status.Self.DNSName), ".")
	if host == "" {
		host = strings.TrimSpace(status.Self.HostName)
	}
	return detectedIP, host, true
}

func detectFromInterfaces() (string, bool) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", false
	}

	var fallbackIP string
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		lowerName := strings.ToLower(iface.Name)
		preferred := strings.HasPrefix(lowerName, "tailscale") || strings.HasPrefix(lowerName, "ts")

		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if !IsTailscaleIP(ip) {
				continue
			}
			ipStr := ip.To4().String()
			if preferred {
				return ipStr, true
			}
			if fallbackIP == "" {
				fallbackIP = ipStr
			}
		}
	}

	if fallbackIP != "" {
		return fallbackIP, true
	}
	return "", false
}

// UserFromContext extracts the authenticated Tailscale Serve or tsnet user identity attached by AuthMiddleware.
func UserFromContext(ctx context.Context) (login string, name string, avatar string, ok bool) {
	if ctx == nil {
		return "", "", "", false
	}
	info, ok := ctx.Value(userContextKey{}).(UserIdentity)
	if !ok || info.Login == "" {
		return "", "", "", false
	}
	return info.Login, info.Name, info.Avatar, true
}

// AuthMiddleware resolves Tailscale peer identity via cfg.WhoIs (when embedded tsnet is active)
// or via Tailscale Serve loopback headers, stripping untrusted headers and enforcing AllowedUsers.
func AuthMiddleware(cfg Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var identity UserIdentity

		if cfg.WhoIs != nil {
			// In embedded tsnet mode, never trust client-supplied Serve headers; query WhoIs directly.
			r.Header.Del(headerUserLogin)
			r.Header.Del(headerUserName)
			r.Header.Del(headerUserProfilePic)

			if resolved, ok := cfg.WhoIs(r.Context(), r.RemoteAddr); ok && strings.TrimSpace(resolved.Login) != "" {
				identity = UserIdentity{
					Login:  strings.TrimSpace(resolved.Login),
					Name:   strings.TrimSpace(resolved.Name),
					Avatar: strings.TrimSpace(resolved.Avatar),
				}
				r = r.WithContext(context.WithValue(r.Context(), userContextKey{}, identity))
			}
		} else if isLoopbackRemoteAddr(r.RemoteAddr) {
			if r.Header.Get(headerFunnelRequest) != "" {
				// Funnel exposes the Serve endpoint to the public internet without
				// any identity. RPlay has no other authentication, so never serve it.
				writeForbidden(w, "forbidden: Tailscale Funnel requests are not accepted; expose RPlay with Tailscale Serve instead")
				return
			}
			identity.Login = decodeServeHeader(r.Header.Get(headerUserLogin))
			identity.Name = decodeServeHeader(r.Header.Get(headerUserName))
			identity.Avatar = strings.TrimSpace(r.Header.Get(headerUserProfilePic))
			if identity.Login != "" {
				r = r.WithContext(context.WithValue(r.Context(), userContextKey{}, identity))
			}
		} else {
			r.Header.Del(headerUserLogin)
			r.Header.Del(headerUserName)
			r.Header.Del(headerUserProfilePic)
		}

		switch {
		case len(cfg.AllowedUsers) > 0:
			if identity.Login == "" || !isUserAllowed(identity.Login, cfg.AllowedUsers) {
				writeForbidden(w, "forbidden: tailscale user not authorized")
				return
			}
		case identity.Login == "" && !cfg.AllowAnonymous:
			writeForbidden(w, "forbidden: this request has no Tailscale identity; open RPlay through its Tailscale address, or start it with --allow-anonymous for local or LAN-only use")
			return
		}

		next.ServeHTTP(w, r)
	})
}

func writeForbidden(w http.ResponseWriter, message string) {
	body, _ := json.Marshal(map[string]string{"error": message})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write(append(body, '\n'))
}

var serveHeaderDecoder = new(mime.WordDecoder)

// decodeServeHeader decodes a Tailscale Serve identity header. Serve Q-encodes
// values (RFC 2047), which only shows for names containing non-ASCII characters.
func decodeServeHeader(value string) string {
	value = strings.TrimSpace(value)
	if decoded, err := serveHeaderDecoder.DecodeHeader(value); err == nil {
		return strings.TrimSpace(decoded)
	}
	return value
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")

	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isUserAllowed(login string, allowed []string) bool {
	for _, entry := range allowed {
		trimmed := strings.TrimSpace(entry)
		if trimmed != "" && strings.EqualFold(login, trimmed) {
			return true
		}
	}
	return false
}
