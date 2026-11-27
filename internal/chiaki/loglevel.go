package chiaki

import (
	"fmt"
	"strings"
)

// libchiaki log categories (chiaki/log.h). They are flags, not an ordered
// scale; VERBOSE is the noisiest (per-packet), DEBUG the next.
const (
	logError   = 1 << 0
	logWarning = 1 << 1
	logInfo    = 1 << 2
	logVerbose = 1 << 3
	logDebug   = 1 << 4
)

// LogLevels lists the values accepted by ParseLogLevel, quietest first.
var LogLevels = []string{"error", "warning", "info", "debug", "verbose"}

// ParseLogLevel turns a level name into the libchiaki category mask that
// includes that level and everything more important.
func ParseLogLevel(level string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error":
		return logError, nil
	case "warning", "warn":
		return logError | logWarning, nil
	case "", "info":
		return logError | logWarning | logInfo, nil
	case "debug":
		return logError | logWarning | logInfo | logDebug, nil
	case "verbose", "all":
		return logError | logWarning | logInfo | logDebug | logVerbose, nil
	}
	return 0, fmt.Errorf("unknown log level %q (want one of %s)", level, strings.Join(LogLevels, ", "))
}
