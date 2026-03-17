//go:build linux

package mdata

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// NewSerialTransport opens and configures the serial port for mdata V2 protocol.
func NewSerialTransport(path string) (*SerialTransport, error) {
	f, err := os.OpenFile(path, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("open serial %s: %w", path, err)
	}

	fd := int(f.Fd())

	termios, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("get termios: %w", err)
	}

	// Raw mode: disable canonical processing, echo, signals
	termios.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	termios.Oflag &^= unix.OPOST
	termios.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	termios.Cflag &^= unix.CSIZE | unix.PARENB
	termios.Cflag |= unix.CS8 | unix.CLOCAL | unix.CREAD

	// 9600 baud (virtual serial, rate is irrelevant but matches mdata-client)
	termios.Cflag &^= unix.CBAUD
	termios.Cflag |= unix.B9600

	// Blocking read with no timeout
	termios.Cc[unix.VMIN] = 1
	termios.Cc[unix.VTIME] = 0

	if err := unix.IoctlSetTermios(fd, unix.TCSETS, termios); err != nil {
		f.Close()
		return nil, fmt.Errorf("set termios: %w", err)
	}

	return &SerialTransport{path: path, f: f}, nil
}
