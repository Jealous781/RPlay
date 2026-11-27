//go:build !chiaki

package chiaki

import (
	"errors"

	"rplay/internal/remoteplay"
)

// Available reports whether the binary was compiled with libchiaki CGo support.
func Available() bool {
	return false
}

// SetLogLevel validates the level; there is no libchiaki to configure.
func SetLogLevel(level string) error {
	_, err := ParseLogLevel(level)
	return err
}

// NewEngine returns an error when the binary was built without the chiaki tag.
func NewEngine() (remoteplay.Engine, error) {
	return nil, errors.New("libchiaki engine is unavailable: binary was built without -tags chiaki")
}
