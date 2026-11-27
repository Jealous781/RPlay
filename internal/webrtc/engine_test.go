package webrtc

import (
	"net"
	"testing"

	"rplay/internal/remoteplay/mock"
)

func TestNewManagerWithInjectedListeners(t *testing.T) {
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen udp4: %v", err)
	}
	tcpLn, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		_ = udpConn.Close()
		t.Fatalf("listen tcp4: %v", err)
	}

	mgr, err := NewManager(ManagerConfig{
		TailscaleIP: "100.64.10.20",
		UDPConn:     udpConn,
		TCPListener: tcpLn,
	}, mock.NewEngine())
	if err != nil {
		_ = udpConn.Close()
		_ = tcpLn.Close()
		t.Fatalf("NewManager failed: %v", err)
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("mgr.Close() failed: %v", err)
	}
}
