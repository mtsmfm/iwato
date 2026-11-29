package hostterm

import (
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

// Recorder writes what a session's terminal receives, so that a broken
// screen can be reproduced later: the bytes the process output and the sizes
// the terminal was given, one JSON object per line.
//
//	{"k":"h","v":1,"at":"…","sandbox":"dev","term":"main","cols":80,"rows":24}
//	{"t":12,"k":"o","d":"<base64 of the output>"}
//	{"t":950,"k":"r","cols":120,"rows":40}
//	{"t":61000,"k":"e","why":"EOF"}
//
// t is the milliseconds since the header. Only the output is recorded, never
// the input, but the output holds whatever the program printed. Replaying the
// "o" lines into the same emulator (internal/screen), resizing at the "r"
// lines, gives the screen again. A resize is recorded where the session sees
// it, which can differ by a few output chunks from where the screen took it.
//
// At max bytes a recording goes on in a new part, when the session gives
// its screen's state (SetState): an "e" line ("next part") ends this one,
// and the next starts with its header (part 2, 3, …; t from 0 again) and an
// "s" line, the screen's state (screen.Term.State) for a replay to start
// from. Only output starts a part: it comes on the goroutine that feeds the
// screen, between chunks, so the state holds everything recorded before
// (a resize or the end past the limit stays in the full part). The limit
// counts from after the state line. Without the state it stops there. It
// also stops on the first write error: it never blocks or fails the session.
//
//	{"k":"h","v":1,"at":"…","sandbox":"dev","term":"main","cols":80,"rows":24,"part":2}
//	{"t":0,"k":"s","d":"<base64 of the state>"}
type Recorder struct {
	mu      sync.Mutex
	open    func(part int) io.WriteCloser
	state   func() ([]byte, error)
	head    TraceHeader
	part    int
	base    int64 // the part's bytes before its output (header and state)
	w       io.Closer
	cw      *countWriter
	enc     *json.Encoder
	start   time.Time
	max     int64
	stopped bool
}

// TraceHeader describes the session a recording is of.
type TraceHeader struct {
	Sandbox, Term string
	Cols, Rows    int
}

// TraceNext is the "e" line's reason when a part ends for the next.
const TraceNext = "next part"

type traceLine struct {
	T       int64  `json:"t"`
	K       string `json:"k"`
	V       int    `json:"v,omitempty"`
	At      string `json:"at,omitempty"`
	Sandbox string `json:"sandbox,omitempty"`
	Term    string `json:"term,omitempty"`
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
	D       []byte `json:"d,omitempty"`
	Why     string `json:"why,omitempty"`
	Part    int    `json:"part,omitempty"`
}

// NewRecorder starts a recording on open(1), and its later parts on
// open(2), …, which it closes; each part up to max bytes.
func NewRecorder(open func(part int) io.WriteCloser, h TraceHeader, max int64) *Recorder {
	r := &Recorder{open: open, head: h, max: max}
	r.begin(nil)
	return r
}

// SetState gives the screen's state for the next parts.
func (r *Recorder) SetState(state func() ([]byte, error)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.state = state
	r.mu.Unlock()
}

// begin opens the next part: its header, then the state it starts from.
func (r *Recorder) begin(state []byte) {
	r.part++
	w := r.open(r.part)
	r.w, r.cw, r.start = w, &countWriter{w: w}, time.Now()
	r.enc = json.NewEncoder(r.cw)
	part := 0
	if r.part > 1 {
		part = r.part
	}
	r.put(traceLine{K: "h", V: 1, At: r.start.UTC().Format(time.RFC3339Nano), Sandbox: r.head.Sandbox, Term: r.head.Term, Cols: r.head.Cols, Rows: r.head.Rows, Part: part})
	if state != nil {
		r.put(traceLine{K: "s", D: state})
	}
	r.base = r.cw.n
}

// put writes one line; the caller holds mu (or is the constructor).
func (r *Recorder) put(l traceLine) {
	if r.stopped {
		return
	}
	if r.cw.n-r.base >= r.max && (r.state == nil || l.K == "o") {
		var state []byte
		if r.state != nil {
			state, _ = r.state()
		}
		if state == nil {
			r.stopped = true
			_ = r.enc.Encode(traceLine{T: time.Since(r.start).Milliseconds(), K: "e", Why: "limit"})
			return
		}
		_ = r.enc.Encode(traceLine{T: time.Since(r.start).Milliseconds(), K: "e", Why: TraceNext})
		_ = r.w.Close()
		r.begin(state)
		if r.stopped {
			return
		}
		l.T = time.Since(r.start).Milliseconds()
	}
	if err := r.enc.Encode(l); err != nil {
		r.stopped = true
	}
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n += int64(n)
	return n, err
}

// Output records bytes the process output. Safe on a nil Recorder.
func (r *Recorder) Output(b []byte) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.put(traceLine{T: time.Since(r.start).Milliseconds(), K: "o", D: b})
}

// Resize records the terminal's size. Safe on a nil Recorder.
func (r *Recorder) Resize(cols, rows int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.head.Cols, r.head.Rows = cols, rows
	r.put(traceLine{T: time.Since(r.start).Milliseconds(), K: "r", Cols: cols, Rows: rows})
}

// End records why the output ended and closes the file. Safe on a nil
// Recorder.
func (r *Recorder) End(err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	why := "closed"
	if err != nil {
		why = err.Error()
	}
	r.put(traceLine{T: time.Since(r.start).Milliseconds(), K: "e", Why: why})
	r.stopped = true
	_ = r.w.Close()
}

// AsyncWriter hands writes to a goroutine, so that a slow or stuck
// destination (a process in a sandbox reached over the network) never holds
// up the session that records to it. The destination is opened by the
// goroutine, and what is written meanwhile waits in the queue. When the queue
// is full a Write fails, which stops the Recorder; when the destination
// cannot be opened or fails, what is written is dropped.
type AsyncWriter struct {
	ch   chan []byte
	once sync.Once
}

// ErrTraceBacklog is the error of a Write that finds the queue full.
var ErrTraceBacklog = errors.New("terminal recording is falling behind")

// NewAsyncWriter starts the goroutine, which calls open once; queue is the
// number of writes that may wait. An error from open is passed to failed.
func NewAsyncWriter(open func() (io.WriteCloser, error), failed func(error), queue int) *AsyncWriter {
	a := &AsyncWriter{ch: make(chan []byte, queue)}
	go func() {
		w, err := open()
		if err != nil {
			failed(err)
			w = nil
		}
		for b := range a.ch {
			if w == nil {
				continue
			}
			if _, err := w.Write(b); err != nil {
				failed(err)
				_ = w.Close()
				w = nil
			}
		}
		if w != nil {
			_ = w.Close()
		}
	}()
	return a
}

// Write queues a copy of b.
func (a *AsyncWriter) Write(b []byte) (int, error) {
	select {
	case a.ch <- append([]byte(nil), b...):
		return len(b), nil
	default:
		return 0, ErrTraceBacklog
	}
}

// Close lets the goroutine write what is queued, then close the destination.
// Write must not be called after it (the Recorder does not).
func (a *AsyncWriter) Close() error {
	a.once.Do(func() { close(a.ch) })
	return nil
}
