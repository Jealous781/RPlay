package chiaki

import "testing"

func TestParseLogLevel(t *testing.T) {
	prev := 0
	for _, level := range LogLevels {
		mask, err := ParseLogLevel(level)
		if err != nil {
			t.Fatalf("ParseLogLevel(%q): %v", level, err)
		}
		if mask&prev != prev || mask == prev {
			t.Fatalf("level %q (mask %#x) must include everything quieter levels show (%#x) and more", level, mask, prev)
		}
		prev = mask
	}
	if mask, _ := ParseLogLevel(""); mask != logError|logWarning|logInfo {
		t.Fatalf("default mask = %#x, want error|warning|info", mask)
	}
	if _, err := ParseLogLevel("loud"); err == nil {
		t.Fatalf("an unknown level was accepted")
	}
}
