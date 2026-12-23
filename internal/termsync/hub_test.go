package termsync

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math/rand"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"iwato/internal/screen"
)

// model is a client as the browser is one: it applies frames and pages.
type model struct {
	cols, rows          int
	alt                 bool
	grid                []mrow
	hist                map[uint64]*mrow // nil: unknown
	histFirst, histNext uint64
	styles              map[uint16]bool
	links               map[uint64]string
	styleLinks          map[uint16]string // each style's URL
	clipboard, opens    []string
	cx, cy              int
	modes               uint64 // the mode flags
	title               string
	frames, pages       int
	resets, sessions    int
	seq, token          uint64
	moveRowsOps         int
	rowOps, imgRowOps   int
	places              map[uint64]bool
	histImg             map[uint64][]screen.Frag // OpHistImg for lines not there yet
}

type mrow struct {
	cells []screen.Cell
	cont  bool
	img   []screen.Frag
}

type reader struct {
	b   []byte
	err error
}

func (r *reader) u() uint64 {
	if r.err != nil {
		return 0
	}
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.err = fmt.Errorf("bad uvarint")
		return 0
	}
	r.b = r.b[n:]
	return v
}

func (r *reader) byte1() byte {
	if r.err != nil || len(r.b) == 0 {
		r.err = fmt.Errorf("short")
		return 0
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c
}

func (r *reader) bytes() []byte {
	n := r.u()
	if r.err != nil || uint64(len(r.b)) < n {
		r.err = fmt.Errorf("short bytes")
		return nil
	}
	s := r.b[:n]
	r.b = r.b[n:]
	return s
}

// cells decodes a row as the browser does.
func cells(data []byte) []screen.Cell {
	runs, ok := screen.DecodeRow(data)
	if !ok {
		panic("bad row")
	}
	var cs []screen.Cell
	for _, run := range runs {
		add := func(text string) {
			r, n := utf8.DecodeRuneInString(text)
			c := screen.Cell{R: r, Comb: text[n:], W: uint8(run.Width), S: run.Style}
			if r == ' ' && c.Comb == "" {
				c.R = 0
			}
			cs = append(cs, c)
			if run.Width == 2 {
				cs = append(cs, screen.Cell{W: 0, S: run.Style})
			}
		}
		if run.Single {
			add(run.Text)
			continue
		}
		for _, r := range run.Text {
			add(string(r))
		}
	}
	return cs
}

func pad(cs []screen.Cell, n int) []screen.Cell {
	cs = append([]screen.Cell(nil), cs...)
	for len(cs) < n {
		cs = append(cs, screen.Cell{W: 1})
	}
	return cs[:n]
}

func (m *model) blankGrid() {
	m.grid = make([]mrow, m.rows)
	for i := range m.grid {
		m.grid[i] = mrow{cells: pad(nil, m.cols)}
	}
}

func (m *model) apply(p []byte, page bool) error {
	r := &reader{b: p}
	if !page {
		m.seq = r.u()
		m.frames++
	} else {
		m.pages++
	}
	for len(r.b) > 0 && r.err == nil {
		switch op := r.byte1(); op {
		case OpReset:
			m.token = 0
			m.resets++
			m.cols, m.rows, m.alt = int(r.u()), int(r.u()), r.u() == 1
			m.histFirst, m.histNext = r.u(), r.u()
			m.hist = map[uint64]*mrow{}
			m.styles = map[uint16]bool{}
			m.links, m.styleLinks = map[uint64]string{}, map[uint16]string{}
			m.places, m.histImg = map[uint64]bool{}, map[uint64][]screen.Frag{}
			m.blankGrid()
		case OpSession:
			m.token = r.u()
			m.sessions++
		case OpStyle:
			id := uint16(r.u())
			for i := 0; i < 5; i++ {
				r.u()
			}
			if l := r.u(); l != 0 {
				url, ok := m.links[l]
				if !ok {
					return fmt.Errorf("style %d uses link %d before it was defined", id, l)
				}
				m.styleLinks[id] = url
			}
			m.styles[id] = true
		case OpLink:
			id := r.u()
			m.links[id] = string(r.bytes())
		case OpResize:
			m.cols, m.rows = int(r.u()), int(r.u())
			m.blankGrid()
		case OpAlt:
			m.alt = r.byte1() == 1
			m.blankGrid()
		case OpScroll:
			n, k := r.u(), r.u()
			known := min(n, uint64(m.rows))
			if m.alt {
				known = 0
			}
			for i := uint64(0); i < n; i++ {
				m.hist[m.histNext+i] = nil
			}
			for i := uint64(0); i < known; i++ {
				row := m.grid[i]
				m.hist[m.histNext+i] = &row
			}
			for j := uint64(0); j < k; j++ {
				i, cont, data := r.u(), r.byte1() == 1, r.bytes()
				m.hist[m.histNext+i] = &mrow{cells: cells(data), cont: cont, img: m.hist[m.histNext+i].img}
			}
			for i := uint64(0); i < known; i++ {
				if fs, ok := m.histImg[m.histNext+i]; ok {
					m.hist[m.histNext+i].img = fs
				}
			}
			clear(m.histImg)
			if !m.alt {
				copy(m.grid, m.grid[known:])
				for i := m.rows - int(known); i < m.rows; i++ {
					m.grid[i] = mrow{cells: pad(nil, m.cols)}
				}
			}
			m.histNext += n
		case OpHistFirst:
			m.histFirst = r.u()
			for id := range m.hist {
				if id < m.histFirst {
					delete(m.hist, id)
				}
			}
		case OpHistCut:
			m.histNext = r.u()
			for id := range m.hist {
				if id >= m.histNext {
					delete(m.hist, id)
				}
			}
		case OpMoveRows:
			src, dst, count := r.u(), r.u(), r.u()
			if count == 0 || src == dst || src > uint64(m.rows) || dst > uint64(m.rows) || count > uint64(m.rows) || src+count > uint64(m.rows) || dst+count > uint64(m.rows) {
				return fmt.Errorf("invalid move rows: src=%d dst=%d count=%d rows=%d", src, dst, count, m.rows)
			}
			s, d, n := int(src), int(dst), int(count)
			copy(m.grid[d:d+n], m.grid[s:s+n])
			if d < s {
				for y := max(s, d+n); y < s+n; y++ {
					m.grid[y] = mrow{cells: pad(nil, m.cols)}
				}
			} else {
				for y := s; y < min(s+n, d); y++ {
					m.grid[y] = mrow{cells: pad(nil, m.cols)}
				}
			}
			m.moveRowsOps++
		case OpPlace:
			m.places[r.u()] = true
			for i := 0; i < 13; i++ {
				r.u()
			}
		case OpUnplace:
			for n := r.u(); n > 0 && r.err == nil; n-- {
				delete(m.places, r.u())
			}
		case OpImgRow:
			y := r.u()
			fs, err := m.frags(r)
			if err != nil {
				return err
			}
			m.grid[y].img = fs
			m.imgRowOps++
		case OpHistImg:
			id := r.u()
			fs, err := m.frags(r)
			if err != nil {
				return err
			}
			m.histImg[id] = fs
		case OpRow:
			y, cont, data := r.u(), r.byte1() == 1, r.bytes()
			m.need(data)
			m.grid[y] = mrow{cells: pad(cells(data), m.cols), cont: cont}
			m.rowOps++
		case OpPatch:
			y, x, data := int(r.u()), int(r.u()), r.bytes()
			m.need(data)
			copy(m.grid[y].cells[x:], cells(data))
		case OpCursor:
			m.cx, m.cy = int(r.u()), int(r.u())
			r.u()
			r.u()
		case OpModes:
			m.modes = r.u()
			r.u()
			r.u()
		case OpTitle:
			m.title = string(r.bytes())
		case OpBell:
		case OpClipboard:
			m.clipboard = append(m.clipboard, string(r.bytes()))
		case OpOpen:
			m.opens = append(m.opens, string(r.bytes()))
		case OpLines:
			first, count := r.u(), r.u()
			for id := first; id < first+count; id++ {
				cont, data := r.byte1() == 1, r.bytes()
				m.need(data)
				m.hist[id] = &mrow{cells: cells(data), cont: cont, img: m.histImg[id]}
			}
			clear(m.histImg)
		default:
			return fmt.Errorf("unknown op %d", op)
		}
	}
	return r.err
}

// frags reads fragments, checking that their placements were defined.
func (m *model) frags(r *reader) ([]screen.Frag, error) {
	var fs []screen.Frag
	for n := r.u(); n > 0 && r.err == nil; n-- {
		f := screen.Frag{P: uint32(r.u()), Y: int(r.u())}
		if !m.places[uint64(f.P)] {
			return nil, fmt.Errorf("placement %d used before it was defined", f.P)
		}
		fs = append(fs, f)
	}
	return fs, r.err
}

func (m *model) need(data []byte) {
	runs, _ := screen.DecodeRow(data)
	for _, run := range runs {
		if run.Style != 0 && !m.styles[run.Style] {
			panic(fmt.Sprintf("style %d used before it was defined", run.Style))
		}
	}
}

// compare checks the model against the terminal: the screen, the cursor
// and every history line the model knows.
func compare(t *testing.T, m *model, term *screen.Term) {
	t.Helper()
	cols, rows := term.Size()
	if m.cols != cols || m.rows != rows || m.alt != term.Alt() {
		t.Fatalf("size %dx%d alt %v, want %dx%d alt %v", m.cols, m.rows, m.alt, cols, rows, term.Alt())
	}
	for y := 0; y < rows; y++ {
		want := screen.AppendRow(nil, term.Row(y).C, true)
		got := screen.AppendRow(nil, m.grid[y].cells, true)
		if !bytes.Equal(got, want) || m.grid[y].cont != term.Row(y).Cont {
			t.Fatalf("row %d: %q cont %v, want %q cont %v", y, screen.Text(got), m.grid[y].cont, screen.Text(want), term.Row(y).Cont)
		}
		if !slices.Equal(m.grid[y].img, term.Row(y).Img) {
			t.Fatalf("row %d: images %v, want %v", y, m.grid[y].img, term.Row(y).Img)
		}
	}
	if x, y := term.Cursor(); x != m.cx || y != m.cy {
		t.Fatalf("cursor %d,%d want %d,%d", m.cx, m.cy, x, y)
	}
	first, next := term.History()
	if m.histFirst != first || m.histNext != next {
		t.Fatalf("history %d..%d want %d..%d", m.histFirst, m.histNext, first, next)
	}
	for id := first; id < next; id++ {
		l, _ := term.HistLine(id)
		got := m.hist[id]
		if got == nil {
			continue
		}
		if !bytes.Equal(screen.AppendRow(nil, got.cells, true), screen.TrimRow(l.Data)) || got.cont != l.Cont {
			t.Fatalf("history line %d: %q cont %v, want %q cont %v", id, screen.Text(screen.AppendRow(nil, got.cells, true)), got.cont, screen.Text(l.Data), l.Cont)
		}
		if !slices.Equal(got.img, l.Img) {
			t.Fatalf("history line %d: images %v, want %v", id, got.img, l.Img)
		}
	}
}

// testClient runs a model over a pipe to the hub, acking each frame.
type testClient struct {
	conn net.Conn
	mu   sync.Mutex
	m    *model
	last time.Time
	err  error
	ack  bool
	send func(kind byte, p []byte)
	// frameBytes counts the frames' bytes; lastFrame is the last one's.
	frameBytes, lastFrame int
}

func startClient(t *testing.T, h *Hub, cols, rows int, ack bool) *testClient {
	a, b := net.Pipe()
	go h.Serve(b)
	c := &testClient{conn: a, m: &model{}, ack: ack}
	var wmu sync.Mutex
	go func() {
		for {
			kind, p, err := ReadMessage(a)
			if err != nil {
				return
			}
			if kind == KindImgData {
				continue
			}
			c.mu.Lock()
			if e := c.m.apply(p, kind == KindPage); e != nil && c.err == nil {
				c.err = e
			}
			c.last = time.Now()
			if kind == KindFrame {
				c.frameBytes += len(p)
				c.lastFrame = len(p)
			}
			seq, ack := c.m.seq, c.ack
			c.mu.Unlock()
			if kind == KindFrame && ack {
				go func() {
					wmu.Lock()
					defer wmu.Unlock()
					WriteMessage(a, KindAck, binary.AppendUvarint(nil, seq))
				}()
			}
		}
	}()
	wmu.Lock()
	WriteMessage(a, KindHello, Hello(cols, rows))
	wmu.Unlock()
	c.send = func(kind byte, p []byte) {
		wmu.Lock()
		defer wmu.Unlock()
		WriteMessage(a, kind, p)
	}
	return c
}

func (c *testClient) settle(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		c.mu.Lock()
		quietFor := time.Since(c.last)
		frames := c.m.frames
		c.mu.Unlock()
		if frames > 0 && quietFor > 100*time.Millisecond {
			return
		}
	}
	t.Fatal("no quiet")
}

func newHub(cols, rows int) (*Hub, *bytes.Buffer, *sync.Mutex) {
	var in bytes.Buffer
	var mu sync.Mutex
	h := NewHub(cols, rows, func(b []byte) error { mu.Lock(); in.Write(b); mu.Unlock(); return nil }, func(Size) error { return nil })
	return h, &in, &mu
}

func TestFramesFollowOutput(t *testing.T) {
	h, _, _ := newHub(20, 5)
	defer h.Close()
	c := startClient(t, h, 20, 5, true)
	for i := 0; i < 30; i++ {
		h.Feed([]byte(fmt.Sprintf("\x1b[3%dmline %d 日本語\x1b[0m\r\n", i%8, i)))
	}
	h.Feed([]byte("prompt$ "))
	c.settle(t)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		t.Fatal(c.err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	compare(t, c.m, h.term)
}

func TestHistoryPages(t *testing.T) {
	h, _, _ := newHub(20, 3)
	defer h.Close()
	for i := 0; i < 50; i++ {
		h.Feed([]byte(fmt.Sprintf("old %d\r\n", i)))
	}
	c := startClient(t, h, 20, 3, true)
	c.settle(t)
	c.send(KindHistory, uvarints(1<<62, 1000))
	time.Sleep(100 * time.Millisecond)
	c.mu.Lock()
	defer c.mu.Unlock()
	// 3 rows: the last two lines and the cursor's row stay on the screen.
	if c.m.pages != 1 || len(c.m.hist) != 48 {
		t.Fatalf("pages %d lines %d", c.m.pages, len(c.m.hist))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	compare(t, c.m, h.term)
}

// A resize back gives the rows a shrink moved to the history back to the
// screen and takes them out of the history: the client learns the shorter
// history.
func TestResizeBackShortensHistory(t *testing.T) {
	h, _, _ := newHub(10, 4)
	defer h.Close()
	h.Feed([]byte("1\r\n2\r\n3\r\n4"))
	c := startClient(t, h, 10, 4, true)
	c.settle(t)
	c.send(KindResize, uvarints(10, 3))
	c.settle(t)
	h.Feed([]byte("\x1b[H\x1b[2Bx"))
	c.send(KindResize, uvarints(10, 4))
	c.settle(t)
	check := func() {
		t.Helper()
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.err != nil {
			t.Fatal(c.err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		compare(t, c.m, h.term)
	}
	check()
	// The ids taken out are given to the next lines.
	h.Feed([]byte("\r\n5\r\n6"))
	c.settle(t)
	check()
	// Output after a resize back that scrolls more lines than it took out,
	// before the client's next frame: its history is cut all the same.
	for _, rows := range []int{3, 4} {
		if err := h.setSize(Size{Cols: 10, Rows: rows}); err != nil {
			t.Fatal(err)
		}
	}
	h.Feed([]byte("\r\n7\r\n8\r\n9"))
	c.settle(t)
	check()
}

func TestSlowClientSkipsFrames(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, tc := range []struct {
		name       string
		cols, rows int
		output     func(i int) string
	}{
		{"small frames", 40, 10, func(i int) string { return fmt.Sprintf("\r\x1b[Kprogress %d", i) }},
		{"large frames", 250, 80, func(int) string {
			b := []byte("\x1b[H")
			for range 250 * 80 {
				b = append(b, byte('a'+rng.Intn(26)))
			}
			return string(b)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _ := newHub(tc.cols, tc.rows)
			defer h.Close()
			// Without acks only the first frames go out.
			c := startClient(t, h, tc.cols, tc.rows, false)
			for i := 0; i < 200; i++ {
				h.Feed([]byte(tc.output(i)))
				time.Sleep(time.Millisecond)
			}
			time.Sleep(100 * time.Millisecond)
			c.mu.Lock()
			frames := c.m.frames
			if frames > maxUnacked || c.frameBytes-c.lastFrame >= maxUnackedBytes {
				t.Fatalf("%d frames, %d bytes without acks", frames, c.frameBytes)
			}
			c.mu.Unlock()
			// Acking catches up with the latest state in one frame.
			c.send(KindAck, uvarints(uint64(frames)))
			c.settle(t)
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.m.frames != frames+1 {
				t.Fatalf("frames %d, want %d", c.m.frames, frames+1)
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			compare(t, c.m, h.term)
		})
	}
}

// A program that does not read its input holds up neither the frames nor
// the acks; the input reaches it in order once it reads.
func TestInputDoesNotHoldAcks(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var in []byte
	h := NewHub(20, 5, func(b []byte) error {
		<-release
		mu.Lock()
		in = append(in, b...)
		mu.Unlock()
		return nil
	}, func(Size) error { return nil })
	defer h.Close()
	c := startClient(t, h, 20, 5, true)
	c.settle(t)
	for _, k := range []string{"a", "b", "c"} {
		c.send(KindInput, []byte(k))
	}
	for i := range 3 * maxUnacked {
		h.Feed([]byte(fmt.Sprintf("\r%d", i)))
		time.Sleep(20 * time.Millisecond)
	}
	c.settle(t)
	c.mu.Lock()
	frames := c.m.frames
	c.mu.Unlock()
	if frames < 2*maxUnacked {
		t.Fatalf("%d frames while the input waits", frames)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := string(in)
		mu.Unlock()
		if got == "abc" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("input %q", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRepliesGoToProgram(t *testing.T) {
	h, in, mu := newHub(20, 5)
	defer h.Close()
	h.Feed([]byte("\x1b[c"))
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if in.String() != "\x1b[?1;2c" {
		t.Fatalf("reply %q", in.String())
	}
}

// Arrow keys depend on application cursor mode (DECCKM): a browser that
// connects later, or after a screen switch and a resize, still learns it,
// and the keys' bytes reach the program unchanged.
func TestCursorKeysMode(t *testing.T) {
	h, in, mu := newHub(20, 5)
	defer h.Close()
	h.Feed([]byte("\x1b[?1h\x1b[?1049h"))
	c := startClient(t, h, 20, 5, true)
	c.settle(t)
	c.send(KindResize, uvarints(30, 8))
	h.Feed([]byte("\x1b[?1049lx"))
	late := startClient(t, h, 30, 8, true)
	late.settle(t)
	for _, c := range []*testClient{c, late} {
		c.mu.Lock()
		if c.m.modes&1 == 0 {
			t.Fatalf("application cursor mode not sent: %b", c.m.modes)
		}
		c.mu.Unlock()
	}
	h.Feed([]byte("\x1b[?1l"))
	time.Sleep(50 * time.Millisecond)
	late.settle(t)
	late.mu.Lock()
	if late.m.modes&1 != 0 {
		t.Fatalf("application cursor mode still on: %b", late.m.modes)
	}
	late.mu.Unlock()
	late.send(KindInput, []byte("\x1bOA\x1b[B\x10\x0e"))
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if in.String() != "\x1bOA\x1b[B\x10\x0e" {
		t.Fatalf("input %q", in.String())
	}
}

// Random output, resizes and screen switches against the model.
func TestRandomOutput(t *testing.T) {
	var totalMoveRows, ran int
	for seed := int64(1); seed <= 20; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			ran++
			rng := rand.New(rand.NewSource(seed))
			h, _, _ := newHub(30, 8)
			defer h.Close()
			c := startClient(t, h, 30, 8, true)
			words := []string{"hello", "日本語", "x", "  ", "é", "🙂", "tab\t", "\x1b[31m", "\x1b[0m", "\x1b[1;44m", "\x1b[38;2;10;20;30m"}
			// A 1×1 image, placed over a few rows and columns.
			h.Feed([]byte("\x1b_Ga=t,i=1,f=32,s=1,v=1,q=2;AAAAAA==\x1b\\"))
			for step := 0; step < 400; step++ {
				var b strings.Builder
				switch rng.Intn(20) {
				case 14:
					fmt.Fprintf(&b, "\x1b_Ga=p,i=1,c=%d,r=%d,C=%d,q=2\x1b\\", rng.Intn(4)+1, rng.Intn(4)+1, rng.Intn(2))
				case 15:
					if rng.Intn(3) == 0 {
						b.WriteString([]string{"\x1b_Ga=d,q=2\x1b\\", "\x1b_Ga=d,d=c,q=2\x1b\\"}[rng.Intn(2)])
					}
				case 16:
					b.WriteString("\x1bM")
				case 17:
					fmt.Fprintf(&b, "\x1b[%dM", rng.Intn(3)+1)
				case 18:
					fmt.Fprintf(&b, "\x1b[%dS", rng.Intn(3)+1)
				case 19:
					fmt.Fprintf(&b, "\x1b[%dT", rng.Intn(3)+1)
				case 0:
					fmt.Fprintf(&b, "\x1b[%d;%dH", rng.Intn(10)+1, rng.Intn(35)+1)
				case 1:
					b.WriteString("\r\n")
				case 2:
					fmt.Fprintf(&b, "\x1b[%dK", rng.Intn(3))
				case 3:
					fmt.Fprintf(&b, "\x1b[%dJ", rng.Intn(4))
				case 4:
					if rng.Intn(3) == 0 {
						b.WriteString([]string{"\x1b[?1049h", "\x1b[?1049l"}[rng.Intn(2)])
					}
				case 5:
					if rng.Intn(4) == 0 {
						b.WriteString("\x1b[r")
					} else {
						fmt.Fprintf(&b, "\x1b[%d;%dr", rng.Intn(3)+1, rng.Intn(4)+5)
					}
				case 6:
					fmt.Fprintf(&b, "\x1b[%dS\x1b[r", rng.Intn(3)+1)
				case 7:
					fmt.Fprintf(&b, "\x1b[%dL", rng.Intn(3)+1)
				case 8:
					fmt.Fprintf(&b, "\x1b[%dP\x1b[%d@", rng.Intn(4), rng.Intn(4))
				case 9:
					if rng.Intn(5) == 0 {
						h.mu.Lock()
						cols, rows := 20+rng.Intn(30), 4+rng.Intn(10)
						h.mu.Unlock()
						c.send(KindResize, uvarints(uint64(cols), uint64(rows)))
						time.Sleep(5 * time.Millisecond)
					}
				default:
					for i := rng.Intn(6); i >= 0; i-- {
						b.WriteString(words[rng.Intn(len(words))])
					}
				}
				h.Feed([]byte(b.String()))
				if rng.Intn(20) == 0 {
					time.Sleep(time.Duration(rng.Intn(20)) * time.Millisecond)
				}
			}
			c.settle(t)
			c.send(KindHistory, uvarints(1<<62, 1000))
			time.Sleep(50 * time.Millisecond)
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.err != nil {
				t.Fatal(c.err)
			}
			totalMoveRows += c.m.moveRowsOps
			h.mu.Lock()
			defer h.mu.Unlock()
			compare(t, c.m, h.term)
		})
	}
	if ran == 20 && totalMoveRows == 0 {
		t.Fatal("TestRandomOutput did not exercise OpMoveRows")
	}
}

func TestLinkFlood(t *testing.T) {
	h, _, _ := newHub(80, 4)
	defer h.Close()
	c := startClient(t, h, 80, 4, true)
	// Far more link bytes than the table keeps, each link on its own line.
	pad := strings.Repeat("x", 4000)
	url := func(i int) string { return fmt.Sprintf("https://e.example/%d/%s", i, pad) }
	const n = 3000
	for i := range n {
		h.Feed([]byte(fmt.Sprintf("\x1b]8;;%s\x1b\\L%d\x1b]8;;\x1b\\\r\n", url(i), i)))
	}
	c.settle(t)
	h.mu.Lock()
	links, bytes := h.term.Links(), h.term.LinkBytes()
	h.mu.Unlock()
	if links > n/2 || bytes > 4<<20 {
		t.Fatalf("%d links, %d bytes kept", links, bytes)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// The screen's links are the URLs their text was written with.
	for y := 0; y < 3; y++ {
		cs := c.m.grid[y].cells
		got := c.m.styleLinks[cs[0].S]
		var i int
		fmt.Sscanf(string(cs[1].R)+string(cs[2].R)+string(cs[3].R)+string(cs[4].R), "%d", &i)
		if got != url(i) {
			t.Fatalf("row %d (L%d) links to %.40q", y, i, got)
		}
	}
	// An old line's link, if any, is still its own.
	for id, row := range c.m.hist {
		if row == nil || len(row.cells) < 2 {
			continue
		}
		if got := c.m.styleLinks[row.cells[0].S]; got != "" && !strings.HasPrefix(got, fmt.Sprintf("https://e.example/%d/", id)) {
			t.Fatalf("history line %d links to %.40q", id, got)
		}
	}
}

func TestLaggingClientEvents(t *testing.T) {
	h, _, _ := newHub(40, 4)
	defer h.Close()
	// The client acks nothing: its frames stop and the events queue.
	c := startClient(t, h, 40, 4, false)
	time.Sleep(50 * time.Millisecond)
	big := strings.Repeat("A", 700<<10)
	for i := range 50 {
		b64 := base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%d%s", i, big)))
		h.Feed([]byte("\x1b]52;c;" + b64 + "\x07\x1b]6464;open;https://o.example/" + fmt.Sprint(i) + "\x07line\r\n"))
	}
	h.mu.Lock()
	for cl := range h.clients {
		if len(cl.events) > 1+maxOpens || cl.eventBytes > maxEventBytes {
			t.Errorf("%d events, %d bytes queued", len(cl.events), cl.eventBytes)
		}
	}
	h.mu.Unlock()
	c.mu.Lock()
	frames := c.m.frames
	c.ack = true
	c.mu.Unlock()
	c.send(KindAck, uvarints(uint64(frames)))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		got := c.m.frames
		c.mu.Unlock()
		if got > frames {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.settle(t)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m.clipboard) == 0 || !strings.HasPrefix(c.m.clipboard[len(c.m.clipboard)-1], "49A") {
		t.Fatalf("last clipboard write not delivered (%d writes)", len(c.m.clipboard))
	}
	if len(c.m.opens) > 2*maxOpens {
		t.Fatalf("%d opens", len(c.m.opens))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	compare(t, c.m, h.term)
}

// Client input marks the activity; bells and notifications are alerts that
// carry the input before them, and the notifications do not reach clients.
func TestActivity(t *testing.T) {
	h, in, mu := newHub(20, 5)
	defer h.Close()
	h.Feed([]byte("\a\a"))
	if a := h.Activity(); a.Alerts != 1 || !a.Recent[0].Input.IsZero() {
		t.Fatalf("one bell before any input: %+v", a)
	}
	c := startClient(t, h, 20, 5, true)
	c.settle(t)
	attached := h.Activity().Input
	if attached.IsZero() {
		t.Fatal("attaching is no input")
	}
	time.Sleep(10 * time.Millisecond)
	c.send(KindInput, []byte("x"))
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := in.String()
		mu.Unlock()
		if got == "x" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no input")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !h.Activity().Input.After(attached) {
		t.Fatal("input not marked")
	}
	for i := range 5 {
		h.Feed([]byte(fmt.Sprintf("\x1b]9;n%d\a", i)))
	}
	a := h.Activity()
	if a.Alerts != 6 || len(a.Recent) != maxAlerts || a.Recent[maxAlerts-1].Text != "n4" || !a.Recent[maxAlerts-1].Input.Equal(a.Input) {
		t.Fatalf("%+v", a)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m.clipboard != nil || c.m.opens != nil || c.err != nil {
		t.Fatalf("a notification reached the client: %v %v %v", c.m.clipboard, c.m.opens, c.err)
	}
}

func TestPacerRTTAndOutliers(t *testing.T) {
	// Unknown RTT keeps LAN defaults.
	var p pacer
	if p.busyInterval() != busy || p.unackedLimit() != maxUnacked {
		t.Fatalf("initial pacing: busy=%v limit=%d", p.busyInterval(), p.unackedLimit())
	}

	// Negative samples and samples above rttMax (e.g. backgrounded tab) are ignored.
	p.observe(-5 * time.Millisecond)
	p.observe(rttMax + time.Millisecond)
	p.observe(10 * time.Second)
	if p.hasRTT() {
		t.Fatalf("out-of-range samples initialized RTT: %v", p.srtt)
	}

	// One stale first sample below rttMax must not poison startup.
	p.observe(1500 * time.Millisecond)
	if p.hasRTT() {
		t.Fatal("single sample should not initialize RTT")
	}
	p.observe(10 * time.Millisecond)
	if !p.hasRTT() || p.srtt != 10*time.Millisecond {
		t.Fatalf("srtt after [1500ms, 10ms] = %v, want 10ms", p.srtt)
	}

	// Up to two sub-cap spikes and any >rttMax pause leave srtt untouched via min-of-3.
	p.observe(1800 * time.Millisecond)
	p.observe(1500 * time.Millisecond)
	p.observe(30 * time.Second)
	if p.srtt != 10*time.Millisecond || p.busyInterval() != busy || p.unackedLimit() != maxUnacked {
		t.Fatalf("LAN pacing perturbed: srtt=%v busy=%v limit=%d", p.srtt, p.busyInterval(), p.unackedLimit())
	}

	// Browser rAF jitter (~0–16ms) on a 20ms LAN link stays below rttLow.
	var lan pacer
	for _, s := range []time.Duration{34, 21, 30, 22, 35, 20} {
		lan.observe(s * time.Millisecond)
	}
	if lan.srtt > rttLow || lan.busyInterval() != busy || lan.unackedLimit() != maxUnacked {
		t.Fatalf("LAN link with rAF jitter lost defaults: srtt=%v busy=%v limit=%d", lan.srtt, lan.busyInterval(), lan.unackedLimit())
	}

	// Sustained shift to 100ms mobile RTT converges, and return to 10ms recovers.
	for range 20 {
		p.observe(100 * time.Millisecond)
	}
	if p.srtt < 95*time.Millisecond || p.unackedLimit() > 3 || p.busyInterval() < 35*time.Millisecond {
		t.Fatalf("did not adapt to 100ms: srtt=%v busy=%v limit=%d", p.srtt, p.busyInterval(), p.unackedLimit())
	}
	for range 20 {
		p.observe(10 * time.Millisecond)
	}
	if p.srtt > rttLow || p.busyInterval() != busy || p.unackedLimit() != maxUnacked {
		t.Fatalf("did not recover to LAN defaults: srtt=%v busy=%v limit=%d", p.srtt, p.busyInterval(), p.unackedLimit())
	}

	// 0ms localhost samples are valid and keep LAN defaults.
	var local pacer
	for range 4 {
		local.observe(0)
	}
	if !local.hasRTT() || local.srtt != 0 || local.busyInterval() != busy || local.unackedLimit() != maxUnacked {
		t.Fatalf("0ms localhost pacing: has=%v srtt=%v busy=%v limit=%d", local.hasRTT(), local.srtt, local.busyInterval(), local.unackedLimit())
	}
}

func TestPacerCurvesAndWait(t *testing.T) {
	pacerAt := func(rtt time.Duration) pacer {
		var p pacer
		for range 3 {
			p.observe(rtt)
		}
		p.srtt = rtt
		return p
	}

	for _, tc := range []struct {
		rtt       time.Duration
		wantBusy  time.Duration
		wantLimit int
	}{
		{0, 16 * time.Millisecond, 6},
		{25 * time.Millisecond, 16 * time.Millisecond, 6},
		{30 * time.Millisecond, 17600 * time.Microsecond, 5},
		{35 * time.Millisecond, 19200 * time.Microsecond, 4},
		{40 * time.Millisecond, 20800 * time.Microsecond, 3},
		{75 * time.Millisecond, 32 * time.Millisecond, 3},
		{100 * time.Millisecond, 40 * time.Millisecond, 2},
		{125 * time.Millisecond, 48 * time.Millisecond, 2},
		{500 * time.Millisecond, 48 * time.Millisecond, 2},
	} {
		p := pacerAt(tc.rtt)
		if got := p.busyInterval(); got != tc.wantBusy {
			t.Errorf("rtt %v: busyInterval = %v, want %v", tc.rtt, got, tc.wantBusy)
		}
		if got := p.unackedLimit(); got != tc.wantLimit {
			t.Errorf("rtt %v: unackedLimit = %d, want %d", tc.rtt, got, tc.wantLimit)
		}
	}

	// Curves are monotonic, unackedLimit steps by at most 1 and stays >= minUnacked.
	prevBusy, prevGap := time.Duration(0), time.Duration(0)
	prevLimit := maxUnacked
	for ms := 0; ms <= 300; ms += 5 {
		p := pacerAt(time.Duration(ms) * time.Millisecond)
		b, lim := p.busyInterval(), p.unackedLimit()
		g := p.frameGap(b)
		if b < prevBusy || b > maxBusy {
			t.Fatalf("busyInterval non-monotonic at %dms: %v (prev %v)", ms, b, prevBusy)
		}
		if g < prevGap || g > maxBusy {
			t.Fatalf("frameGap non-monotonic at %dms: %v (prev %v)", ms, g, prevGap)
		}
		if lim > prevLimit || prevLimit-lim > 1 || lim < minUnacked {
			t.Fatalf("unackedLimit invalid step at %dms: %d (prev %d)", ms, lim, prevLimit)
		}
		prevBusy, prevGap, prevLimit = b, g, lim
	}

	// Post-input echo skips both quiet (LAN) and adaptive frame gap (mobile).
	t0 := time.Unix(1000, 0)
	lan := pacerAt(10 * time.Millisecond)
	mobile := pacerAt(125 * time.Millisecond)
	if w := lan.wait(t0, t0, t0, t0.Add(-2*time.Millisecond), false); w != quiet {
		t.Fatalf("LAN normal wait = %v, want %v", w, quiet)
	}
	if w := lan.wait(t0, t0, t0, t0.Add(-2*time.Millisecond), true); w != 0 {
		t.Fatalf("LAN echo wait = %v, want 0", w)
	}
	if w := mobile.wait(t0, t0, t0, t0.Add(-5*time.Millisecond), false); w != 43*time.Millisecond {
		t.Fatalf("mobile gap wait = %v, want 43ms", w)
	}
	if w := mobile.wait(t0, t0, t0, t0.Add(-5*time.Millisecond), true); w != 0 {
		t.Fatalf("mobile echo wait = %v, want 0", w)
	}
	// Idle mobile link waits only quiet, not maxBusy.
	if w := mobile.wait(t0, t0, t0, t0.Add(-time.Second), false); w != quiet {
		t.Fatalf("idle mobile wait = %v, want %v", w, quiet)
	}
}

type manualClient struct {
	m       *model
	mu      sync.Mutex
	send    func(byte, []byte)
	frameCh chan int
	pageCh  chan int
}

func startManualClient(t *testing.T, h *Hub, cols, rows int) *manualClient {
	t.Helper()
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close() })
	go h.Serve(b)
	mc := &manualClient{
		m:       &model{},
		frameCh: make(chan int, 64),
		pageCh:  make(chan int, 16),
	}
	var wmu sync.Mutex
	mc.send = func(kind byte, p []byte) {
		wmu.Lock()
		defer wmu.Unlock()
		WriteMessage(a, kind, p)
	}
	go func() {
		for {
			kind, p, err := ReadMessage(a)
			if err != nil {
				return
			}
			if kind == KindImgData {
				continue
			}
			mc.mu.Lock()
			_ = mc.m.apply(p, kind == KindPage)
			frames, pages := mc.m.frames, mc.m.pages
			mc.mu.Unlock()
			switch kind {
			case KindFrame:
				mc.frameCh <- frames
			case KindPage:
				mc.pageCh <- pages
			}
		}
	}()
	mc.send(KindHello, Hello(cols, rows))
	return mc
}

func (mc *manualClient) waitFrame(t *testing.T) int {
	t.Helper()
	select {
	case n := <-mc.frameCh:
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for frame")
		return 0
	}
}

// syncSend uses two KindHistory round-trips as a barrier proving send() has
// executed drain() after read() stored any preceding KindAck.
func (mc *manualClient) syncSend(t *testing.T) {
	t.Helper()
	for range 2 {
		mc.send(KindHistory, uvarints(0, 0))
		select {
		case <-mc.pageCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for page barrier")
		}
	}
}

// warmHighRTT drives 4 acked frames at 120ms simulated RTT so the client's
// pacer converges to minUnacked (2).
func warmHighRTT(t *testing.T, h *Hub, mc *manualClient, offset *atomic.Int64) {
	t.Helper()
	n := mc.waitFrame(t)
	offset.Add(int64(120 * time.Millisecond))
	mc.send(KindAck, uvarints(uint64(n)))
	mc.syncSend(t)
	for i := range 3 {
		h.Feed([]byte(fmt.Sprintf("\r\x1b[Kwarm %d", i)))
		n = mc.waitFrame(t)
		offset.Add(int64(120 * time.Millisecond))
		mc.send(KindAck, uvarints(uint64(n)))
		mc.syncSend(t)
	}
}

func TestAdaptiveBackpressure(t *testing.T) {
	h, _, _ := newHub(40, 10)
	defer h.Close()
	var offset atomic.Int64
	h.now = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }

	mc := startManualClient(t, h, 40, 10)
	warmHighRTT(t, h, mc, &offset)

	// Without acks, exactly minUnacked (2) frames go out; further output waits.
	var n int
	for i := range minUnacked {
		h.Feed([]byte(fmt.Sprintf("\r\x1b[Kfill %d", i)))
		offset.Add(int64(60 * time.Millisecond))
		n = mc.waitFrame(t)
	}
	for i := range 10 {
		h.Feed([]byte(fmt.Sprintf("\r\x1b[Kextra %d", i)))
		offset.Add(int64(60 * time.Millisecond))
	}
	mc.syncSend(t)
	select {
	case extra := <-mc.frameCh:
		t.Fatalf("frame %d sent past minUnacked (%d)", extra, minUnacked)
	case <-time.After(30 * time.Millisecond):
	}

	// Simulate a 10s hidden-tab pause, then ack: catches up to latest state in one frame.
	offset.Add(int64(10 * time.Second))
	mc.send(KindAck, uvarints(uint64(n)))
	mc.waitFrame(t)
	mc.mu.Lock()
	h.mu.Lock()
	compare(t, mc.m, h.term)
	h.mu.Unlock()
	mc.mu.Unlock()
}

func TestPostInputEchoAndSyncUpdate(t *testing.T) {
	inputCh := make(chan string, 8)
	h := NewHub(40, 5, func(b []byte) error {
		inputCh <- string(b)
		return nil
	}, func(Size) error { return nil })
	defer h.Close()
	var offset atomic.Int64
	h.now = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }

	mc := startManualClient(t, h, 40, 5)
	warmHighRTT(t, h, mc, &offset)

	// Fill the high-RTT unacked window (2 frames) so normal output is blocked.
	var n int
	for i := range minUnacked {
		h.Feed([]byte(fmt.Sprintf("\r\x1b[Kbg %d", i)))
		offset.Add(int64(60 * time.Millisecond))
		n = mc.waitFrame(t)
	}
	h.Feed([]byte("\r\x1b[Kblocked"))
	offset.Add(int64(60 * time.Millisecond))
	mc.syncSend(t)
	select {
	case extra := <-mc.frameCh:
		t.Fatalf("non-echo frame %d bypassed minUnacked", extra)
	case <-time.After(30 * time.Millisecond):
	}

	// Client input grants one spare unacked slot so keystroke echo is not
	// blocked by in-flight background frames.
	mc.send(KindInput, []byte("a"))
	select {
	case got := <-inputCh:
		if got != "a" {
			t.Fatalf("input = %q, want %q", got, "a")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for input")
	}
	h.Feed([]byte("a"))
	n = mc.waitFrame(t)

	// Echo allowance is one-shot: ack one frame so 2 remain unacked (still
	// within inputEchoWindow); further output without new input stays blocked.
	mc.send(KindAck, uvarints(uint64(n-2)))
	mc.syncSend(t)
	h.Feed([]byte("\r\x1b[Kafter"))
	mc.syncSend(t)
	select {
	case extra := <-mc.frameCh:
		t.Fatalf("frame %d sent after echo allowance was used", extra)
	case <-time.After(30 * time.Millisecond):
	}

	// Ack and verify mode 2026 synchronized update is still respected right after input.
	mc.send(KindAck, uvarints(uint64(n)))
	n = mc.waitFrame(t)
	mc.send(KindAck, uvarints(uint64(n)))
	mc.syncSend(t)

	mc.send(KindInput, []byte("b"))
	select {
	case <-inputCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for input")
	}
	h.Feed([]byte("\x1b[?2026hpartial"))
	select {
	case extra := <-mc.frameCh:
		t.Fatalf("frame %d sent while synchronized update was open", extra)
	case <-time.After(40 * time.Millisecond):
	}
	h.Feed([]byte("done\x1b[?2026l"))
	n = mc.waitFrame(t)
	mc.send(KindAck, uvarints(uint64(n)))

	mc.mu.Lock()
	defer mc.mu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	compare(t, mc.m, h.term)
}

// buildFrame runs c.frame() synchronously against a hub and applies it to m.
func buildFrame(t *testing.T, cl *client, m *model) []byte {
	t.Helper()
	f := cl.frame()
	if f == nil {
		return nil
	}
	if err := m.apply(f, false); err != nil {
		t.Fatalf("model.apply: %v", err)
	}
	return f
}

func TestMoveRows(t *testing.T) {
	newSyncClient := func(cols, rows int) (*Hub, *client, *model) {
		h, _, _ := newHub(cols, rows)
		t.Cleanup(h.Close)
		cl := &client{h: h}
		m := &model{}
		buildFrame(t, cl, m)
		return h, cl, m
	}
	check := func(t *testing.T, h *Hub, m *model) {
		t.Helper()
		h.mu.Lock()
		defer h.mu.Unlock()
		compare(t, m, h.term)
	}

	t.Run("alt screen scroll up and down", func(t *testing.T) {
		h, cl, m := newSyncClient(40, 12)
		var init strings.Builder
		init.WriteString("\x1b[?1049h\x1b[H")
		for i := range 12 {
			if i > 0 {
				init.WriteString("\r\n")
			}
			fmt.Fprintf(&init, "row %02d: content here", i)
		}
		h.Feed([]byte(init.String()))
		buildFrame(t, cl, m)
		check(t, h, m)

		// Scroll up by 1 row via newline at bottom.
		movesBefore, rowsBefore := m.moveRowsOps, m.rowOps
		h.Feed([]byte("\r\nrow 12: newly revealed bottom"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps != movesBefore+1 {
			t.Fatalf("scroll up 1: moveRowsOps delta = %d, want 1", m.moveRowsOps-movesBefore)
		}
		if m.rowOps-rowsBefore > 1 {
			t.Fatalf("scroll up 1: rowOps delta = %d, want <= 1", m.rowOps-rowsBefore)
		}

		// Scroll down by 1 row via Reverse Index (ESC M) at top.
		movesBefore, rowsBefore = m.moveRowsOps, m.rowOps
		h.Feed([]byte("\x1b[H\x1bMrow -1: newly revealed top"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps != movesBefore+1 {
			t.Fatalf("scroll down 1: moveRowsOps delta = %d, want 1", m.moveRowsOps-movesBefore)
		}
		if m.rowOps-rowsBefore > 1 {
			t.Fatalf("scroll down 1: rowOps delta = %d, want <= 1", m.rowOps-rowsBefore)
		}

		// Multi-row scroll up (3 rows) and scroll down (2 rows).
		movesBefore, rowsBefore = m.moveRowsOps, m.rowOps
		h.Feed([]byte("\x1b[3S\x1b[10;1Hnew A\x1b[11;1Hnew B\x1b[12;1Hnew C"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps != movesBefore+1 || m.rowOps-rowsBefore > 3 {
			t.Fatalf("scroll up 3: moveRows=%d rowOps=%d", m.moveRowsOps-movesBefore, m.rowOps-rowsBefore)
		}
		movesBefore, rowsBefore = m.moveRowsOps, m.rowOps
		h.Feed([]byte("\x1b[2T\x1b[1;1Htop A\x1b[2;1Htop B"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps != movesBefore+1 || m.rowOps-rowsBefore > 2 {
			t.Fatalf("scroll down 2: moveRows=%d rowOps=%d", m.moveRowsOps-movesBefore, m.rowOps-rowsBefore)
		}
	})

	t.Run("partial scroll region with fixed header and footer", func(t *testing.T) {
		h, cl, m := newSyncClient(40, 12)
		var b strings.Builder
		b.WriteString("\x1b[?1049h")
		b.WriteString("\x1b[1;1H=== FIXED HEADER 0 ===")
		b.WriteString("\x1b[2;1H=== FIXED HEADER 1 ===")
		for i := 2; i < 10; i++ {
			fmt.Fprintf(&b, "\x1b[%d;1Hbody line %02d", i+1, i)
		}
		b.WriteString("\x1b[11;1H--- FIXED FOOTER 0 ---")
		b.WriteString("\x1b[12;1H--- FIXED FOOTER 1 ---")
		b.WriteString("\x1b[3;10r")
		h.Feed([]byte(b.String()))
		buildFrame(t, cl, m)
		check(t, h, m)

		// Scroll up inside rows 2..9 (1-based 3..10).
		movesBefore, rowsBefore := m.moveRowsOps, m.rowOps
		h.Feed([]byte("\x1b[10;1H\r\nbody line 10"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps != movesBefore+1 || m.rowOps-rowsBefore > 1 {
			t.Fatalf("partial scroll up: moveRows=%d rowOps=%d", m.moveRowsOps-movesBefore, m.rowOps-rowsBefore)
		}

		// Scroll down inside rows 2..9 via Reverse Index at row 2.
		movesBefore, rowsBefore = m.moveRowsOps, m.rowOps
		h.Feed([]byte("\x1b[3;1H\x1bMbody line 01"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps != movesBefore+1 || m.rowOps-rowsBefore > 1 {
			t.Fatalf("partial scroll down: moveRows=%d rowOps=%d", m.moveRowsOps-movesBefore, m.rowOps-rowsBefore)
		}
	})

	t.Run("primary screen scroll with fixed footer combines OpScroll and OpMoveRows", func(t *testing.T) {
		h, cl, m := newSyncClient(40, 10)
		var b strings.Builder
		for i := range 7 {
			fmt.Fprintf(&b, "\x1b[%d;1Hbody line %02d", i+1, i)
		}
		b.WriteString("\x1b[8;1H--- FIXED FOOTER 0 ---")
		b.WriteString("\x1b[9;1H--- FIXED FOOTER 1 ---")
		b.WriteString("\x1b[10;1H--- FIXED FOOTER 2 ---")
		h.Feed([]byte(b.String()))
		buildFrame(t, cl, m)
		check(t, h, m)

		// Scroll primary screen up by 1 (emitting OpScroll) and redraw the 3-row
		// fixed footer at rows 7..9 (emitting OpMoveRows src=6 dst=7 count=3).
		movesBefore, rowsBefore := m.moveRowsOps, m.rowOps
		histBefore := m.histNext
		h.Feed([]byte("\x1b[10;1H\r\n" +
			"\x1b[7;1Hbody line 07\x1b[K" +
			"\x1b[8;1H--- FIXED FOOTER 0 ---\x1b[K" +
			"\x1b[9;1H--- FIXED FOOTER 1 ---\x1b[K" +
			"\x1b[10;1H--- FIXED FOOTER 2 ---\x1b[K"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.histNext != histBefore+1 {
			t.Fatalf("histNext = %d, want %d", m.histNext, histBefore+1)
		}
		if m.moveRowsOps != movesBefore+1 {
			t.Fatalf("primary fixed footer: moveRowsOps delta = %d, want 1", m.moveRowsOps-movesBefore)
		}
		if m.rowOps-rowsBefore > 1 {
			t.Fatalf("primary fixed footer: rowOps delta = %d, want <= 1", m.rowOps-rowsBefore)
		}
	})

	t.Run("two disjoint panes scroll in opposite directions", func(t *testing.T) {
		h, cl, m := newSyncClient(40, 15)
		var b strings.Builder
		b.WriteString("\x1b[?1049h")
		for i := 0; i < 7; i++ {
			fmt.Fprintf(&b, "\x1b[%d;1Htop pane line %d", i+1, i)
		}
		b.WriteString("\x1b[8;1H======================")
		for i := 8; i < 15; i++ {
			fmt.Fprintf(&b, "\x1b[%d;1Hbot pane line %d", i+1, i)
		}
		h.Feed([]byte(b.String()))
		buildFrame(t, cl, m)
		check(t, h, m)

		// Top pane scrolls up by 1, bottom pane scrolls down by 2, divider unchanged.
		movesBefore, rowsBefore := m.moveRowsOps, m.rowOps
		h.Feed([]byte("\x1b[1;7r\x1b[7;1H\r\ntop pane line 7\x1b[9;15r\x1b[2T\x1b[9;1Hbot new 0\x1b[10;1Hbot new 1\x1b[r"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps-movesBefore != 2 {
			t.Fatalf("split panes: moveRowsOps delta = %d, want 2", m.moveRowsOps-movesBefore)
		}
		if m.rowOps-rowsBefore > 3 {
			t.Fatalf("split panes: rowOps delta = %d, want <= 3", m.rowOps-rowsBefore)
		}
	})

	t.Run("blank lines inside region and trivial moves ignored", func(t *testing.T) {
		h, cl, m := newSyncClient(40, 10)
		// Consecutive blank lines in the middle of a scroll region stay in one move.
		h.Feed([]byte("\x1b[?1049h\x1b[1;1Hfunc a()\x1b[4;1Hx := 1\x1b[5;1Hy := 2\x1b[7;1Hreturn\x1b[8;1H}\x1b[9;1Hfunc b()"))
		buildFrame(t, cl, m)
		check(t, h, m)

		movesBefore, rowsBefore := m.moveRowsOps, m.rowOps
		h.Feed([]byte("\x1b[1S\x1b[10;1Hz := 3"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps-movesBefore != 1 {
			t.Fatalf("blanks inside run: moveRowsOps delta = %d, want 1", m.moveRowsOps-movesBefore)
		}
		if m.rowOps-rowsBefore > 1 {
			t.Fatalf("blanks inside run: rowOps delta = %d, want <= 1", m.rowOps-rowsBefore)
		}

		// Blank-only screen with only 1 non-blank row shifting does not emit OpMoveRows.
		h.Feed([]byte("\x1b[2J\x1b[3;1Honly one line"))
		buildFrame(t, cl, m)
		movesBefore = m.moveRowsOps
		h.Feed([]byte("\x1b[1S"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps != movesBefore {
			t.Fatalf("single non-blank row shift emitted %d OpMoveRows, want 0", m.moveRowsOps-movesBefore)
		}
	})

	t.Run("kitty image fragments move with rows", func(t *testing.T) {
		h, cl, m := newSyncClient(40, 10)
		h.Feed([]byte("\x1b[?1049h\x1b_Ga=t,i=1,f=32,s=1,v=1,q=2;AAAAAA==\x1b\\"))
		// Place a 4-row image at rows 2..5 (pure-image rows + text below).
		h.Feed([]byte("\x1b[3;1H\x1b_Ga=p,i=1,c=6,r=4,q=2\x1b\\\x1b[7;1Hcaption line 1\x1b[8;1Hcaption line 2"))
		buildFrame(t, cl, m)
		check(t, h, m)

		// Scroll up by 1: image rows and captions move without re-sending OpImgRow.
		movesBefore, imgBefore := m.moveRowsOps, m.imgRowOps
		h.Feed([]byte("\x1b[1S\x1b[10;1Hcaption line 3"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps-movesBefore != 1 {
			t.Fatalf("image scroll up: moveRowsOps delta = %d, want 1", m.moveRowsOps-movesBefore)
		}
		if m.imgRowOps != imgBefore {
			t.Fatalf("image scroll up re-sent %d OpImgRow ops, want 0", m.imgRowOps-imgBefore)
		}

		// Scroll down by 1: image moves back down without re-sending OpImgRow.
		movesBefore, imgBefore = m.moveRowsOps, m.imgRowOps
		h.Feed([]byte("\x1b[1T\x1b[1;1Hheader above image"))
		buildFrame(t, cl, m)
		check(t, h, m)
		if m.moveRowsOps-movesBefore != 1 {
			t.Fatalf("image scroll down: moveRowsOps delta = %d, want 1", m.moveRowsOps-movesBefore)
		}
		if m.imgRowOps != imgBefore {
			t.Fatalf("image scroll down re-sent %d OpImgRow ops, want 0", m.imgRowOps-imgBefore)
		}
	})

	t.Run("real code scrolling byte reduction", func(t *testing.T) {
		// Representative 80-column Go source lines (mix of code, indentation, blanks).
		var code []string
		for i := range 80 {
			switch i % 6 {
			case 0:
				code = append(code, fmt.Sprintf("func processFrame%02d(c *client, body []byte, defs *[]byte) []byte {", i))
			case 1:
				code = append(code, fmt.Sprintf("\tfor y := 0; y < c.rows; y++ { cur := c.h.term.Row(y); _ = cur } // line %02d", i))
			case 2:
				code = append(code, fmt.Sprintf("\tif len(body) > maxUnackedBytes { return append(body, byte(%d)) }", i%10))
			case 3:
				code = append(code, "")
			case 4:
				code = append(code, fmt.Sprintf("\treturn appendBytes(body, screen.AppendRow(nil, c.grid[%d].C, true))", i%36))
			case 5:
				code = append(code, "}")
			}
		}
		const cols, rows, steps = 80, 36, 20
		h, cl, m := newSyncClient(cols, rows)
		var init strings.Builder
		init.WriteString("\x1b[?1049h\x1b[H")
		for y := range rows {
			if y > 0 {
				init.WriteString("\r\n")
			}
			init.WriteString(code[y])
		}
		h.Feed([]byte(init.String()))
		fullFrame := buildFrame(t, cl, m)
		check(t, h, m)

		totalWithMove := 0
		movesBefore := m.moveRowsOps
		for step := range steps {
			h.Feed([]byte("\r\n" + code[rows+step]))
			f := buildFrame(t, cl, m)
			totalWithMove += len(f)
			check(t, h, m)
		}
		// Without OpMoveRows, each step re-sends ~fullFrame bytes (~36 rows).
		baseline := len(fullFrame) * steps
		if m.moveRowsOps-movesBefore != steps {
			t.Fatalf("code scroll: moveRowsOps = %d, want %d", m.moveRowsOps-movesBefore, steps)
		}
		if totalWithMove*5 >= baseline {
			t.Fatalf("code scroll bytes = %d vs baseline %d (want >80%% reduction)", totalWithMove, baseline)
		}
		t.Logf("code scroll (%d steps on %dx%d): %d bytes with OpMoveRows vs ~%d full-frame baseline (%.1f%% reduction)",
			steps, cols, rows, totalWithMove, baseline, 100*(1-float64(totalWithMove)/float64(baseline)))
	})
}

func TestParseHelloResume(t *testing.T) {
	// 3-uvarint, 5-uvarint, and 7-uvarint (normal and 0×0) are accepted.
	sz, req, err := parseHello(Hello(80, 24))
	if err != nil || sz != (Size{Cols: 80, Rows: 24}) || req != (resumeReq{}) {
		t.Fatalf("3-uvarint: sz=%+v req=%+v err=%v", sz, req, err)
	}
	sz, req, err = parseHello(uvarints(Version, 80, 24, 640, 384))
	if err != nil || sz != (Size{Cols: 80, Rows: 24, Width: 640, Height: 384}) || req != (resumeReq{}) {
		t.Fatalf("5-uvarint: sz=%+v req=%+v err=%v", sz, req, err)
	}
	const tok uint64 = 0xfedcba9876543211
	sz, req, err = parseHello(uvarints(Version, 80, 24, 640, 384, tok, 42))
	if err != nil || sz != (Size{Cols: 80, Rows: 24, Width: 640, Height: 384}) || req != (resumeReq{token: tok, seq: 42}) {
		t.Fatalf("7-uvarint: sz=%+v req=%+v err=%v", sz, req, err)
	}
	sz, req, err = parseHello(HelloResume(0, 0, tok, 7))
	if err != nil || sz != (Size{}) || req != (resumeReq{token: tok, seq: 7}) {
		t.Fatalf("0x0 resume: sz=%+v req=%+v err=%v", sz, req, err)
	}
	// Malformed lengths, wrong version, and invalid sizes are rejected.
	for _, bad := range [][]byte{
		nil,
		uvarints(Version, 80),
		uvarints(Version, 80, 24, 640),
		uvarints(Version, 80, 24, 640, 384, tok),
		uvarints(Version, 80, 24, 640, 384, tok, 1, 2),
		uvarints(Version+1, 80, 24, 0, 0, tok, 1),
		uvarints(Version, 0, 30, 0, 0, tok, 1),
		append(HelloResume(80, 24, tok, 1), 0x80),
	} {
		if _, err := ParseHello(bad); err == nil {
			t.Fatalf("ParseHello(%x) succeeded, want error", bad)
		}
	}
}

type resumeConn struct {
	conn    net.Conn
	served  chan error
	m       *model
	mu      sync.Mutex
	frameCh chan int // payload byte length of each received frame
	pageCh  chan int
	wmu     sync.Mutex
	err     error
}

func dialResume(t *testing.T, h *Hub, hello []byte, m *model) *resumeConn {
	t.Helper()
	if m == nil {
		m = &model{
			hist:       map[uint64]*mrow{},
			styles:     map[uint16]bool{},
			links:      map[uint64]string{},
			styleLinks: map[uint16]string{},
			places:     map[uint64]bool{},
			histImg:    map[uint64][]screen.Frag{},
		}
	}
	a, b := net.Pipe()
	served := make(chan error, 1)
	go func() { served <- h.Serve(b) }()
	rc := &resumeConn{
		conn:    a,
		served:  served,
		m:       m,
		frameCh: make(chan int, 64),
		pageCh:  make(chan int, 16),
	}
	go func() {
		for {
			kind, p, err := ReadMessage(a)
			if err != nil {
				return
			}
			if kind == KindImgData {
				continue
			}
			rc.mu.Lock()
			if e := rc.m.apply(p, kind == KindPage); e != nil && rc.err == nil {
				rc.err = e
			}
			rc.mu.Unlock()
			switch kind {
			case KindFrame:
				rc.frameCh <- len(p)
			case KindPage:
				rc.pageCh <- len(p)
			}
		}
	}()
	rc.send(KindHello, hello)
	return rc
}

func (rc *resumeConn) send(kind byte, p []byte) {
	rc.wmu.Lock()
	defer rc.wmu.Unlock()
	_ = WriteMessage(rc.conn, kind, p)
}

func (rc *resumeConn) waitFrame(t *testing.T) int {
	t.Helper()
	select {
	case n := <-rc.frameCh:
		rc.mu.Lock()
		err := rc.err
		rc.mu.Unlock()
		if err != nil {
			t.Fatalf("model.apply: %v", err)
		}
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for frame")
		return 0
	}
}

func (rc *resumeConn) ackAndSync(t *testing.T) (token, seq uint64) {
	t.Helper()
	rc.mu.Lock()
	token, seq = rc.m.token, rc.m.seq
	rc.mu.Unlock()
	rc.send(KindAck, uvarints(seq))
	// Two empty history pages confirm send() drained the ack.
	for range 2 {
		rc.send(KindHistory, uvarints(0, 0))
		select {
		case <-rc.pageCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for page barrier")
		}
	}
	return token, seq
}

func (rc *resumeConn) disconnect(t *testing.T) {
	t.Helper()
	_ = rc.conn.Close()
	select {
	case <-rc.served:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Serve to exit")
	}
}

func (rc *resumeConn) check(t *testing.T, h *Hub) {
	t.Helper()
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.err != nil {
		t.Fatal(rc.err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	compare(t, rc.m, h.term)
}

func fillStyledScreen(h *Hub, rows int) {
	var b strings.Builder
	for i := range rows {
		if i > 0 {
			b.WriteString("\r\n")
		}
		fmt.Fprintf(&b, "\x1b[3%d;1mfunc\x1b[0m \x1b[38;2;120;%d;200mprocessLine%02d\x1b[0m(x int) error { return fmt.Errorf(\"row %%d\", %d) }",
			(i%6)+1, 40+(i*5)%200, i, i)
	}
	h.Feed([]byte(b.String()))
}

func TestTransientDisconnectDiffResume(t *testing.T) {
	t.Run("idle reconnect and deterministic byte benchmark", func(t *testing.T) {
		const cols, rows = 80, 36
		h, _, _ := newHub(cols, rows)
		defer h.Close()
		fillStyledScreen(h, rows)

		// Initial attach (full OpReset baseline).
		rc := dialResume(t, h, Hello(cols, rows), nil)
		resetBytes := rc.waitFrame(t)
		tok1, seq1 := rc.ackAndSync(t)
		if tok1 == 0 || rc.m.resets != 1 || rc.m.sessions != 1 {
			t.Fatalf("initial attach: tok=%d resets=%d sessions=%d", tok1, rc.m.resets, rc.m.sessions)
		}
		rc.check(t, h)
		rc.disconnect(t)

		// Idle reconnect: zero OpReset, rotated token, tiny frame.
		rc2 := dialResume(t, h, HelloResume(cols, rows, tok1, seq1), rc.m)
		idleResumeBytes := rc2.waitFrame(t)
		tok2, seq2 := rc2.ackAndSync(t)
		rc2.check(t, h)
		if rc2.m.resets != 1 {
			t.Fatalf("idle reconnect emitted OpReset (resets=%d)", rc2.m.resets)
		}
		if tok2 == 0 || tok2 == tok1 || seq2 != seq1+1 {
			t.Fatalf("idle reconnect token/seq: tok=%d (prev %d) seq=%d (prev %d)", tok2, tok1, seq2, seq1)
		}
		if idleResumeBytes*20 >= resetBytes {
			t.Fatalf("idle resume bytes = %d vs OpReset %d (want >95%% reduction)", idleResumeBytes, resetBytes)
		}
		rc2.disconnect(t)

		// Consecutive reconnect using rotated token with 2-line change while disconnected.
		h.Feed([]byte("\x1b[5;1H\x1b[K\x1b[32mupdated line 5 while offline\x1b[0m\x1b[12;1H\x1b[K\x1b[33mupdated line 12\x1b[0m"))
		rc3 := dialResume(t, h, HelloResume(cols, rows, tok2, seq2), rc2.m)
		twoLineBytes := rc3.waitFrame(t)
		tok3, seq3 := rc3.ackAndSync(t)
		rc3.check(t, h)
		if rc3.m.resets != 1 || tok3 == tok2 || seq3 != seq2+1 {
			t.Fatalf("2-line resume: resets=%d tok=%d seq=%d", rc3.m.resets, tok3, seq3)
		}
		if twoLineBytes*10 >= resetBytes {
			t.Fatalf("2-line resume bytes = %d vs OpReset %d (want >90%% reduction)", twoLineBytes, resetBytes)
		}
		rc3.disconnect(t)

		// 5 lines scrolled while disconnected.
		var scrollOut strings.Builder
		scrollOut.WriteString("\x1b[36;1H")
		for i := range 5 {
			fmt.Fprintf(&scrollOut, "\r\n\x1b[36mnew scrolled output line %d after sleep\x1b[0m", i)
		}
		h.Feed([]byte(scrollOut.String()))
		rc4 := dialResume(t, h, HelloResume(cols, rows, tok3, seq3), rc3.m)
		scrollResumeBytes := rc4.waitFrame(t)
		_, _ = rc4.ackAndSync(t)
		rc4.check(t, h)
		if rc4.m.resets != 1 {
			t.Fatalf("5-line scroll resume emitted OpReset (resets=%d)", rc4.m.resets)
		}
		if scrollResumeBytes*5 >= resetBytes {
			t.Fatalf("5-line scroll resume bytes = %d vs OpReset %d (want >80%% reduction)", scrollResumeBytes, resetBytes)
		}
		rc4.disconnect(t)

		t.Logf("80x36 styled reconnect wire bytes: OpReset=%d | idle resume=%d (%.1f%% smaller) | 2-line diff=%d (%.1f%% smaller) | 5-line scroll=%d (%.1f%% smaller)",
			resetBytes,
			idleResumeBytes, 100*(1-float64(idleResumeBytes)/float64(resetBytes)),
			twoLineBytes, 100*(1-float64(twoLineBytes)/float64(resetBytes)),
			scrollResumeBytes, 100*(1-float64(scrollResumeBytes)/float64(resetBytes)))
	})

	t.Run("half-open socket takeover (2.5s ping timeout)", func(t *testing.T) {
		h, _, _ := newHub(40, 10)
		defer h.Close()
		fillStyledScreen(h, 10)

		// Idle half-open socket still in h.clients: reconnect takes over directly without OpReset.
		old := dialResume(t, h, Hello(40, 10), nil)
		old.waitFrame(t)
		tokIdle, seqIdle := old.ackAndSync(t)
		resumed := dialResume(t, h, HelloResume(40, 10, tokIdle, seqIdle), old.m)
		resumed.waitFrame(t)
		tokNext, seqNext := resumed.ackAndSync(t)
		resumed.check(t, h)
		if resumed.m.resets != 1 {
			t.Fatalf("half-open idle takeover emitted OpReset (resets=%d)", resumed.m.resets)
		}
		select {
		case <-old.served:
		case <-time.After(5 * time.Second):
			t.Fatal("half-open old client was not closed on takeover")
		}

		// Half-open socket that already sent an unacked frame while dead: falls back to OpReset.
		h.Feed([]byte("\r\noutput sent while half-open"))
		resumed.waitFrame(t) // received on dead socket but not acked
		fallback := dialResume(t, h, HelloResume(40, 10, tokNext, seqNext), nil)
		fallback.waitFrame(t)
		fallback.ackAndSync(t)
		fallback.check(t, h)
		if fallback.m.resets != 1 {
			t.Fatalf("half-open with unacked output did not fall back to OpReset (resets=%d)", fallback.m.resets)
		}
		resumed.disconnect(t)
		fallback.disconnect(t)
	})

	t.Run("page sent before initial OpReset does not lose style definitions", func(t *testing.T) {
		h, _, _ := newHub(30, 3)
		defer h.Close()
		// Same styled text in both history and current screen, while mode 2026
		// holds the first frame so a KindHistory page arrives before OpReset.
		h.Feed([]byte("\x1b[38;2;10;20;30mstyled hist\x1b[0m\r\na\r\nb\r\n\x1b[38;2;10;20;30mstyled screen\x1b[0m\x1b[?2026h"))

		rc := dialResume(t, h, Hello(30, 3), nil)
		rc.send(KindHistory, uvarints(1<<62, 100))
		select {
		case <-rc.pageCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for pre-reset page")
		}
		// Release synchronized update so the initial OpReset frame goes out.
		h.Feed([]byte("\x1b[?2026l"))
		rc.waitFrame(t)
		tok, seq := rc.ackAndSync(t)
		rc.check(t, h)
		rc.disconnect(t)

		// Resuming after that attach also keeps all styles intact.
		h.Feed([]byte("\r\n\x1b[38;2;10;20;30mafter resume\x1b[0m"))
		rc2 := dialResume(t, h, HelloResume(30, 3, tok, seq), rc.m)
		rc2.waitFrame(t)
		rc2.ackAndSync(t)
		rc2.check(t, h)
		if rc2.m.resets != 1 {
			t.Fatalf("resume after pre-reset page emitted OpReset (resets=%d)", rc2.m.resets)
		}
		rc2.disconnect(t)
	})

	t.Run("unacked in-flight frame falls back to OpReset", func(t *testing.T) {
		h, _, _ := newHub(40, 10)
		defer h.Close()
		h.Feed([]byte("hello world"))

		rc := dialResume(t, h, Hello(40, 10), nil)
		rc.waitFrame(t)
		tok, seq := rc.ackAndSync(t)

		// Send another frame, receive it on client, but disconnect WITHOUT acking it.
		h.Feed([]byte("\r\nunacked line"))
		rc.waitFrame(t)
		rc.disconnect(t)

		// Neither old seq nor new seq can resume: server must fall back to OpReset.
		rc2 := dialResume(t, h, HelloResume(40, 10, tok, seq), rc.m)
		rc2.waitFrame(t)
		rc2.ackAndSync(t)
		rc2.check(t, h)
		if rc2.m.resets != 2 {
			t.Fatalf("unacked frame did not fall back to OpReset (resets=%d, want 2)", rc2.m.resets)
		}
		rc2.disconnect(t)
	})

	t.Run("unconfirmed page definitions fall back to OpReset until a newer frame is acked", func(t *testing.T) {
		h, _, _ := newHub(30, 3)
		defer h.Close()
		// Put a uniquely styled line into history before client connects.
		h.Feed([]byte("\x1b[38;2;1;2;3mstyled history\x1b[0m\r\na\r\nb\r\nc\r\nd"))

		rc := dialResume(t, h, Hello(30, 3), nil)
		rc.waitFrame(t)
		tok, seq := rc.ackAndSync(t)

		// Fetch history page: defines the new RGB style in c.styles without a frame ack.
		rc.send(KindHistory, uvarints(1<<62, 100))
		select {
		case <-rc.pageCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for history page")
		}
		rc.disconnect(t)

		// Disconnect right after page with new defs must fall back to OpReset.
		rc2 := dialResume(t, h, HelloResume(30, 3, tok, seq), rc.m)
		rc2.waitFrame(t)
		tok2, seq2 := rc2.ackAndSync(t)
		if rc2.m.resets != 2 {
			t.Fatalf("unconfirmed page defs did not fall back to OpReset (resets=%d, want 2)", rc2.m.resets)
		}
		// Now fetch page, THEN receive and ack a strictly newer frame: resume works again.
		rc2.send(KindHistory, uvarints(1<<62, 100))
		select {
		case <-rc2.pageCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for history page")
		}
		h.Feed([]byte("\r\nconfirm"))
		rc2.waitFrame(t)
		tok2, seq2 = rc2.ackAndSync(t)
		rc2.disconnect(t)

		rc3 := dialResume(t, h, HelloResume(30, 3, tok2, seq2), rc2.m)
		rc3.waitFrame(t)
		rc3.ackAndSync(t)
		rc3.check(t, h)
		if rc3.m.resets != 2 {
			t.Fatalf("confirmed page defs fell back to OpReset (resets=%d, want 2)", rc3.m.resets)
		}
		rc3.disconnect(t)
	})

	t.Run("wrong token, wrong seq, single-use, TTL expiry, and cache eviction", func(t *testing.T) {
		h, _, _ := newHub(30, 6)
		defer h.Close()
		var offset atomic.Int64
		h.now = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
		h.Feed([]byte("baseline"))

		// Wrong token -> OpReset.
		rc := dialResume(t, h, HelloResume(30, 6, 0xdeadbeef, 1), nil)
		rc.waitFrame(t)
		tok, seq := rc.ackAndSync(t)
		if rc.m.resets != 1 {
			t.Fatalf("wrong token resets=%d, want 1", rc.m.resets)
		}
		rc.disconnect(t)

		// Wrong seq consumes the single-use token AND falls back to OpReset.
		badSeq := dialResume(t, h, HelloResume(30, 6, tok, seq+99), nil)
		badSeq.waitFrame(t)
		if badSeq.m.resets != 1 {
			t.Fatalf("wrong seq resets=%d, want 1", badSeq.m.resets)
		}
		badSeq.disconnect(t)
		replay := dialResume(t, h, HelloResume(30, 6, tok, seq), rc.m)
		replay.waitFrame(t)
		if replay.m.resets != 2 {
			t.Fatalf("reused token after mismatch did not fall back to OpReset (resets=%d)", replay.m.resets)
		}
		tok, seq = replay.ackAndSync(t)
		replay.disconnect(t)

		// Single-use: first client resumes, second client with same token gets OpReset.
		first := dialResume(t, h, HelloResume(30, 6, tok, seq), replay.m)
		first.waitFrame(t)
		if first.m.resets != 2 {
			t.Fatalf("first resume resets=%d, want 2", first.m.resets)
		}
		second := dialResume(t, h, HelloResume(30, 6, tok, seq), nil)
		second.waitFrame(t)
		if second.m.resets != 1 {
			t.Fatalf("second client reusing token did not get OpReset (resets=%d)", second.m.resets)
		}
		tok, seq = first.ackAndSync(t)
		first.disconnect(t)
		second.disconnect(t)

		// Expired TTL (> resumeTTL) falls back to OpReset.
		offset.Add(int64(resumeTTL + time.Second))
		expired := dialResume(t, h, HelloResume(30, 6, tok, seq), first.m)
		expired.waitFrame(t)
		if expired.m.resets != 3 {
			t.Fatalf("expired token did not fall back to OpReset (resets=%d, want 3)", expired.m.resets)
		}
		expired.disconnect(t)

		// Cache eviction: > maxResume (4) clients disconnect; oldest evicted, newest 4 resume.
		type saved struct {
			tok, seq uint64
			m        *model
		}
		var list []saved
		for range maxResume + 1 {
			offset.Add(int64(time.Second))
			c := dialResume(t, h, Hello(30, 6), nil)
			c.waitFrame(t)
			ct, cs := c.ackAndSync(t)
			c.disconnect(t)
			list = append(list, saved{ct, cs, c.m})
		}
		evicted := dialResume(t, h, HelloResume(30, 6, list[0].tok, list[0].seq), list[0].m)
		evicted.waitFrame(t)
		if evicted.m.resets != 2 {
			t.Fatalf("oldest evicted entry did not fall back to OpReset (resets=%d, want 2)", evicted.m.resets)
		}
		evicted.disconnect(t)
		for i := 1; i < len(list); i++ {
			c := dialResume(t, h, HelloResume(30, 6, list[i].tok, list[i].seq), list[i].m)
			c.waitFrame(t)
			c.check(t, h)
			if c.m.resets != 1 {
				t.Fatalf("cached entry %d fell back to OpReset (resets=%d, want 1)", i, c.m.resets)
			}
			c.disconnect(t)
		}
	})

	t.Run("resize, histCut, alt screen, history eviction, and 0x0 hello while disconnected", func(t *testing.T) {
		h, _, _ := newHub(20, 6)
		defer h.Close()
		h.Feed([]byte("1\r\n2\r\n3\r\n4\r\n5\r\n6"))

		rc := dialResume(t, h, Hello(20, 6), nil)
		rc.waitFrame(t)
		tok, seq := rc.ackAndSync(t)
		rc.check(t, h)
		rc.disconnect(t)

		// Shrink then grow back (triggers OpHistCut on cached baseline) + more output while disconnected.
		if err := h.setSize(Size{Cols: 20, Rows: 4}); err != nil {
			t.Fatal(err)
		}
		if err := h.setSize(Size{Cols: 20, Rows: 6}); err != nil {
			t.Fatal(err)
		}
		h.Feed([]byte("\r\n7\r\n8\r\n9"))
		rc2 := dialResume(t, h, HelloResume(20, 6, tok, seq), rc.m)
		rc2.waitFrame(t)
		tok, seq = rc2.ackAndSync(t)
		rc2.check(t, h)
		if rc2.m.resets != 1 {
			t.Fatalf("resize+histCut resume emitted OpReset (resets=%d)", rc2.m.resets)
		}
		rc2.disconnect(t)

		// Switch to alt screen while disconnected, reconnect with 0x0 hello (keeps size).
		h.Feed([]byte("\x1b[?1049h\x1b[Halt screen line 1\r\nalt screen line 2"))
		rc3 := dialResume(t, h, HelloResume(0, 0, tok, seq), rc2.m)
		rc3.waitFrame(t)
		tok, seq = rc3.ackAndSync(t)
		rc3.check(t, h)
		if rc3.m.resets != 1 || !rc3.m.alt {
			t.Fatalf("alt screen resume: resets=%d alt=%v", rc3.m.resets, rc3.m.alt)
		}
		rc3.disconnect(t)

		// Exit alt screen, scroll primary, and resize to a different size on reconnect.
		h.Feed([]byte("\x1b[?1049l\r\nback to primary 1\r\nback to primary 2"))
		rc4 := dialResume(t, h, HelloResume(25, 8, tok, seq), rc3.m)
		rc4.waitFrame(t)
		tok, seq = rc4.ackAndSync(t)
		rc4.check(t, h)
		if rc4.m.resets != 1 || rc4.m.alt || rc4.m.cols != 25 || rc4.m.rows != 8 {
			t.Fatalf("exit alt + resize resume: resets=%d alt=%v size=%dx%d", rc4.m.resets, rc4.m.alt, rc4.m.cols, rc4.m.rows)
		}
		rc4.disconnect(t)

		// Evict history lines while disconnected (exceeds screen.maxHistLines = 50000).
		var bulk strings.Builder
		for i := range 50100 {
			fmt.Fprintf(&bulk, "hist-%d\r\n", i)
		}
		h.Feed([]byte(bulk.String()))
		rc5 := dialResume(t, h, HelloResume(25, 8, tok, seq), rc4.m)
		rc5.waitFrame(t)
		rc5.ackAndSync(t)
		rc5.check(t, h)
		if rc5.m.resets != 1 || rc5.m.histFirst == 0 {
			t.Fatalf("history eviction resume: resets=%d histFirst=%d", rc5.m.resets, rc5.m.histFirst)
		}
		rc5.disconnect(t)
	})

	t.Run("Hub.Close clears resume cache", func(t *testing.T) {
		h, _, _ := newHub(20, 4)
		rc := dialResume(t, h, Hello(20, 4), nil)
		rc.waitFrame(t)
		tok, seq := rc.ackAndSync(t)
		rc.disconnect(t)

		h.Close()
		h.mu.Lock()
		n := len(h.resumes)
		h.mu.Unlock()
		if n != 0 {
			t.Fatalf("Hub.Close left %d cached resumes", n)
		}
		a, b := net.Pipe()
		defer a.Close()
		if err := h.ServeHello(b, HelloResume(20, 4, tok, seq)); err != ErrClosed {
			t.Fatalf("ServeHello after Close = %v, want ErrClosed", err)
		}
	})
}
