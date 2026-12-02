package webrtc

import (
	"errors"
	"strings"

	"github.com/pion/ice/v4"
	"github.com/pion/sdp/v3"
	"github.com/pion/stun/v4"
	pion "github.com/pion/webrtc/v4"
)

const directConnectionFailed = "无法建立 UDP 直连，串流已停止。请检查双方网络的 NAT 和 UDP 设置。"

func stunICEServers(urls []string) ([]pion.ICEServer, error) {
	var servers []pion.ICEServer
	for _, raw := range urls {
		uri, err := stun.ParseURI(raw)
		if err != nil || !strings.HasPrefix(raw, "stun:") || uri.Scheme != stun.SchemeTypeSTUN ||
			uri.Proto != stun.ProtoTypeUDP || uri.Host == "" || uri.Port < 1 || uri.Port > 65535 {
			return nil, errors.New("ICE server must be a valid stun:host[:port] UDP URL")
		}
		servers = append(servers, pion.ICEServer{URLs: []string{raw}})
	}
	return servers, nil
}

func directCandidate(raw string) bool {
	candidate, err := ice.UnmarshalCandidate(raw)
	return err == nil && !candidate.NetworkType().IsTCP() &&
		candidate.Type() != ice.CandidateTypeRelay && candidate.Type() != ice.CandidateTypeUnspecified
}

func filterDirectAttributes(attrs []sdp.Attribute) []sdp.Attribute {
	kept := attrs[:0]
	for _, attr := range attrs {
		if attr.Key != "candidate" || directCandidate(attr.Value) {
			kept = append(kept, attr)
		}
	}
	return kept
}

func directOffer(raw string) (string, error) {
	var description sdp.SessionDescription
	if err := description.Unmarshal([]byte(raw)); err != nil {
		return "", err
	}
	description.Attributes = filterDirectAttributes(description.Attributes)
	for _, media := range description.MediaDescriptions {
		media.Attributes = filterDirectAttributes(media.Attributes)
	}
	data, err := description.Marshal()
	return string(data), err
}

func directPair(pair *pion.ICECandidatePair) bool {
	if pair == nil || pair.Local == nil || pair.Remote == nil {
		return false
	}
	for _, candidate := range []*pion.ICECandidate{pair.Local, pair.Remote} {
		if candidate.Protocol != pion.ICEProtocolUDP {
			return false
		}
		switch candidate.Typ {
		case pion.ICECandidateTypeHost, pion.ICECandidateTypeSrflx, pion.ICECandidateTypePrflx:
		default:
			return false
		}
	}
	return true
}

func (m *Manager) rejectDirectPair(cs *consoleSession, pc *pion.PeerConnection, gen uint64) {
	m.mu.Lock()
	cs.mu.Lock()
	active := m.sessions[cs.consoleID] == cs && !cs.stopped && cs.pc == pc && cs.pcGen == gen
	send := cs.send
	if active {
		delete(m.sessions, cs.consoleID)
	}
	cs.mu.Unlock()
	m.mu.Unlock()
	if active {
		cs.stopAndClose(true)
		if send != nil {
			send(SignalingEvent{Type: "status", State: "error", Message: directConnectionFailed})
		}
	}
}
