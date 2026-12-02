package webrtc

import (
	"fmt"
	"net"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"

	"rplay/internal/remoteplay"
)

const (
	defaultUDPPort = 41642
	defaultTCPPort = 41643
)

// ManagerConfig configures the Pion WebRTC engine, mux ports or injected listeners, and Tailscale NAT mapping.
type ManagerConfig struct {
	TailscaleIP string
	UDPPort     int
	TCPPort     int
	UDPConn     net.PacketConn
	TCPListener net.Listener
	STUNServers []string
	DirectUDP   bool
	// GracePeriod is how long a session survives without a working connection
	// before it is ended. Zero selects the 20-second default.
	GracePeriod time.Duration
	// IncludeLoopback also offers loopback ICE candidates. It exists for tests
	// that run client and server on one host without another network interface.
	IncludeLoopback bool
}

func newWebRTCAPI(cfg ManagerConfig) (*webrtc.API, []webrtc.ICEServer, net.PacketConn, net.Listener, error) {
	iceServers, err := stunICEServers(cfg.STUNServers)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if cfg.DirectUDP && (len(iceServers) == 0 || cfg.TailscaleIP != "" || cfg.UDPConn != nil || cfg.TCPListener != nil) {
		return nil, nil, nil, nil, fmt.Errorf("direct UDP requires STUN servers and cannot use Tailscale media listeners")
	}
	if cfg.UDPPort <= 0 {
		cfg.UDPPort = defaultUDPPort
	}
	if cfg.TCPPort <= 0 {
		cfg.TCPPort = defaultTCPPort
	}

	m := &webrtc.MediaEngine{}
	rtcpFeedback := []webrtc.RTCPFeedback{
		{Type: "goog-remb"},
		{Type: "ccm", Parameter: "fir"},
		{Type: "nack"},
		{Type: "nack", Parameter: "pli"},
	}

	h264Profiles := []struct {
		payloadType webrtc.PayloadType
		fmtp        string
	}{
		{
			payloadType: 96,
			fmtp:        "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		},
		{
			payloadType: 98,
			fmtp:        "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64002a",
		},
		{
			payloadType: 100,
			fmtp:        "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f",
		},
	}

	for _, profile := range h264Profiles {
		err := m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType:     webrtc.MimeTypeH264,
				ClockRate:    90000,
				SDPFmtpLine:  profile.fmtp,
				RTCPFeedback: rtcpFeedback,
			},
			PayloadType: profile.payloadType,
		}, webrtc.RTPCodecTypeVideo)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("register h264 codec (%s): %w", profile.fmtp, err)
		}
	}

	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=0",
		},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("register opus codec: %w", err)
	}

	i := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, i); err != nil {
		return nil, nil, nil, nil, fmt.Errorf("register default interceptors: %w", err)
	}

	udpConn := cfg.UDPConn
	var ownedUDP bool
	if udpConn == nil {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: cfg.UDPPort})
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("listen udp4 :%d: %w", cfg.UDPPort, err)
		}
		udpConn = conn
		ownedUDP = true
	}

	tcpLn := cfg.TCPListener
	if !cfg.DirectUDP && tcpLn == nil {
		ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero, Port: cfg.TCPPort})
		if err != nil {
			if ownedUDP {
				_ = udpConn.Close()
			}
			return nil, nil, nil, nil, fmt.Errorf("listen tcp4 :%d: %w", cfg.TCPPort, err)
		}
		tcpLn = ln
	}

	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, udpConn))
	networkTypes := []webrtc.NetworkType{webrtc.NetworkTypeUDP4}
	if tcpLn != nil {
		se.SetICETCPMux(webrtc.NewICETCPMux(nil, tcpLn, 8))
		networkTypes = append(networkTypes, webrtc.NetworkTypeTCP4)
	}
	se.SetNetworkTypes(networkTypes)
	if cfg.TailscaleIP != "" {
		se.SetNAT1To1IPs([]string{cfg.TailscaleIP}, webrtc.ICECandidateTypeHost)
	}
	if cfg.IncludeLoopback {
		se.SetIncludeLoopbackCandidate(true)
	}

	api := webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithSettingEngine(se),
		webrtc.WithInterceptorRegistry(i),
	)

	return api, iceServers, udpConn, tcpLn, nil
}

// NewManager creates a WebRTC session manager backed by the given Remote Play engine.
func NewManager(cfg ManagerConfig, rpEngine remoteplay.Engine) (*Manager, error) {
	api, iceServers, udpConn, tcpLn, err := newWebRTCAPI(cfg)
	if err != nil {
		return nil, err
	}
	gracePeriod := cfg.GracePeriod
	if gracePeriod <= 0 {
		gracePeriod = defaultGracePeriod
	}
	return &Manager{
		api:         api,
		iceServers:  iceServers,
		directUDP:   cfg.DirectUDP,
		udpConn:     udpConn,
		tcpLn:       tcpLn,
		rpEngine:    rpEngine,
		gracePeriod: gracePeriod,
		sessions:    make(map[string]*consoleSession),
		starting:    make(map[string]chan struct{}),
	}, nil
}
