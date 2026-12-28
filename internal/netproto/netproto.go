// Package netproto is what a sandbox's relay (internal/sandboxinit) and
// iwato-netd say to each other (ADR 0052). The relay opens one connection to
// SocketPath per outbound connection and sends a Request; netd answers with a
// Reply, and when that has no Code the connection's bytes follow in a Stream,
// as the program in the sandbox sent them (TLS included: netd inspects it).
//
// A message is a big-endian uint32 length and JSON. Either side may be older:
// fields are only added, and unknown ones ignored.
package netproto

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
)

// Dir is the volume with netd's sockets, read-only in a sandbox. SocketPath
// is a link to the current netd's, so that an update leaves the connections of
// the one before alone.
const (
	Dir        = "/.iwato-channel"
	SocketPath = Dir + "/" + current
	current    = "current.sock"
)

// SocketPathIn is SocketPath with the volume at dir.
func SocketPathIn(dir string) string { return filepath.Join(dir, current) }

// Kinds of request.
const (
	// KindConnect: to Host and Port.
	KindConnect = "connect"
	// KindPolicy: to netd's own HTTP API for the sandbox, http://policy.local.
	KindPolicy = "policy"
)

// Request starts a connection. Sandbox and Secret tell netd whose it is; Run
// is the start of the container it belongs to.
type Request struct {
	Sandbox string `json:"sandbox"`
	Secret  string `json:"secret"`
	Run     string `json:"run"`
	Kind    string `json:"kind"`
	Host    string `json:"host,omitempty"` // a name, or an IP address as the program gave it
	Port    uint16 `json:"port,omitempty"`
}

// Reply codes.
const (
	CodeDenied      = "denied"      // by the policy, before any byte
	CodeUnreachable = "unreachable" // the destination, or netd
	CodeInvalid     = "invalid"     // the request, or its secret
)

// Reply is netd's answer.
type Reply struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

func (r *Reply) Error() string { return r.Code + ": " + r.Message }

const maxMessage = 16 << 10

// Write writes one message.
func Write(w io.Writer, v any) error {
	p, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(p) > maxMessage {
		return errors.New("netproto: message too large")
	}
	_, err = w.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(p))), p...))
	return err
}

// Read reads one message, and nothing after it.
func Read(r io.Reader, v any) error {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n > maxMessage {
		return errors.New("netproto: message too large")
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return err
	}
	return json.Unmarshal(p, v)
}

// Start sends the request and waits for the answer. A refusal is a *Reply.
func Start(rw io.ReadWriter, q Request) error {
	if err := Write(rw, q); err != nil {
		return err
	}
	var r Reply
	if err := Read(rw, &r); err != nil {
		return err
	}
	if r.Code != "" {
		return &r
	}
	return nil
}
