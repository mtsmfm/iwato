package hostterm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"iwato/internal/termd"
)

// ErrLost is Held's error when its stream ended before the terminal did (the
// daemon or the connection to the sandbox): attaching again may work.
var ErrLost = errors.New("the connection to the sandbox was lost")

// Stream is what a Held's messages go over.
type Stream interface {
	io.ReadWriteCloser
	CloseWrite() error
}

// Held is a terminal that the sandbox's daemon (internal/termd) keeps. Closing
// it leaves the terminal running; Kill ends it.
type Held struct {
	p       Stream
	r       io.Reader
	Hello   termd.Hello
	wmu     sync.Mutex
	pending []byte
	closed  atomic.Bool
	cwdMu   sync.Mutex  // one cwd question at a time
	cwd     chan string // its answer
	gone    func()
	program atomic.Pointer[string]
}

// NewHeld is the attachment that began with hello; the daemon's further messages
// come from r.
func NewHeld(s Stream, r io.Reader, hello termd.Hello) *Held {
	return &Held{p: s, r: r, Hello: hello, cwd: make(chan string, 1)}
}

// Program: see Programmer.
func (h *Held) Program() string {
	if p := h.program.Load(); p != nil {
		return *p
	}
	return h.Hello.Program
}

// Statuses: see Statuser. Call it before the first Read.
func (h *Held) Statuses(gone func()) (replay, at int64, ok bool) {
	if !termd.Has(h.Hello.Version, h.Hello.Capabilities, termd.CapStatus) {
		return 0, 0, false
	}
	h.gone = gone
	if h.Hello.Gone > h.Hello.Offset {
		at = int64(h.Hello.Gone - h.Hello.Offset)
	}
	return int64(h.Hello.Replay), at, true
}

// Read returns the terminal's output: io.EOF once it ended, ErrLost
// when its stream did first.
func (h *Held) Read(b []byte) (int, error) {
	for len(h.pending) == 0 {
		kind, payload, err := termd.ReadMessage(h.r)
		if err != nil {
			if h.closed.Load() {
				return 0, io.EOF
			}
			return 0, ErrLost
		}
		switch kind {
		case termd.KindOutput:
			h.pending = payload
		case termd.KindExit:
			return 0, io.EOF
		case termd.KindError:
			e := &termd.Error{}
			if json.Unmarshal(payload, e) != nil {
				return 0, ErrLost
			}
			return 0, e
		case termd.KindGone:
			if h.gone != nil {
				h.gone()
			}
		case termd.KindProgram:
			name := string(payload)
			h.program.Store(&name)
		case termd.KindCwd:
			select {
			case h.cwd <- string(payload):
			default:
			}
		}
	}
	n := copy(b, h.pending)
	h.pending = h.pending[n:]
	return n, nil
}

func (h *Held) send(kind byte, p []byte) error {
	h.wmu.Lock()
	defer h.wmu.Unlock()
	return termd.WriteMessage(h.p, kind, p)
}

func (h *Held) Write(b []byte) (int, error) {
	for off := 0; off < len(b); off += 64 << 10 {
		if err := h.send(termd.KindInput, b[off:min(len(b), off+64<<10)]); err != nil {
			return off, err
		}
	}
	return len(b), nil
}

func (h *Held) Resize(cols, rows int) error {
	return h.send(termd.KindResize, termd.ResizePayload(cols, rows))
}

// ResizePixels is Resize with the size in pixels, which only daemons with
// CapPixels take (older ones drop such a resize).
func (h *Held) ResizePixels(cols, rows, width, height int) error {
	if !termd.Has(h.Hello.Version, h.Hello.Capabilities, termd.CapPixels) || width <= 0 || height <= 0 {
		return h.Resize(cols, rows)
	}
	return h.send(termd.KindResize, termd.ResizePixelsPayload(cols, rows, width, height))
}

// Cwd asks the daemon for the terminal's working directory ("" when it
// does not know or cannot tell). The answer comes through Read.
func (h *Held) Cwd(ctx context.Context) string {
	if !termd.Has(h.Hello.Version, h.Hello.Capabilities, termd.CapCwd) {
		return ""
	}
	h.cwdMu.Lock()
	defer h.cwdMu.Unlock()
	select {
	case <-h.cwd: // a late answer to an earlier question
	default:
	}
	if h.send(termd.KindCwd, nil) != nil {
		return ""
	}
	select {
	case dir := <-h.cwd:
		return dir
	case <-ctx.Done():
		return ""
	}
}

// Kill ends the terminal; its exit ends the output.
func (h *Held) Kill() error { return h.send(termd.KindEnd, nil) }

// Close detaches; the terminal keeps running.
func (h *Held) Close() error {
	h.closed.Store(true)
	_ = h.p.CloseWrite()
	return h.p.Close()
}
