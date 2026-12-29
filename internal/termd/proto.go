// Package termd keeps a sandbox's terminals alive across Iwato restarts: a
// daemon in the sandbox (ServeListener, run by iwato-init) owns every
// terminal's PTY and process, and Iwato reaches its socket through the
// sandbox's bridge.
//
// Versions: a running sandbox keeps the daemon it was started with, so Iwato's
// may be newer. The daemon tells its Version and Capabilities in each list and
// hello, and Iwato uses what it has. A message or field is never changed in a
// way an older side cannot read: new ones are added.
//
// Messages are a kind byte, a big-endian uint32 length and the payload, as
// in internal/termsync.
//
// From Iwato to the daemon, first on its connection:
//
//	'O' open: JSON Open; then input, resize and kill as below
//	'L' list: the daemon answers 'l' and closes
//	'K' kill: JSON Kill; the daemon answers 'k' (or 'e') once it ended
//	'S' sftp: the daemon answers 'R' (or 'e'); SFTP bytes follow
//	'D' dial: JSON Forward; the daemon answers 'R' (or 'e'); the port's bytes
//	    follow
//	'V' env: JSON Env; the daemon answers 'R' (or 'e') and closes
//	'C' run: JSON Run, then the program's input; the daemon answers 'o' as
//	    the program writes and 'q' at its end, or 'e'
//	'H' ssh: the daemon answers 'R' (or 'e'); an SSH connection follows
//
// The client sends nothing after 'S', 'D' or 'H' until 'R' (OpenStream).
//
// On an open connection, from Iwato:
//
//	'i' input: bytes for the terminal
//	'r' resize: uint16 cols, rows [, width, height] (the pixels: daemons
//	    with CapPixels)
//	'x' kill: end the terminal (its exit follows)
//	'w' cwd: ask for the working directory (daemons with CapCwd)
//
// From the daemon:
//
//	'h' hello: JSON Hello, first; the terminal's recent output follows
//	'o' output: bytes the terminal wrote
//	'q' exit: JSON Exit; the terminal ended, the connection ends
//	'e' error: JSON Error, instead of hello (or of a list or kill answer)
//	'l' list: JSON List
//	'k' killed: the kill's answer
//	'g' gone: the program that had the terminal's foreground (its process
//	    group's leader) ended or was stopped (CapStatus); its output came
//	    before
//	'w' cwd: the working directory of the terminal's foreground process
//	    (else its first process), empty when unknown
//	'p' program: the name of the program in the terminal's foreground,
//	    each time it changed (CapProgram), empty when unknown
package termd

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"regexp"
)

// Version is the daemon's version.
const Version = 2

// Capabilities: what a daemon serves.
const (
	CapTerminals = "terminals"
	// CapCwd: the cwd message.
	CapCwd = "cwd"
	// CapPixels: a resize can carry the size in pixels.
	CapPixels = "pixels"
	// CapStatus: 'g' messages, and the hello's Replay and Gone.
	CapStatus = "status"
	// CapProgram: 'p' messages, and the hello's Program.
	CapProgram = "program"
	// CapSFTPStream, CapForward, CapEnv and CapRun: 'S', 'D', 'V' and 'C'.
	CapSFTPStream = "sftp-stream"
	CapForward    = "forward"
	CapEnv        = "env"
	CapRun        = "run"
	// CapSSH: 'H'.
	CapSSH = "ssh"
)

// Capabilities are this daemon's.
var Capabilities = []string{CapTerminals, CapCwd, CapPixels, CapStatus, CapProgram, CapSFTPStream, CapForward, CapEnv, CapRun, CapSSH}

// MaxMessage bounds one message's payload.
const MaxMessage = 1 << 20

// Message kinds.
const (
	KindOpen    byte = 'O'
	KindList    byte = 'L'
	KindKill    byte = 'K'
	KindInput   byte = 'i'
	KindResize  byte = 'r'
	KindEnd     byte = 'x'
	KindHello   byte = 'h'
	KindOutput  byte = 'o'
	KindExit    byte = 'q'
	KindError   byte = 'e'
	KindListed  byte = 'l'
	KindKilled  byte = 'k'
	KindCwd     byte = 'w'
	KindGone    byte = 'g'
	KindProgram byte = 'p'
	KindSFTP    byte = 'S'
	KindDial    byte = 'D'
	KindEnv     byte = 'V'
	KindRun     byte = 'C'
	KindSSH     byte = 'H'
	KindReady   byte = 'R'
)

// MaxTerminals bounds the terminals one daemon runs (Iwato's maxTerminals).
const MaxTerminals = 8

// RingSize is how much recent output a terminal keeps for an attach.
const RingSize = 1 << 20

// Open asks for a terminal: the one named, or, when it is not running and
// Cmd is given, a new one running Cmd with Env in Dir on a Cols×Rows PTY.
// A size of 0×0 keeps the terminal's.
type Open struct {
	Name string   `json:"name"`
	Cols int      `json:"cols"`
	Rows int      `json:"rows"`
	Cmd  []string `json:"cmd,omitempty"`
	Env  []string `json:"env,omitempty"`
	Dir  string   `json:"dir,omitempty"`
}

// Hello starts an attachment. Started and DaemonStarted are Unix
// milliseconds; Offset is the position in the terminal's output where the
// replayed output starts (bytes before it are gone), Replay its length and
// Gone the position in the output of the last 'g' (0: none); Program is the
// one in the foreground.
type Hello struct {
	Version       int      `json:"version"`
	Capabilities  []string `json:"capabilities,omitempty"`
	DaemonStarted int64    `json:"daemonStarted"`
	Started       int64    `json:"started"`
	Created       bool     `json:"created"`
	Cols          int      `json:"cols"`
	Rows          int      `json:"rows"`
	Offset        uint64   `json:"offset"`
	Replay        uint64   `json:"replay,omitempty"`
	Gone          uint64   `json:"gone,omitempty"`
	Program       string   `json:"program,omitempty"`
}

// Exit is a terminal's end: its process's exit status (128+signal when a
// signal ended it).
type Exit struct {
	Status int `json:"status"`
}

// Error codes.
const (
	ErrAbsent      = "absent"      // no such terminal, and no command to start one
	ErrLimit       = "limit"       // MaxTerminals are running
	ErrInvalid     = "invalid"     // a bad request
	ErrStart       = "start"       // the command did not start
	ErrUnavailable = "unavailable" // the request could not be done
	ErrRefused     = "refused"     // nothing answers on the port, or it is reserved
)

// Error is a refused request.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// Kill names the terminal to end.
type Kill struct {
	Name string `json:"name"`
}

// Forward names the port of the sandbox's loopback to connect to.
type Forward struct {
	Port uint16 `json:"port"`
}

// Run is a program without a terminal. It ends when its client goes away.
type Run struct {
	Cmd []string `json:"cmd"`
	Env []string `json:"env,omitempty"`
}

// Env is every variable Iwato sets, replacing the ones it set before: new
// terminals get them, and shells that read the env file (EnvScript).
type Env struct {
	Vars map[string]string `json:"vars"`
}

// OpenStream sends an 'S', 'D', 'H' or 'V' request and waits for its answer. After
// it, rw carries the stream's bytes.
func OpenStream(rw io.ReadWriter, kind byte, v any) error {
	if err := WriteJSON(rw, kind, v); err != nil {
		return err
	}
	k, p, err := ReadMessage(rw)
	if err != nil {
		return err
	}
	if k == KindReady {
		return nil
	}
	e := &Error{}
	if k != KindError || json.Unmarshal(p, e) != nil {
		return errors.New("termd: unexpected answer")
	}
	return e
}

// Terminal is one running terminal in a List.
type Terminal struct {
	Name    string `json:"name"`
	Started int64  `json:"started"`
	Cols    int    `json:"cols"`
	Rows    int    `json:"rows"`
}

// List is the daemon's version, capabilities, executable and running terminals.
type List struct {
	Version       int        `json:"version"`
	Capabilities  []string   `json:"capabilities,omitempty"`
	Path          string     `json:"path,omitempty"`
	DaemonStarted int64      `json:"daemonStarted"`
	Terminals     []Terminal `json:"terminals"`
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ValidName accepts Iwato's terminal names.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// WriteMessage writes one message.
func WriteMessage(w io.Writer, kind byte, payload []byte) error {
	_, err := w.Write(Message(kind, payload))
	return err
}

// Message encodes one message.
func Message(kind byte, payload []byte) []byte {
	b := append([]byte{kind, 0, 0, 0, 0}, payload...)
	binary.BigEndian.PutUint32(b[1:5], uint32(len(payload)))
	return b
}

// WriteJSON writes a message whose payload is v in JSON.
func WriteJSON(w io.Writer, kind byte, v any) error {
	p, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteMessage(w, kind, p)
}

// ErrTooLarge is ReadMessage's error for a length over MaxMessage (also
// what reading something that is not this protocol usually gives).
var ErrTooLarge = errors.New("termd: message too large")

// ReadMessage reads one message.
func ReadMessage(r io.Reader) (byte, []byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > MaxMessage {
		return 0, nil, ErrTooLarge
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, err
	}
	return head[0], payload, nil
}

// ResizePayload encodes a resize.
func ResizePayload(cols, rows int) []byte {
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, uint16(cols)), uint16(rows))
}

// ResizePixelsPayload encodes a resize with the size in pixels.
func ResizePixelsPayload(cols, rows, width, height int) []byte {
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(ResizePayload(cols, rows), uint16(width)), uint16(height))
}

// ParseResize decodes a resize; width and height are 0 when it has none.
func ParseResize(p []byte) (cols, rows, width, height int, ok bool) {
	if len(p) != 4 && len(p) != 8 {
		return 0, 0, 0, 0, false
	}
	cols, rows = int(binary.BigEndian.Uint16(p)), int(binary.BigEndian.Uint16(p[2:]))
	if len(p) == 8 {
		width, height = int(binary.BigEndian.Uint16(p[4:])), int(binary.BigEndian.Uint16(p[6:]))
	}
	return cols, rows, width, height, true
}

// Ring keeps the last RingSize bytes of a terminal's output.
type Ring struct {
	buf   []byte
	total uint64 // bytes ever written
}

// NewRing returns a ring of size bytes.
func NewRing(size int) *Ring { return &Ring{buf: make([]byte, size)} }

func (r *Ring) Write(p []byte) {
	n := len(r.buf)
	r.total += uint64(len(p))
	if len(p) > n {
		p = p[len(p)-n:]
	}
	// p's first byte goes where the byte at output offset total-len(p) does.
	at := int((r.total - uint64(len(p))) % uint64(n))
	c := copy(r.buf[at:], p)
	copy(r.buf, p[c:])
}

// Total is how many bytes were ever written.
func (r *Ring) Total() uint64 { return r.total }

// Bytes returns what the ring keeps, oldest first, and the offset in the
// output of its first byte.
func (r *Ring) Bytes() ([]byte, uint64) {
	n := uint64(len(r.buf))
	if r.total <= n {
		return append([]byte(nil), r.buf[:r.total]...), 0
	}
	at := int(r.total % n)
	out := make([]byte, 0, n)
	out = append(out, r.buf[at:]...)
	out = append(out, r.buf[:at]...)
	return out, r.total - n
}
