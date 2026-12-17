package modulehost

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// Handshake is the one JSON line a module prints to stdout on startup.
type Handshake struct {
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Types           []string `json:"types"`
	ProtocolVersion int      `json:"protocol_version"`
	Socket          string   `json:"socket"`
}

// ReadHandshake reads exactly one line from r and parses it. Timeout is the
// caller's concern (the supervisor wraps this with the 5s handshake timeout).
func ReadHandshake(r io.Reader) (Handshake, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadBytes('\n')
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		if err != nil {
			return Handshake{}, fmt.Errorf("read handshake: %w", err)
		}
		return Handshake{}, fmt.Errorf("empty handshake line")
	}
	var h Handshake
	if err := json.Unmarshal(line, &h); err != nil {
		return Handshake{}, fmt.Errorf("parse handshake %q: %w", line, err)
	}
	return h, nil
}

// Validate checks the handshake against the installed manifest.
func (h Handshake) Validate(m Manifest) error {
	want := m.ProtocolVersion
	if want == 0 {
		want = ProtocolVersion
	}
	if h.ProtocolVersion != want {
		return fmt.Errorf("module %s announced protocol_version %d (its manifest declares %d)",
			m.Name, h.ProtocolVersion, want)
	}
	if h.Name != m.Name {
		return fmt.Errorf("module announced name %q but was installed as %q", h.Name, m.Name)
	}
	return nil
}
