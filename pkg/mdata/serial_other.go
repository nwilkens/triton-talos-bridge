//go:build !linux

package mdata

import (
	"fmt"
	"runtime"
)

// NewSerialTransport is only supported on Linux (Talos runs on Linux).
func NewSerialTransport(path string) (*SerialTransport, error) {
	return nil, fmt.Errorf("serial transport not supported on %s", runtime.GOOS)
}
