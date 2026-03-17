package mdata

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Transport is the interface for the underlying communication channel.
type Transport interface {
	io.ReadWriteCloser
}

// Client implements the Triton mdata V2 protocol.
type Client struct {
	transport  Transport
	reader     *bufio.Reader
	mu         sync.Mutex
	negotiated bool
}

// NewClient creates a new mdata client using the provided transport.
func NewClient(t Transport) *Client {
	return &Client{
		transport: t,
		reader:    bufio.NewReader(t),
	}
}

// NewSerialClient creates a client connected to the default serial port.
func NewSerialClient(path string) (*Client, error) {
	t, err := NewSerialTransport(path)
	if err != nil {
		return nil, err
	}

	return NewClient(t), nil
}

// negotiate performs the V2 protocol handshake. Caller must hold c.mu.
func (c *Client) negotiate() error {
	if c.negotiated {
		return nil
	}

	// Send empty line to test connection
	if _, err := c.transport.Write([]byte("\n")); err != nil {
		return fmt.Errorf("negotiate probe: %w", err)
	}

	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("negotiate probe response: %w", err)
	}

	resp = strings.TrimSpace(resp)
	if resp != "invalid command" {
		return fmt.Errorf("unexpected probe response: %q", resp)
	}

	// Request V2 protocol
	if _, err := c.transport.Write([]byte("NEGOTIATE V2\n")); err != nil {
		return fmt.Errorf("negotiate V2: %w", err)
	}

	resp, err = c.reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("negotiate V2 response: %w", err)
	}

	resp = strings.TrimSpace(resp)
	if resp != "V2_OK" {
		return fmt.Errorf("V2 negotiation failed: %q", resp)
	}

	c.negotiated = true

	return nil
}

// sendCommand sends a V2 command and returns the parsed response.
// Caller must hold c.mu.
func (c *Client) sendCommand(command, payload string) (*ParsedFrame, error) {
	reqID := generateRequestID()
	frame := EncodeFrame(reqID, command, payload)

	if _, err := c.transport.Write(frame); err != nil {
		return nil, fmt.Errorf("write frame: %w", err)
	}

	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	f, err := DecodeFrame(resp)
	if err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if f.RequestID != reqID {
		return nil, fmt.Errorf("request ID mismatch: sent %s, got %s", reqID, f.RequestID)
	}

	return f, nil
}

// Get retrieves a metadata key value.
func (c *Client) Get(key string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.negotiate(); err != nil {
		return "", err
	}

	f, err := c.sendCommand("GET", key)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", key, err)
	}

	if f.Status == StatusNotFound {
		return "", ErrNotFound
	}

	if f.Status != StatusSuccess {
		return "", fmt.Errorf("GET %s: status %s", key, f.Status)
	}

	if f.Payload == "" {
		return "", nil
	}

	return DecodePayload(f.Payload)
}

// Put sets a metadata key to the given value.
func (c *Client) Put(key, value string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.negotiate(); err != nil {
		return err
	}

	payload := EncodePutPayload(key, value)

	f, err := c.sendCommand("PUT", payload)
	if err != nil {
		return fmt.Errorf("PUT %s: %w", key, err)
	}

	if f.Status != StatusSuccess {
		return fmt.Errorf("PUT %s: status %s", key, f.Status)
	}

	return nil
}

// List returns all metadata keys.
func (c *Client) List() ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.negotiate(); err != nil {
		return nil, err
	}

	f, err := c.sendCommand("KEYS", "")
	if err != nil {
		return nil, fmt.Errorf("KEYS: %w", err)
	}

	if f.Status != StatusSuccess {
		return nil, fmt.Errorf("KEYS: status %s", f.Status)
	}

	if f.Payload == "" {
		return nil, nil
	}

	decoded, err := DecodePayload(f.Payload)
	if err != nil {
		return nil, fmt.Errorf("KEYS decode: %w", err)
	}

	keys := strings.Split(strings.TrimSpace(decoded), "\n")

	return keys, nil
}

// Delete removes a metadata key.
func (c *Client) Delete(key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.negotiate(); err != nil {
		return err
	}

	f, err := c.sendCommand("DELETE", key)
	if err != nil {
		return fmt.Errorf("DELETE %s: %w", key, err)
	}

	if f.Status != StatusSuccess {
		return fmt.Errorf("DELETE %s: status %s", key, f.Status)
	}

	return nil
}

// Close closes the underlying transport.
func (c *Client) Close() error {
	return c.transport.Close()
}

// ErrNotFound is returned when a metadata key does not exist.
var ErrNotFound = fmt.Errorf("key not found")
