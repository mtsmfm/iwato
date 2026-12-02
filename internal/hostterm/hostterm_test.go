package hostterm

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"iwato/internal/screen"
	"iwato/internal/termsync/termsynctest"
)

// fakeBackend echoes input as output, like a shell's terminal would.
type fakeBackend struct {
	r     *io.PipeReader
	w     *io.PipeWriter
	sizes chan [2]int
}

func newFake() *fakeBackend {
	r, w := io.Pipe()
	return &fakeBackend{r: r, w: w, sizes: make(chan [2]int, 8)}
}
func (f *fakeBackend) Read(b []byte) (int, error)  { return f.r.Read(b) }
func (f *fakeBackend) Write(b []byte) (int, error) { return f.w.Write(b) }
func (f *fakeBackend) Resize(c, r int) error       { f.sizes <- [2]int{c, r}; return nil }
func (f *fakeBackend) Close() error                { return f.w.Close() }

func attach(t *testing.T, s *Session, cols, rows int) (*Client, *termsynctest.Client) {
	t.Helper()
	c, err := s.Attach()
	if err != nil {
		t.Fatal(err)
	}
	v, err := termsynctest.Start(c, cols, rows)
	if err != nil {
		t.Fatal(err)
	}
	return c, v
}

func waitFor(t *testing.T, v *termsynctest.Client, want string) string {
	t.Helper()
	text, err := v.WaitFor(want, 5*time.Second)
	if err != nil {
		t.Fatalf("%v; got %q", err, text)
	}
	return text
}

func TestSessionOutlivesItsClients(t *testing.T) {
	f := newFake()
	s := New(f, 80, 24)
	// Output from before (a reattached process's replay) builds the screen.
	go f.w.Write([]byte("replayed\r\n"))
	c, v := attach(t, s, 80, 24)
	waitFor(t, v, "replayed")
	if err := v.Input([]byte("live-1\r\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, v, "live-1")
	c.Close()

	// A new client gets the screen so far, at its size.
	_, second := attach(t, s, 100, 30)
	if size := <-f.sizes; size != [2]int{100, 30} {
		t.Fatalf("resized to %v", size)
	}
	if out := waitFor(t, second, "live-1"); !strings.Contains(out, "replayed") {
		t.Fatalf("screen %q", out)
	}

	f.w.Close()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end with its output")
	}
	if err := second.Ended(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Attach(); err != ErrEnded {
		t.Fatal(err)
	}
}

func TestSizeSetRightAfterTheStartIsSentAgain(t *testing.T) {
	f := newFake()
	s := New(f, 80, 24)
	defer f.w.Close()
	attach(t, s, 100, 30)
	for i := range 2 {
		select {
		case size := <-f.sizes:
			if size != [2]int{100, 30} {
				t.Fatalf("resize %d to %v", i, size)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("resize %d did not come", i)
		}
	}
}

type bufCloser struct{ strings.Builder }

func (*bufCloser) Close() error { return nil }

// one is a recording's destination that has no later parts.
func one(w io.WriteCloser) func(int) io.WriteCloser {
	return func(part int) io.WriteCloser {
		if part > 1 {
			panic("a second part")
		}
		return w
	}
}

// At its limit a recorded session goes on in a new part that starts from
// the screen's state: replaying the last part alone gives the screen.
func TestRecorderGoesOnInParts(t *testing.T) {
	var parts []*bufCloser
	rec := NewRecorder(func(int) io.WriteCloser { b := &bufCloser{}; parts = append(parts, b); return b }, TraceHeader{Sandbox: "dev", Term: "main", Cols: 40, Rows: 10}, 4000)
	f := newFake()
	s := NewRecorded(f, 40, 10, rec)
	var all strings.Builder
	go func() {
		for i := range 400 {
			line := fmt.Sprintf("\x1b[3%dmline %d\x1b[0m 漢字\r\n", i%8, i)
			all.WriteString(line)
			f.w.Write([]byte(line))
		}
		f.w.Write([]byte("\x1b[5;3Hend"))
		f.w.Close()
	}()
	<-s.Done()
	if len(parts) < 3 {
		t.Fatalf("%d parts", len(parts))
	}
	var term *screen.Term
	for i, l := range strings.Split(strings.TrimSpace(parts[len(parts)-1].String()), "\n") {
		var r traceLine
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatal(err)
		}
		switch {
		case i == 0 && (r.K != "h" || r.Part != len(parts)):
			t.Fatalf("header %q", l)
		case i == 1 && r.K != "s":
			t.Fatalf("no state after the header: %q", l)
		case r.K == "s":
			var err error
			if term, err = screen.FromState(r.D); err != nil {
				t.Fatal(err)
			}
		case r.K == "o":
			term.Write(r.D)
		}
	}
	if !strings.Contains(parts[0].String(), `"why":"next part"`) {
		t.Error("the first part does not end for the next")
	}
	want := screen.New(40, 10)
	want.Write([]byte(all.String() + "\x1b[5;3Hend"))
	for y := range 10 {
		got, exp := screen.Text(screen.AppendRow(nil, term.Row(y).C, false)), screen.Text(screen.AppendRow(nil, want.Row(y).C, false))
		if got != exp {
			t.Errorf("row %d: %q, want %q", y, got, exp)
		}
	}
}

func TestRecorderKeepsOutputAndSizes(t *testing.T) {
	var out bufCloser
	rec := NewRecorder(one(&out), TraceHeader{Sandbox: "dev", Term: "main", Cols: 80, Rows: 24}, 1<<20)
	f := newFake()
	s := NewRecorded(f, 80, 24, rec)
	go f.w.Write([]byte("hello\r\n"))
	_, v := attach(t, s, 100, 30)
	waitFor(t, v, "hello")
	<-f.sizes
	f.w.Close()
	<-s.Done()

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 4 {
		t.Fatalf("lines %q", lines)
	}
	if !strings.HasPrefix(lines[0], `{"t":0,"k":"h","v":1,`) || !strings.Contains(lines[0], `"sandbox":"dev"`) || !strings.Contains(lines[0], `"cols":80`) {
		t.Errorf("header %q", lines[0])
	}
	text := out.String()
	// base64 of "hello\r\n"
	if !strings.Contains(text, `"k":"o","d":"aGVsbG8NCg=="`) {
		t.Errorf("no output line in %q", text)
	}
	if !strings.Contains(text, `"k":"r","cols":100,"rows":30`) {
		t.Errorf("no resize line in %q", text)
	}
	// Only a change of size is recorded, not every client's request for it.
	if n := strings.Count(text, `"k":"r"`); n != 1 {
		t.Errorf("%d resize lines in %q", n, text)
	}
	if !strings.Contains(lines[len(lines)-1], `"k":"e"`) {
		t.Errorf("no end line: %q", lines[len(lines)-1])
	}
}

func TestRecorderStopsAtItsLimit(t *testing.T) {
	var out bufCloser
	rec := NewRecorder(one(&out), TraceHeader{Cols: 80, Rows: 24}, 200)
	for i := 0; i < 20; i++ {
		rec.Output([]byte("0123456789"))
	}
	rec.End(nil)
	text := out.String()
	if strings.Count(text, `"k":"e"`) != 1 || !strings.Contains(text, `"why":"limit"`) {
		t.Errorf("recording %q", text)
	}
	var nilRec *Recorder
	nilRec.Output([]byte("x"))
	nilRec.Resize(1, 1)
	nilRec.End(nil)
}

func TestAsyncWriterNeverBlocksTheRecorder(t *testing.T) {
	// A destination that never opens: writes queue, then fail instead of blocking.
	block := make(chan struct{})
	defer close(block)
	failed := make(chan error, 4)
	a := NewAsyncWriter(func() (io.WriteCloser, error) { <-block; return nil, io.EOF }, func(err error) { failed <- err }, 2)
	rec := NewRecorder(func(int) io.WriteCloser { return a }, TraceHeader{Cols: 80, Rows: 24}, 1<<20)
	for i := 0; i < 10; i++ {
		rec.Output([]byte("x")) // returns at once even though nothing drains
	}
	rec.End(nil)
}

func TestAsyncWriterDeliversInOrderAndCloses(t *testing.T) {
	var out bufCloser
	closed := make(chan struct{})
	a := NewAsyncWriter(func() (io.WriteCloser, error) { return &closeSignal{&out, closed}, nil }, func(error) {}, 8)
	a.Write([]byte("a"))
	a.Write([]byte("b"))
	a.Close()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the destination was not closed")
	}
	if out.String() != "ab" {
		t.Fatalf("got %q", out.String())
	}
}

type closeSignal struct {
	*bufCloser
	c chan struct{}
}

func (s *closeSignal) Close() error { close(s.c); return nil }

// Only output starts a new part: a resize or the end past the limit stays
// in the full part. The limit counts from after the state line, however
// big the state is.
func TestRecorderStartsPartsOnlyOnOutput(t *testing.T) {
	var parts []*bufCloser
	rec := NewRecorder(func(int) io.WriteCloser { b := &bufCloser{}; parts = append(parts, b); return b }, TraceHeader{Cols: 80, Rows: 24}, 300)
	rec.SetState(func() ([]byte, error) { return []byte(strings.Repeat("s", 1000)), nil })
	rec.Output([]byte(strings.Repeat("x", 400)))
	rec.Resize(100, 30)
	if len(parts) != 1 || !strings.Contains(parts[0].String(), `"k":"r"`) {
		t.Fatalf("a resize past the limit started a part: %d parts", len(parts))
	}
	for range 6 {
		rec.Output([]byte(strings.Repeat("y", 120)))
	}
	rec.End(nil)
	// 400 bytes fill part 1; 120-byte chunks (with JSON, about 190) two to a part.
	if len(parts) != 4 {
		t.Errorf("%d parts, want 4", len(parts))
	}
	last := parts[len(parts)-1].String()
	if !strings.Contains(last, `"k":"o"`) || !strings.Contains(last, `"why":"closed"`) || !strings.Contains(last, `"cols":100`) {
		t.Errorf("last part %q", last)
	}
}

// probeBackend outputs what feed gets and keeps what is written to it.
type probeBackend struct {
	out  *io.PipeReader
	feed *io.PipeWriter
	in   chan string
}

func (p *probeBackend) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *probeBackend) Write(b []byte) (int, error) { p.in <- string(b); return len(b), nil }
func (p *probeBackend) Resize(int, int) error       { return nil }
func (p *probeBackend) Close() error                { return p.feed.Close() }

// statusBackend is a probeBackend whose daemon tells the replay and when
// the program went away.
type statusBackend struct {
	probeBackend
	replay, at int64
	gone       func()
}

func (p *statusBackend) Statuses(gone func()) (int64, int64, bool) {
	p.gone = gone
	return p.replay, p.at, true
}

// answers collects what the terminal wrote back until it is quiet.
func answers(in chan string) []string {
	var got []string
	for {
		select {
		case a := <-in:
			got = append(got, a)
		case <-time.After(500 * time.Millisecond):
			return got
		}
	}
}

func TestStatuses(t *testing.T) {
	const working = "\x1b]7501;state=working\x07"
	const old = "\x1b]7501;?\x07\x1b[c" + working // replayed: a probe, DA1, a report
	r, w := io.Pipe()
	p := &statusBackend{probeBackend: probeBackend{out: r, feed: w, in: make(chan string, 8)}, replay: int64(len(old)), at: int64(len(old))}
	s := New(p, 80, 24)
	defer s.Close()
	w.Write([]byte(old + "\x1b]7501;?\x07"))
	if got := answers(p.in); len(got) != 1 || !strings.HasPrefix(got[0], "\x1b]7501;?:") {
		t.Errorf("answers: %q (only the live probe)", got)
	}
	if st := s.hub.Activity().Status; st.State != "" {
		t.Errorf("the replay's state of a program gone in it: %+v", st)
	}
	w.Write([]byte(working))
	answers(p.in)
	if st := s.hub.Activity().Status; st.State != "working" {
		t.Errorf("a live report: %+v", st)
	}
	p.gone()
	if st := s.hub.Activity().Status; st.State != "" {
		t.Errorf("after the program went away: %+v", st)
	}

	// Without a daemon that tells, OSC 7501 is not read.
	r, w = io.Pipe()
	q := &probeBackend{out: r, feed: w, in: make(chan string, 8)}
	s = New(q, 80, 24)
	defer s.Close()
	w.Write([]byte("\x1b]7501;?\x07" + working + "\x1b[c"))
	if got := answers(q.in); len(got) != 1 || !strings.HasPrefix(got[0], "\x1b[?") {
		t.Errorf("answers without a daemon: %q", got)
	}
	if st := s.hub.Activity().Status; st.State != "" {
		t.Errorf("a report without a daemon: %+v", st)
	}
}
