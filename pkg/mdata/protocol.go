package mdata

import (
	"encoding/base64"
	"fmt"
	"hash/crc32"
	"math/rand"
	"strconv"
	"strings"
)

// V2 protocol framing for Triton mdata serial communication.
//
// Request frame:  V2 <body_len> <crc32_hex> <body>\n
// Response frame: V2 <body_len> <crc32_hex> <body>\n
//
// Where body = "<request_id> <command>[ <payload>]" for requests
// and   body = "<request_id> <status>[ <payload>]" for responses.

const (
	StatusSuccess  = "SUCCESS"
	StatusNotFound = "NOTFOUND"
	StatusFailure  = "FAILURE"
)

func generateRequestID() string {
	return fmt.Sprintf("%08x", rand.Uint32())
}

func crc32Hex(data string) string {
	c := crc32.ChecksumIEEE([]byte(data))
	return fmt.Sprintf("%08x", c)
}

// EncodeFrame builds a V2 protocol frame.
// The payload is base64-encoded per the V2 spec (section 4.3):
// the Payload field "must be BASE64-encoded so that its representation
// does not contain any invalid characters."
func EncodeFrame(reqID, command, payload string) []byte {
	body := reqID + " " + command
	if payload != "" {
		b64Payload := base64.StdEncoding.EncodeToString([]byte(payload))
		body += " " + b64Payload
	}

	c := crc32Hex(body)
	frame := fmt.Sprintf("V2 %d %s %s\n", len(body), c, body)

	return []byte(frame)
}

// ParsedFrame represents a decoded V2 protocol frame.
type ParsedFrame struct {
	RequestID string
	Status    string // for responses: SUCCESS, NOTFOUND, FAILURE
	Payload   string // raw payload (base64 for response data)
}

// DecodeFrame parses a V2 response frame.
func DecodeFrame(line string) (*ParsedFrame, error) {
	line = strings.TrimSpace(line)

	if !strings.HasPrefix(line, "V2 ") {
		return nil, fmt.Errorf("not a V2 frame: %q", line)
	}
	rest := line[3:]

	// Parse: <body_len> <crc32> <body>
	parts := strings.SplitN(rest, " ", 3)
	if len(parts) < 3 {
		return nil, fmt.Errorf("malformed V2 frame: %q", line)
	}

	bodyLen, err := strconv.Atoi(parts[0])
	if err != nil {
		return nil, fmt.Errorf("invalid body length: %w", err)
	}

	frameCRC := parts[1]
	body := parts[2]

	if len(body) != bodyLen {
		return nil, fmt.Errorf("body length mismatch: declared %d, actual %d", bodyLen, len(body))
	}

	computedCRC := crc32Hex(body)
	if frameCRC != computedCRC {
		return nil, fmt.Errorf("CRC mismatch: frame %s, computed %s", frameCRC, computedCRC)
	}

	// Parse body: <request_id> <status>[ <payload>]
	bodyParts := strings.SplitN(body, " ", 3)
	if len(bodyParts) < 2 {
		return nil, fmt.Errorf("malformed body: %q", body)
	}

	f := &ParsedFrame{
		RequestID: bodyParts[0],
		Status:    bodyParts[1],
	}
	if len(bodyParts) == 3 {
		f.Payload = bodyParts[2]
	}

	return f, nil
}

// EncodePutPayload encodes a key+value pair for PUT commands.
// Per spec section 5.4.1: "Each of the key and value are separately
// BASE64-encoded, and separated by a single space. This concatenated
// string is then, itself, BASE64-encoded as part of the regular
// framing process."
// EncodeFrame applies the outer (frame-level) base64 encoding.
func EncodePutPayload(key, value string) string {
	return base64.StdEncoding.EncodeToString([]byte(key)) +
		" " + base64.StdEncoding.EncodeToString([]byte(value))
}

// DecodePayload decodes a base64-encoded response payload.
func DecodePayload(payload string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", fmt.Errorf("base64 decode: %w", err)
	}

	return string(data), nil
}
