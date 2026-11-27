package server

import (
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// privateHostSuffixes are DNS suffixes that cannot be delegated to an attacker
// on the public internet, so a Host header under them cannot be the result of
// DNS rebinding. ts.net names are issued by Tailscale for tailnet nodes only.
var privateHostSuffixes = []string{
	".ts.net",
	".local",
	".localhost",
	".lan",
	".home.arpa",
	".internal",
}

// hostPolicy decides which Host header values RPlay answers to.
//
// RPlay authenticates by network position (Tailscale identity or loopback), not
// by a cookie or token, so a hostile web page that rebinds its own DNS name to
// 127.0.0.1 or a LAN address would otherwise be treated as same-origin. Such a
// page can only reach RPlay under a public DNS name it controls; IP literals,
// single-label names and private suffixes are therefore accepted, and anything
// else has to be listed explicitly.
type hostPolicy struct {
	exact    map[string]struct{}
	suffixes []string
}

func newHostPolicy(extra ...string) *hostPolicy {
	p := &hostPolicy{exact: make(map[string]struct{})}
	for _, raw := range extra {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "://") {
			if u, err := url.Parse(entry); err == nil && u.Host != "" {
				entry = u.Host
			}
		}
		switch {
		case strings.HasPrefix(entry, "*."):
			p.suffixes = append(p.suffixes, entry[1:])
		case strings.HasPrefix(entry, "."):
			p.suffixes = append(p.suffixes, entry)
		default:
			if name := hostnameOnly(entry); name != "" {
				p.exact[name] = struct{}{}
			}
		}
	}
	return p
}

func (p *hostPolicy) allowed(hostport string) bool {
	host := hostnameOnly(hostport)
	if host == "" {
		// Browsers always send Host; an empty one is a non-browser client.
		return true
	}
	if net.ParseIP(host) != nil {
		return true
	}
	if host == "localhost" || !strings.Contains(host, ".") {
		return true
	}
	if _, ok := p.exact[host]; ok {
		return true
	}
	for _, suffix := range privateHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	for _, suffix := range p.suffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// hostnameOnly strips the port, IPv6 brackets and trailing dot from a Host value.
func hostnameOnly(hostport string) string {
	host := strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func (s *server) guardHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hosts.allowed(r.Host) {
			writeError(w, http.StatusForbidden, fmt.Sprintf(
				"host %q is not allowed; start rplay with --allowed-hosts %s",
				hostnameOnly(r.Host), hostnameOnly(r.Host)))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeaders sets response headers that stop other sites from framing
// RPlay, sniffing its responses, or embedding its resources.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// ValidateOrigin reports whether origin is a bare browser origin such as
// "https://rplay.example.com" (scheme and host, no path, query or fragment).
func ValidateOrigin(origin string) error {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil {
		return fmt.Errorf("invalid origin %q: %w", origin, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid origin %q: expected http(s)://host[:port]", origin)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("invalid origin %q: must not contain a path, query, fragment or credentials", origin)
	}
	return nil
}

var errNotJSON = errors.New("Content-Type must be application/json")

// requireJSONContentType rejects bodies that a browser can send cross-site
// without a CORS preflight (text/plain, form encodings).
func requireJSONContentType(r *http.Request) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errNotJSON
	}
	return nil
}
