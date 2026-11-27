package tailscale

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"

	"tailscale.com/client/local"
	"tailscale.com/tsnet"
)

// TSNetConfig configures an embedded Tailscale node running inside RPlay.
type TSNetConfig struct {
	Hostname   string
	StateDir   string
	AuthKey    string
	Ephemeral  bool
	ControlURL string
	Logf       func(format string, args ...any)
}

// TSNetNode wraps a running embedded tsnet.Server and its bound listeners.
type TSNetNode struct {
	Server  *tsnet.Server
	Local   *local.Client
	HTTPSLn net.Listener
	HTTPLn  net.Listener
	IPv4    string
	DNSName string

	closeOnce sync.Once
}

// StartTSNet boots an embedded Tailscale node, waits until it is up, and opens HTTPS (:443) and HTTP (:80) listeners.
func StartTSNet(ctx context.Context, cfg TSNetConfig) (*TSNetNode, error) {
	hostname := strings.TrimSpace(cfg.Hostname)
	if hostname == "" {
		hostname = "rplay"
	}
	stateDir := strings.TrimSpace(cfg.StateDir)
	if stateDir != "" {
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return nil, fmt.Errorf("create tsnet state directory (%s): %w", stateDir, err)
		}
	}

	srv := &tsnet.Server{
		Hostname:   hostname,
		Dir:        stateDir,
		AuthKey:    strings.TrimSpace(cfg.AuthKey),
		Ephemeral:  cfg.Ephemeral,
		ControlURL: strings.TrimSpace(cfg.ControlURL),
		UserLogf:   log.Printf,
		Logf:       cfg.Logf,
	}

	status, err := srv.Up(ctx)
	if err != nil {
		_ = srv.Close()
		return nil, fmt.Errorf("bring up embedded tsnet node: %w", err)
	}

	lc, err := srv.LocalClient()
	if err != nil {
		_ = srv.Close()
		return nil, fmt.Errorf("obtain tsnet local client: %w", err)
	}

	ipv4 := ""
	if ip4, _ := srv.TailscaleIPs(); ip4.IsValid() && ip4.Is4() {
		ipv4 = ip4.String()
	}
	if ipv4 == "" && status != nil {
		for _, addr := range status.TailscaleIPs {
			if addr.Is4() {
				ipv4 = addr.String()
				break
			}
		}
	}
	if ipv4 == "" {
		_ = srv.Close()
		return nil, errors.New("embedded tsnet node came up without an IPv4 tailnet address")
	}

	dnsName := hostname
	if status != nil && status.Self != nil {
		if d := strings.TrimSuffix(strings.TrimSpace(status.Self.DNSName), "."); d != "" {
			dnsName = d
		} else if h := strings.TrimSpace(status.Self.HostName); h != "" {
			dnsName = h
		}
	}

	httpsLn, err := srv.ListenTLS("tcp", ":443")
	if err != nil {
		_ = srv.Close()
		return nil, fmt.Errorf("listen TLS :443 on tsnet: %w", err)
	}

	// Best-effort HTTP :80 listener for redirecting HTTP visitors to HTTPS.
	httpLn, err := srv.Listen("tcp", ":80")
	if err != nil {
		log.Printf("warning: tsnet HTTP :80 redirect listener unavailable: %v", err)
		httpLn = nil
	}

	return &TSNetNode{
		Server:  srv,
		Local:   lc,
		HTTPSLn: httpsLn,
		HTTPLn:  httpLn,
		IPv4:    ipv4,
		DNSName: dnsName,
	}, nil
}

// ListenUDP binds a UDP4 PacketConn on the embedded node's tailnet IPv4 address.
func (n *TSNetNode) ListenUDP(port int) (net.PacketConn, error) {
	if n == nil || n.Server == nil || n.IPv4 == "" {
		return nil, errors.New("tsnet node is not initialized")
	}
	addr := net.JoinHostPort(n.IPv4, strconv.Itoa(port))
	conn, err := n.Server.ListenPacket("udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("tsnet listen udp4 %s: %w", addr, err)
	}
	return conn, nil
}

// ListenTCP binds a TCP4 listener on the embedded node's tailnet address.
func (n *TSNetNode) ListenTCP(port int) (net.Listener, error) {
	if n == nil || n.Server == nil {
		return nil, errors.New("tsnet node is not initialized")
	}
	addr := net.JoinHostPort(n.IPv4, strconv.Itoa(port))
	ln, err := n.Server.Listen("tcp4", addr)
	if err != nil {
		return nil, fmt.Errorf("tsnet listen tcp4 %s: %w", addr, err)
	}
	return ln, nil
}

// WhoIs resolves the Tailscale user profile for a peer connecting to the embedded tsnet node.
func (n *TSNetNode) WhoIs(ctx context.Context, remoteAddr string) (UserIdentity, bool) {
	if n == nil || n.Local == nil || strings.TrimSpace(remoteAddr) == "" {
		return UserIdentity{}, false
	}
	who, err := n.Local.WhoIs(ctx, remoteAddr)
	if err != nil || who == nil || who.UserProfile == nil {
		return UserIdentity{}, false
	}
	login := strings.TrimSpace(who.UserProfile.LoginName)
	if login == "" {
		return UserIdentity{}, false
	}
	return UserIdentity{
		Login:  login,
		Name:   strings.TrimSpace(who.UserProfile.DisplayName),
		Avatar: strings.TrimSpace(who.UserProfile.ProfilePicURL),
	}, true
}

// Close shuts down the embedded node's listeners and underlying tsnet.Server.
func (n *TSNetNode) Close() error {
	if n == nil {
		return nil
	}
	var errs []error
	n.closeOnce.Do(func() {
		if n.HTTPSLn != nil {
			if err := n.HTTPSLn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				errs = append(errs, err)
			}
		}
		if n.HTTPLn != nil {
			if err := n.HTTPLn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				errs = append(errs, err)
			}
		}
		if n.Server != nil {
			if err := n.Server.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	})
	return errors.Join(errs...)
}
