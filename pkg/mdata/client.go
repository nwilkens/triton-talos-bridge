package mdata

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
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

	slog.Debug("mdata: starting V2 negotiation")

	// Send empty line to test connection
	if _, err := c.transport.Write([]byte("\n")); err != nil {
		return fmt.Errorf("negotiate probe: %w", err)
	}

	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return fmt.Errorf("negotiate probe response: %w", err)
	}

	resp = strings.TrimSpace(resp)
	slog.Info("mdata: negotiate probe response", "resp", resp, "len", len(resp))

	// SmartOS metadata agents respond differently: older agents return
	// "invalid command", newer bhyve agents return "FAILURE".
	// Both confirm the serial connection is alive.
	if resp != "invalid command" && resp != "FAILURE" {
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
	slog.Info("mdata: negotiate V2 response", "resp", resp)

	if resp != "V2_OK" {
		return fmt.Errorf("V2 negotiation failed: %q", resp)
	}

	c.negotiated = true
	slog.Info("mdata: V2 negotiation complete")

	return nil
}

// sendCommand sends a V2 command and returns the parsed response.
// Caller must hold c.mu.
func (c *Client) sendCommand(command, payload string) (*ParsedFrame, error) {
	reqID := generateRequestID()
	frame := EncodeFrame(reqID, command, payload)

	slog.Debug("mdata: sending frame", "cmd", command, "req_id", reqID, "frame_len", len(frame), "frame", strings.TrimSpace(string(frame)))

	if _, err := c.transport.Write(frame); err != nil {
		return nil, fmt.Errorf("write frame: %w", err)
	}

	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	slog.Debug("mdata: raw response", "cmd", command, "resp_len", len(resp), "resp", strings.TrimSpace(resp))

	f, err := DecodeFrame(resp)
	if err != nil {
		slog.Warn("mdata: decode failed", "cmd", command, "error", err, "raw", strings.TrimSpace(resp))
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if f.RequestID != reqID {
		slog.Warn("mdata: request ID mismatch", "cmd", command, "sent", reqID, "got", f.RequestID)
		return nil, fmt.Errorf("request ID mismatch: sent %s, got %s", reqID, f.RequestID)
	}

	slog.Debug("mdata: response parsed", "cmd", command, "status", f.Status, "has_payload", f.Payload != "")

	return f, nil
}

// Get retrieves a metadata key value.
func (c *Client) Get(key string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.negotiate(); err != nil {
		return "", err
	}

	slog.Debug("mdata: GET", "key", key)

	f, err := c.sendCommand("GET", key)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", key, err)
	}

	if f.Status == StatusNotFound {
		slog.Debug("mdata: GET not found", "key", key)
		return "", ErrNotFound
	}

	if f.Status != StatusSuccess {
		slog.Warn("mdata: GET failed", "key", key, "status", f.Status)
		return "", fmt.Errorf("GET %s: status %s", key, f.Status)
	}

	if f.Payload == "" {
		return "", nil
	}

	val, err := DecodePayload(f.Payload)
	if err != nil {
		slog.Warn("mdata: GET payload decode failed", "key", key, "error", err, "raw_payload", f.Payload)
		return "", err
	}

	slog.Debug("mdata: GET success", "key", key, "value_len", len(val))

	return val, nil
}

// Put sets a metadata key to the given value.
func (c *Client) Put(key, value string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.negotiate(); err != nil {
		return err
	}

	payload := EncodePutPayload(key, value)

	slog.Info("mdata: PUT", "key", key, "value_len", len(value), "payload_len", len(payload))

	f, err := c.sendCommand("PUT", payload)
	if err != nil {
		return fmt.Errorf("PUT %s: %w", key, err)
	}

	if f.Status != StatusSuccess {
		reason := f.Payload
		if decoded, err := DecodePayload(f.Payload); err == nil && decoded != "" {
			reason = decoded
		}
		slog.Warn("mdata: PUT failed", "key", key, "status", f.Status, "reason", reason)
		return fmt.Errorf("PUT %s: status %s: %s", key, f.Status, reason)
	}

	slog.Info("mdata: PUT success", "key", key)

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
		slog.Warn("mdata: KEYS failed", "status", f.Status)
		return nil, fmt.Errorf("KEYS: status %s", f.Status)
	}

	if f.Payload == "" {
		slog.Debug("mdata: KEYS returned empty")
		return nil, nil
	}

	decoded, err := DecodePayload(f.Payload)
	if err != nil {
		slog.Warn("mdata: KEYS decode failed", "error", err, "raw_payload", truncate(f.Payload, 200))
		return nil, fmt.Errorf("KEYS decode: %w", err)
	}

	keys := strings.Split(strings.TrimSpace(decoded), "\n")
	slog.Info("mdata: KEYS success", "count", len(keys), "keys", keys)

	return keys, nil
}

// Delete removes a metadata key.
func (c *Client) Delete(key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.negotiate(); err != nil {
		return err
	}

	slog.Debug("mdata: DELETE", "key", key)

	f, err := c.sendCommand("DELETE", key)
	if err != nil {
		return fmt.Errorf("DELETE %s: %w", key, err)
	}

	if f.Status != StatusSuccess {
		slog.Warn("mdata: DELETE failed", "key", key, "status", f.Status)
		return fmt.Errorf("DELETE %s: status %s", key, f.Status)
	}

	slog.Debug("mdata: DELETE success", "key", key)

	return nil
}

// Close closes the underlying transport.
func (c *Client) Close() error {
	return c.transport.Close()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ErrNotFound is returned when a metadata key does not exist.
var ErrNotFound = fmt.Errorf("key not found")
