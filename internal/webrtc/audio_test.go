package webrtc

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOpusPacketDuration(t *testing.T) {
	cases := []struct {
		name string
		pkt  []byte
		want time.Duration
	}{
		{name: "celt_fb_10ms_ps5", pkt: []byte{30 << 3, 0x01}, want: 10 * time.Millisecond},
		{name: "celt_fb_20ms_1frame", pkt: []byte{31 << 3, 0x01}, want: 20 * time.Millisecond},
		{name: "celt_fb_10ms_2frames", pkt: []byte{(30 << 3) | 1, 0x01}, want: 20 * time.Millisecond},
		{name: "celt_fb_10ms_3frames", pkt: []byte{(30 << 3) | 3, 3, 0x01}, want: 30 * time.Millisecond},
		{name: "celt_fb_5ms", pkt: []byte{29 << 3, 0x01}, want: 5 * time.Millisecond},
	}

	for _, tc := range cases {
		if got := opusPacketDuration(tc.pkt); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestControlTriggerAndLEDSerialization(t *testing.T) {
	trig := controlTriggerMessage{
		Type:   "adaptiveTrigger",
		Side:   "right",
		Mode:   0x21,
		Params: []int{5, 15, 25, 0, 0, 0, 0, 0, 0, 0},
	}
	trigJSON, err := json.Marshal(trig)
	if err != nil {
		t.Fatalf("marshal trigger message: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(trigJSON, &decoded); err != nil {
		t.Fatalf("unmarshal trigger JSON: %v", err)
	}
	if decoded["type"] != "adaptiveTrigger" || decoded["side"] != "right" {
		t.Fatalf("unexpected trigger JSON fields: %v", decoded)
	}
	if _, isArr := decoded["params"].([]any); !isArr {
		t.Fatalf("expected params to serialize as JSON array of numbers, got %T (%v)", decoded["params"], decoded["params"])
	}

	led := controlLEDMessage{Type: "led", R: 10, G: 180, B: 255}
	ledJSON, err := json.Marshal(led)
	if err != nil {
		t.Fatalf("marshal LED message: %v", err)
	}
	if err := json.Unmarshal(ledJSON, &decoded); err != nil {
		t.Fatalf("unmarshal LED JSON: %v", err)
	}
	if decoded["type"] != "led" || decoded["r"] != float64(10) || decoded["g"] != float64(180) || decoded["b"] != float64(255) {
		t.Fatalf("unexpected LED JSON fields: %v", decoded)
	}
}
