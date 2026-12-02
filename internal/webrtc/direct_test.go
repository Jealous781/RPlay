package webrtc

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	pion "github.com/pion/webrtc/v4"
)

func TestDirectICEOnlyAcceptsUDPSTUN(t *testing.T) {
	for _, raw := range []string{"stun:stun.example.com", "stun:stun.example.com:3478"} {
		if servers, err := stunICEServers([]string{raw}); err != nil || len(servers) != 1 {
			t.Fatalf("%q: servers %v, error %v", raw, servers, err)
		}
	}
	for _, raw := range []string{"turn:relay.example.com", "turns:relay.example.com", "stuns:stun.example.com", "stun:", "stun:stun.example.com:0"} {
		if _, err := stunICEServers([]string{raw}); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestDirectOfferFiltersEmbeddedCandidates(t *testing.T) {
	const host = "1 1 UDP 2122260223 192.0.2.1 41642 typ host"
	const tcp = "2 1 TCP 2122260223 192.0.2.1 9 typ host tcptype active"
	const relay = "3 1 UDP 1677734911 198.51.100.10 3478 typ relay raddr 192.0.2.1 rport 41642"
	offer := strings.Join([]string{
		"v=0", "o=- 123 1 IN IP4 127.0.0.1", "s=-", "t=0 0", "a=candidate:" + relay,
		"m=video 9 UDP/TLS/RTP/SAVPF 96", "c=IN IP4 0.0.0.0",
		"a=candidate:" + tcp, "a=candidate:" + host, "a=ice-ufrag:test", "",
	}, "\r\n")
	filtered, err := directOffer(offer)
	if err != nil {
		t.Fatal(err)
	}
	if !directCandidate(host) || directCandidate(tcp) || directCandidate(relay) {
		t.Fatal("unexpected trickle candidate policy")
	}
	if strings.Contains(filtered, tcp) || strings.Contains(filtered, relay) ||
		!strings.Contains(filtered, host) || !strings.Contains(filtered, "a=ice-ufrag:test") {
		t.Fatalf("unexpected filtered offer:\n%s", filtered)
	}
}

func TestDirectPairChecksBothCandidates(t *testing.T) {
	local := &pion.ICECandidate{Protocol: pion.ICEProtocolUDP, Typ: pion.ICECandidateTypeSrflx}
	remote := &pion.ICECandidate{Protocol: pion.ICEProtocolUDP, Typ: pion.ICECandidateTypePrflx}
	pair := &pion.ICECandidatePair{Local: local, Remote: remote}
	if !directPair(pair) {
		t.Fatal("expected a direct UDP pair")
	}
	remote.Typ = pion.ICECandidateTypeRelay
	if directPair(pair) {
		t.Fatal("accepted a remote relay")
	}
	remote.Typ = pion.ICECandidateTypeHost
	local.Protocol = pion.ICEProtocolTCP
	if directPair(pair) || directPair(nil) {
		t.Fatal("accepted TCP or a missing pair")
	}
}

func TestDirectICEGathersMappedUDPFromLocalSTUN(t *testing.T) {
	stunConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer stunConn.Close()
	replyDone := make(chan error, 1)
	go func() {
		packet := make([]byte, 2048)
		n, addr, err := stunConn.ReadFromUDP(packet)
		if err != nil {
			replyDone <- err
			return
		}
		request := &stun.Message{Raw: packet[:n]}
		if err = request.Decode(); err == nil {
			var reply *stun.Message
			reply, err = stun.Build(stun.BindingSuccess, stun.NewTransactionIDSetter(request.TransactionID),
				&stun.XORMappedAddress{IP: net.IPv4(198, 51, 100, 82), Port: 34780})
			if err == nil {
				_, err = stunConn.WriteToUDP(reply.Raw, addr)
			}
		}
		replyDone <- err
	}()

	// Pick an unused mux port without touching the deployment's default port.
	portProbe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	port := portProbe.LocalAddr().(*net.UDPAddr).Port
	_ = portProbe.Close()
	api, stunServers, udp, tcp, err := newWebRTCAPI(ManagerConfig{
		DirectUDP: true, UDPPort: port, STUNServers: []string{"stun:" + stunConn.LocalAddr().String()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	if tcp != nil {
		_ = tcp.Close()
		t.Fatal("direct mode opened a TCP listener")
	}
	pc, err := api.NewPeerConnection(pion.Configuration{ICEServers: stunServers})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if _, err = pc.CreateDataChannel("test", nil); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := pion.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gathered:
	case <-time.After(8 * time.Second):
		t.Fatal("ICE gathering did not finish")
	}
	select {
	case err := <-replyDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("the ICE agent did not contact the local STUN server")
	}
	sdp := pc.LocalDescription().SDP
	if !strings.Contains(sdp, "198.51.100.82 34780 typ srflx") || strings.Contains(sdp, " typ relay") {
		t.Fatalf("expected a STUN-derived candidate and no relay:\n%s", sdp)
	}
}
