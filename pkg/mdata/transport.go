package mdata

import "os"

const DefaultSerialPath = "/dev/ttyS1"

// SerialTransport manages the serial port connection to the mdata agent.
type SerialTransport struct {
	path string
	f    *os.File
}

// Write sends data to the serial port.
func (s *SerialTransport) Write(data []byte) (int, error) {
	return s.f.Write(data)
}

// Read reads data from the serial port.
func (s *SerialTransport) Read(buf []byte) (int, error) {
	return s.f.Read(buf)
}

// Close closes the serial port.
func (s *SerialTransport) Close() error {
	return s.f.Close()
}
