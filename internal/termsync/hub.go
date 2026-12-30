package termsync

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"iwato/internal/screen"
)

// Timing of frames: a frame goes out once output has paused for quiet (or
// immediately once after client input within inputEchoWindow, skipping both
// quiet and adaptive frame spacing, with one spare unacked slot up to
// maxUnacked), or at most every busy while it continues. While the program
// holds a synchronized update (mode 2026) the frame waits for its end, up
// to syncLimit. A client gets no new frame while its unacked frame limit
// (maxUnacked on low-RTT links, scaled down to minUnacked as smoothed RTT
// rises) or maxUnackedBytes await its ack; on higher-RTT links the busy
// interval also scales up to maxBusy so rapid output skips intermediate
// frames.
const (
	quiet           = 4 * time.Millisecond
	busy            = 16 * time.Millisecond
	maxBusy         = 48 * time.Millisecond
	syncLimit       = time.Second
	maxUnacked      = 6
	minUnacked      = 2
	maxUnackedBytes = 64 << 10
	// RTT thresholds for adaptive frame pacing and backpressure. Samples
	// above rttMax are ignored (e.g. a hidden tab pausing acks).
	rttLow          = 25 * time.Millisecond
	rttStep         = 35 * time.Millisecond
	rttMid          = 40 * time.Millisecond
	rttHighUnacked  = 100 * time.Millisecond
	rttHigh         = 125 * time.Millisecond
	rttMax          = 2 * time.Second
	inputEchoWindow = 100 * time.Millisecond
	// maxInputBytes bounds a client's input waiting for the program (one
	// message more may wait while the program reads none).
	maxInputBytes = 1 << 20
	// maxPage bounds the history lines of one page.
	maxPage = 1000
	// A client's queue of events (clipboard writes and links to open) is
	// bounded while the client lags: it keeps only the latest clipboard
	// write, up to maxOpens links, and maxEventBytes of text in all
	// (screen.maxOSC bounds one clipboard write to 768 KiB).
	maxOpens      = 16
	maxEventBytes = 1 << 20
	// maxAlerts bounds the alerts a hub keeps.
	maxAlerts = 4
	// Images go out in pieces of imageChunk bytes, between frames while
	// few await their ack, for up to maxImageSends requests at a time (the
	// page keeps fewer outstanding).
	imageChunk    = 64 << 10
	maxImageSends = 1024
	// A client's placements are forgotten, those the hub evicted, once it
	// has been sent this many.
	maxClientPlaces = 8192
	// Bounded cache of disconnected fully-acked client baselines for transient
	// reconnect diff resume.
	maxResume = 4
	resumeTTL = 5 * time.Minute
)

// Alert is a bell or a desktop notification from the program.
type Alert struct {
	At    time.Time
	Input time.Time // the last client input before it
	Text  string    // a notification's text; "" for a bell
}

// Activity is who last acted on the terminal and what the program asked
// for attention.
type Activity struct {
	// Input is the last client input: keys, paste, mouse, a resize, a
	// client attaching or leaving.
	Input time.Time
	// Alerts counts the alerts so far; Recent are the last of them.
	Alerts uint64
	Recent []Alert
	// Status is what the program reports of itself (OSC 7501). Ended is
	// its last done, blocked or error, the Ends-th, which came at EndAt;
	// Replayed of them were in the replayed output, which is still being
	// fed while Replaying.
	Status, Ended  screen.Status
	Ends, Replayed uint64
	EndAt          time.Time
	Replaying      bool
}

// Hub holds a session's terminal and serves its clients.
type Hub struct {
	mu        sync.Mutex
	term      *screen.Term
	clients   map[*client]struct{}
	resumes   map[uint64]*resumeState
	syncSince time.Time // when the current synchronized update began
	closed    bool
	activity  Activity
	bells     int
	fed       int64 // bytes of output so far
	replay    int64 // how many of the first are replayed: no query in them is answered
	goneAt    int64 // where in the output the program went away, 0 when not known

	input   func([]byte) error
	inputMu sync.Mutex
	resize  func(Size) error
	replies chan []byte
	done    chan struct{}
	now     func() time.Time // nil uses time.Now; overridden by tests
}

func (h *Hub) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// NewHub returns a hub for a program on a terminal of cols×rows. input
// writes to the program (client input and answers to its queries); resize
// sizes the program's terminal. resize is called without the hub's lock.
func NewHub(cols, rows int, input func([]byte) error, resize func(Size) error) *Hub {
	h := &Hub{term: screen.New(cols, rows), clients: map[*client]struct{}{}, resumes: map[uint64]*resumeState{}, input: input, resize: resize,
		replies: make(chan []byte, 64), done: make(chan struct{})}
	h.term.Reply = func(b []byte) {
		select {
		case h.replies <- append([]byte(nil), b...):
		default:
		}
	}
	go func() {
		for {
			select {
			case b := <-h.replies:
				h.write(b)
			case <-h.done:
				return
			}
		}
	}()
	return h
}

func (h *Hub) write(b []byte) error {
	h.inputMu.Lock()
	defer h.inputMu.Unlock()
	return h.input(b)
}

// State is the screen's state (screen.Term.State), for a recording's next
// part.
func (h *Hub) State() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.term.State()
}

// Feed takes output from the program.
func (h *Hub) Feed(b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	was := h.term.Modes().Sync
	for len(b) > 0 {
		n := len(b)
		for _, at := range []int64{h.replay, h.goneAt} {
			if at > h.fed && at-h.fed < int64(n) {
				n = int(at - h.fed)
			}
		}
		h.term.NoReplies = h.fed < h.replay
		_, before := h.term.History()
		h.term.Write(b[:n])
		h.cutHistory(before)
		b, h.fed = b[n:], h.fed+int64(n)
		if h.fed == h.goneAt {
			h.term.ClearStatus()
		}
		if h.fed == h.replay {
			_, h.activity.Replayed = h.term.Ended()
		}
		h.activity.Replaying = h.fed < h.replay
	}
	h.term.NoReplies = false
	if m := h.term.Modes(); m.Sync && !was {
		h.syncSince = h.clock()
	}
	events := h.term.TakeEvents()
	if b := h.term.Bells(); b != h.bells {
		h.bells = b
		h.alert("")
	}
	h.noteStatus()
	events = slices.DeleteFunc(events, func(e screen.Event) bool {
		if e.Kind == screen.EventNotify {
			h.alert(e.Text)
		}
		return e.Kind == screen.EventNotify
	})
	for c := range h.clients {
		c.queue(events)
		c.wakeUp()
	}
}

func (h *Hub) noteStatus() {
	a := &h.activity
	a.Status = h.term.Status()
	ended, n := h.term.Ended()
	a.Ended = ended // a repeat's new line too
	if n != a.Ends {
		a.Ends, a.EndAt = n, time.Now()
	}
}

func (h *Hub) alert(text string) {
	a := &h.activity
	a.Alerts++
	a.Recent = append(a.Recent, Alert{At: time.Now(), Input: a.Input, Text: text})
	if len(a.Recent) > maxAlerts {
		a.Recent = slices.Delete(a.Recent, 0, len(a.Recent)-maxAlerts)
	}
}

func (h *Hub) touched() {
	h.mu.Lock()
	h.activity.Input = time.Now()
	h.mu.Unlock()
}

// ReadStatuses has the terminal read OSC 7501, before any output: the
// first replay bytes are replayed (an answer to their queries would go to
// whatever runs now, a shell's command line), and the program that
// reported went away at gone in them (0: not).
func (h *Hub) ReadStatuses(replay, gone int64) {
	h.mu.Lock()
	h.term.Statuses, h.replay, h.goneAt = true, replay, gone
	h.activity.Replaying = replay > 0
	h.mu.Unlock()
}

// Gone tells that the program that had the foreground went away, after
// the output fed so far.
func (h *Hub) Gone() {
	h.mu.Lock()
	h.term.ClearStatus()
	h.noteStatus()
	h.mu.Unlock()
}

// Activity returns the terminal's activity.
func (h *Hub) Activity() Activity {
	h.mu.Lock()
	defer h.mu.Unlock()
	a := h.activity
	a.Recent = slices.Clone(a.Recent)
	return a
}

// Dir is the working directory the program last reported (OSC 7).
func (h *Hub) Dir() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.term.Dir()
}

// Screen returns the terminal's size and the text of the rows it shows
// (without trailing blanks).

func (h *Hub) Screen() (cols, rows int, lines []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cols, rows = h.term.Size()
	lines = make([]string, rows)
	var b strings.Builder
	for y := range rows {
		b.Reset()
		for _, c := range h.term.Row(y).C {
			switch {
			case c.W == 0:
				continue // the right half of a wide character
			case c.R == 0:
				b.WriteByte(' ')
			default:
				b.WriteRune(c.R)
				b.WriteString(c.Comb)
			}
		}
		lines[y] = strings.TrimRight(b.String(), " ")
	}
	return cols, rows, lines
}

// Title is the title the program last set (OSC 0, 2).
func (h *Hub) Title() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.term.Title()
}

// Topic is what the program said it works on (OSC 6464 ; topic).
func (h *Hub) Topic() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.term.Topic()
}

// Background is the titles of what the program left running.
func (h *Hub) Background() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.term.Background()
}

// setSize sizes the program's terminal and the screen for a client.
func (h *Hub) setSize(sz Size) error {
	if err := h.resize(sz); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, before := h.term.History()
	h.term.Resize(sz.Cols, sz.Rows)
	h.term.SetPixels(sz.Width, sz.Height)
	h.cutHistory(before)
	for c := range h.clients {
		c.wakeUp()
	}
	return nil
}

// cutHistory has the clients drop the lines the screen took back out of the
// history, which went up to before.
func (h *Hub) cutHistory(before uint64) {
	_, next := h.term.History()
	if next >= before {
		return
	}
	for c := range h.clients {
		if next < c.histNext {
			c.histNext, c.histCut = next, true
		}
	}
	for _, r := range h.resumes {
		if next < r.histNext {
			r.histNext, r.histCut = next, true
		}
	}
}

// Close ends the hub: the program ended. Clients get what is left and are
// disconnected.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	clients := h.clients
	h.clients = map[*client]struct{}{}
	h.resumes = nil
	h.mu.Unlock()
	close(h.done)
	for c := range clients {
		c.endOnce.Do(func() { close(c.ending) })
	}
}

// ErrClosed is Serve's error once the program has ended.
var ErrClosed = errors.New("the terminal session has ended")

// Serve serves one client on rw until it disconnects or the hub closes.
// The client's first message must be a hello.
func (h *Hub) Serve(rw io.ReadWriteCloser) error {
	kind, p, err := ReadMessage(rw)
	if err != nil {
		rw.Close()
		return err
	}
	if kind != KindHello {
		rw.Close()
		return errors.New("expected hello")
	}
	return h.ServeHello(rw, p)
}

// ServeHello is Serve after the hello has been read.
func (h *Hub) ServeHello(rw io.ReadWriteCloser, hello []byte) error {
	defer rw.Close()
	sz, req, err := parseHello(hello)
	if err != nil {
		return err
	}
	if sz.Cols != 0 {
		if err = h.setSize(sz); err != nil {
			return err
		}
	}
	c := &client{h: h, rw: rw, wake: make(chan struct{}, 1), ackWake: make(chan struct{}, 1), reqs: make(chan [2]uint64, 16), imgReqs: make(chan uint32, maxImageSends), done: make(chan struct{}), ending: make(chan struct{}), sent: make(chan struct{}), written: make(chan struct{}), token: newSessionToken()}
	c.inCond = sync.NewCond(&c.inMu)
	var replaced *client
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return ErrClosed
	}
	if r, old := h.takeResumeLocked(req.token, req.seq); r != nil {
		c.restore(r)
		replaced = old
	}
	h.clients[c] = struct{}{}
	h.mu.Unlock()
	if replaced != nil {
		replaced.finish()
	}
	h.touched()
	c.wakeUp()
	go c.send()
	go c.writeInput()
	err = c.read()
	c.inMu.Lock()
	c.inEnd = true
	c.inCond.Broadcast()
	c.inMu.Unlock()
	c.finish()
	<-c.written
	<-c.sent
	h.mu.Lock()
	delete(h.clients, c)
	h.saveResumeLocked(c)
	h.mu.Unlock()
	h.touched()
	if e := c.inputErr(); e != nil {
		return e
	}
	return err
}

// resumeState is a fully-acked client's baseline saved on disconnect (or taken
// over from a half-open socket) so a transient reconnect resumes with a diff.
type resumeState struct {
	token               uint64
	savedAt             time.Time
	seq                 uint64
	version             uint64
	cols, rows          int
	alt                 bool
	grid                []screen.Row
	cx, cy              int
	cursorFlags, shape  int
	modes               []uint64
	title               string
	bells               int
	histFirst, histNext uint64
	histCut             bool
	styles              []bool
	links               map[uint32]bool
	places              map[uint32]bool
}

func newSessionToken() uint64 {
	var b [8]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			return 0
		}
		if v := binary.LittleEndian.Uint64(b[:]); v != 0 {
			return v
		}
	}
}

func (h *Hub) pruneResumesLocked(now time.Time) {
	for tok, r := range h.resumes {
		if now.Sub(r.savedAt) > resumeTTL {
			delete(h.resumes, tok)
		}
	}
}

func (h *Hub) saveResumeLocked(c *client) {
	if h.closed || c.stolen || !c.ready || !c.tokenSent || c.token == 0 || c.seq == 0 {
		return
	}
	c.flowMu.Lock()
	acked := c.acked
	c.flowMu.Unlock()
	if acked != c.seq || acked < c.defSafeSeq {
		return
	}
	now := h.clock()
	h.pruneResumesLocked(now)
	for len(h.resumes) >= maxResume {
		var oldestTok uint64
		var oldestAt time.Time
		for tok, r := range h.resumes {
			if oldestTok == 0 || r.savedAt.Before(oldestAt) {
				oldestTok, oldestAt = tok, r.savedAt
			}
		}
		delete(h.resumes, oldestTok)
	}
	r := c.takeBaseline(now)
	h.resumes[r.token] = r
}

// takeResumeLocked consumes a single-use resume token from h.resumes or from a
// still-attached half-open client (e.g. a 2.5 s ping timeout before TCP closes).
func (h *Hub) takeResumeLocked(token, seq uint64) (*resumeState, *client) {
	if token == 0 || seq == 0 {
		return nil, nil
	}
	now := h.clock()
	h.pruneResumesLocked(now)
	if r, ok := h.resumes[token]; ok {
		delete(h.resumes, token)
		if r.seq == seq {
			return r, nil
		}
		return nil, nil
	}
	for old := range h.clients {
		if old.token != token {
			continue
		}
		old.token = 0
		if !old.ready || !old.tokenSent || old.seq == 0 || old.seq != seq {
			return nil, nil
		}
		old.flowMu.Lock()
		acked := old.acked
		old.flowMu.Unlock()
		if acked != old.seq || acked < old.defSafeSeq {
			return nil, nil
		}
		old.stolen = true
		delete(h.clients, old)
		return old.takeBaseline(now), old
	}
	return nil, nil
}

func (c *client) takeBaseline(now time.Time) *resumeState {
	r := &resumeState{
		token:       c.token,
		savedAt:     now,
		seq:         c.seq,
		version:     c.version,
		cols:        c.cols,
		rows:        c.rows,
		alt:         c.alt,
		grid:        c.grid,
		cx:          c.cx,
		cy:          c.cy,
		cursorFlags: c.cursorFlags,
		shape:       c.shape,
		modes:       c.modes,
		title:       c.title,
		bells:       c.bells,
		histFirst:   c.histFirst,
		histNext:    c.histNext,
		histCut:     c.histCut,
		styles:      c.styles,
		links:       c.links,
		places:      c.places,
	}
	c.grid = nil
	c.modes = nil
	c.styles = nil
	c.links = nil
	c.places = nil
	return r
}

func (c *client) restore(r *resumeState) {
	c.ready = true
	c.seq = r.seq
	c.acked = r.seq
	c.version = r.version
	c.cols, c.rows, c.alt = r.cols, r.rows, r.alt
	c.grid = r.grid
	c.cx, c.cy, c.cursorFlags, c.shape = r.cx, r.cy, r.cursorFlags, r.shape
	c.modes = r.modes
	c.title = r.title
	c.bells = r.bells
	c.histFirst, c.histNext, c.histCut = r.histFirst, r.histNext, r.histCut
	c.styles = r.styles
	c.links = r.links
	c.places = r.places
}

// client is one attached browser and what it was last sent.
type client struct {
	h       *Hub
	rw      io.ReadWriteCloser
	wake    chan struct{}
	ackWake chan struct{}
	reqs    chan [2]uint64
	imgReqs chan uint32
	done    chan struct{}
	ending  chan struct{} // the hub closed: send what is left, then end
	sent    chan struct{} // closed when send returns
	once    sync.Once
	endOnce sync.Once
	seq     uint64

	// Written by read, read by send.
	flowMu   sync.Mutex
	acked    uint64
	ackedAt  time.Time
	inputSeq uint64
	inputAt  time.Time

	// Input and resizes wait here for writeInput, so that a program slow
	// to read them does not hold up the acks.
	inMu    sync.Mutex
	inCond  *sync.Cond
	inQueue []inputItem
	inBytes int
	inEnd   bool  // read returned: write what is queued, then end
	ended   bool  // finish was called
	inErr   error // writing failed
	written chan struct{}

	// Under h.mu:
	events     []screen.Event
	eventBytes int
	// What the client has (only touched by send, under h.mu).
	ready               bool
	token               uint64
	tokenSent           bool
	stolen              bool   // baseline taken over by a reconnecting client
	defSafeSeq          uint64 // page() emitted defs; acked must reach this before caching
	version             uint64
	cols, rows          int
	alt                 bool
	grid                []screen.Row
	cx, cy              int
	cursorFlags, shape  int
	modes               []uint64
	title               string
	bells               int
	histFirst, histNext uint64
	histCut             bool // histNext went back: the client has not been told
	styles              []bool
	links               map[uint32]bool
	places              map[uint32]bool
}

// queue adds events for the client, within the queue's bounds. A clipboard
// write replaces the one queued before it (only the last one would stay in
// the clipboard); a link to open that does not fit is dropped.
func (c *client) queue(events []screen.Event) {
	for _, e := range events {
		switch e.Kind {
		case screen.EventClipboard:
			c.events = slices.DeleteFunc(c.events, func(q screen.Event) bool {
				if q.Kind != screen.EventClipboard {
					return false
				}
				c.eventBytes -= len(q.Text)
				return true
			})
		case screen.EventOpen:
			opens := 0
			for _, q := range c.events {
				if q.Kind == screen.EventOpen {
					opens++
				}
			}
			if opens >= maxOpens {
				continue
			}
		}
		if c.eventBytes+len(e.Text) > maxEventBytes {
			continue
		}
		c.events = append(c.events, e)
		c.eventBytes += len(e.Text)
	}
}

func (c *client) wakeUp() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *client) wakeAck() {
	select {
	case c.ackWake <- struct{}{}:
	default:
	}
}

func (c *client) finish() {
	c.once.Do(func() {
		close(c.done)
		c.rw.Close()
		c.inMu.Lock()
		c.ended = true
		c.inCond.Broadcast()
		c.inMu.Unlock()
	})
}

// inputItem is input for the program, or a resize.
type inputItem struct {
	input  []byte
	resize bool
	size   Size
}

// enqueue queues an item for writeInput, waiting while the queue is full.
func (c *client) enqueue(it inputItem) error {
	c.inMu.Lock()
	defer c.inMu.Unlock()
	for c.inErr == nil && !c.ended && c.inBytes > 0 && c.inBytes+len(it.input) > maxInputBytes {
		c.inCond.Wait()
	}
	if c.inErr != nil {
		return c.inErr
	}
	if c.ended {
		return net.ErrClosed
	}
	c.inQueue = append(c.inQueue, it)
	c.inBytes += len(it.input)
	c.inCond.Broadcast()
	return nil
}

func (c *client) inputErr() error {
	c.inMu.Lock()
	defer c.inMu.Unlock()
	return c.inErr
}

// writeInput writes the queued items in order until read has returned and
// the queue is empty, or a write fails (which ends the client).
func (c *client) writeInput() {
	defer close(c.written)
	for {
		c.inMu.Lock()
		for len(c.inQueue) == 0 && !c.inEnd {
			c.inCond.Wait()
		}
		if len(c.inQueue) == 0 {
			c.inMu.Unlock()
			return
		}
		it := c.inQueue[0]
		c.inQueue = c.inQueue[1:]
		c.inMu.Unlock()
		var err error
		if it.resize {
			err = c.h.setSize(it.size)
		} else {
			err = c.h.write(it.input)
		}
		c.inMu.Lock()
		c.inBytes -= len(it.input)
		if err != nil {
			c.inErr, c.inQueue = err, nil
		}
		c.inCond.Broadcast()
		c.inMu.Unlock()
		if err != nil {
			c.finish()
			return
		}
	}
}

func (c *client) read() error {
	for {
		kind, p, err := ReadMessage(c.rw)
		if err != nil {
			return err
		}
		switch kind {
		case KindInput:
			c.h.touched()
			c.flowMu.Lock()
			c.inputSeq++
			c.inputAt = c.h.clock()
			c.flowMu.Unlock()
			if err = c.enqueue(inputItem{input: p}); err != nil {
				return err
			}
		case KindResize:
			sz, ok := ParseResize(p)
			if !ok {
				return errors.New("invalid resize")
			}
			c.h.touched()
			if err = c.enqueue(inputItem{resize: true, size: sz}); err != nil {
				return err
			}
		case KindAck:
			v, ok := readUvarints(p, 1)
			if !ok {
				return errors.New("invalid ack")
			}
			c.flowMu.Lock()
			if v[0] > c.acked {
				c.acked = v[0]
				c.ackedAt = c.h.clock()
			}
			c.flowMu.Unlock()
			c.wakeAck()
		case KindHistory:
			v, ok := readUvarints(p, 2)
			if !ok {
				return errors.New("invalid history request")
			}
			select {
			case c.reqs <- [2]uint64{v[0], v[1]}:
			default:
			}
		case KindImage:
			v, ok := readUvarints(p, 1)
			if !ok || v[0] > 1<<32-1 {
				return errors.New("invalid image request")
			}
			select {
			case c.imgReqs <- uint32(v[0]):
			default:
				return errors.New("too many image requests")
			}
		case KindHello:
		default:
			return errors.New("unknown message")
		}
	}
}

type unackedFrame struct {
	bytes int
	sent  time.Time
}

// pacer tracks a client's smoothed RTT and derives its frame interval and
// in-flight frame limit. Feeding the EWMA from the minimum of the last 3
// valid samples filters out both browser requestAnimationFrame draw waits
// (typically 0–16 ms) and up to two brief tab/GC pauses below rttMax.
type pacer struct {
	win     [3]time.Duration
	winIdx  int
	samples int
	srtt    time.Duration
}

func (p *pacer) observe(sample time.Duration) {
	if sample < 0 || sample > rttMax {
		return
	}
	p.win[p.winIdx] = sample
	p.winIdx = (p.winIdx + 1) % len(p.win)
	if p.samples < len(p.win) {
		p.samples++
	}
	switch p.samples {
	case 1:
		// Wait for a second sample so one stale first ack cannot poison RTT.
	case 2:
		p.srtt = min(p.win[0], p.win[1])
	default:
		m := min(p.win[0], p.win[1], p.win[2])
		p.srtt = (p.srtt*3 + m) / 4
	}
}

func (p *pacer) hasRTT() bool { return p.samples >= 2 }

func (p *pacer) busyInterval() time.Duration {
	if !p.hasRTT() || p.srtt <= rttLow {
		return busy
	}
	if p.srtt >= rttHigh {
		return maxBusy
	}
	return busy + (maxBusy-busy)*(p.srtt-rttLow)/(rttHigh-rttLow)
}

func (p *pacer) unackedLimit() int {
	if !p.hasRTT() || p.srtt <= rttLow {
		return maxUnacked
	}
	switch {
	case p.srtt < rttStep:
		return 5
	case p.srtt < rttMid:
		return 4
	case p.srtt < rttHighUnacked:
		return 3
	default:
		return minUnacked
	}
}

func (p *pacer) frameGap(b time.Duration) time.Duration {
	if !p.hasRTT() || p.srtt <= rttLow {
		return 0
	}
	if p.srtt >= rttMid {
		return b
	}
	return b * (p.srtt - rttLow) / (rttMid - rttLow)
}

func (p *pacer) wait(now, first, last, lastSent time.Time, echo bool) time.Duration {
	if echo {
		return 0
	}
	b := p.busyInterval()
	var w time.Duration
	if now.Sub(last) < quiet && now.Sub(first) < b {
		w = min(last.Add(quiet).Sub(now), first.Add(b).Sub(now))
	}
	// On higher-RTT links, also pace consecutive frames so rapid bursts
	// with >quiet gaps (spinners, LLM streaming) coalesce instead of
	// sending a frame per burst.
	if g := p.frameGap(b); g > 0 && !lastSent.IsZero() {
		if gap := lastSent.Add(g).Sub(now); gap > w {
			w = gap
		}
	}
	return w
}

// send writes frames when something changed, pages when asked.
func (c *client) send() {
	defer close(c.sent)
	defer c.finish()
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	var timeout <-chan time.Time
	dirty := false
	var first, last, lastSent time.Time
	var seenInputSeq uint64
	var p pacer
	// The frames not acked yet, oldest first.
	var unacked []unackedFrame
	var unackedSeq uint64 // the seq of unacked[0]
	unackedBytes := 0
	// Images being sent, a piece per turn of the loop.
	var images []*imageSend
	drain := func() {
		c.flowMu.Lock()
		acked, ackedAt := c.acked, c.ackedAt
		c.flowMu.Unlock()
		var lastAckSent time.Time
		var lastAckSeq uint64
		for len(unacked) > 0 && unackedSeq <= acked {
			lastAckSent = unacked[0].sent
			lastAckSeq = unackedSeq
			unackedBytes -= unacked[0].bytes
			unacked = unacked[1:]
			unackedSeq++
		}
		if len(unacked) == 0 {
			unacked = nil
		}
		if lastAckSeq != 0 && lastAckSeq == acked {
			p.observe(ackedAt.Sub(lastAckSent))
		}
	}
	for {
		drain()
		var more <-chan struct{}
		if len(images) > 0 && len(unacked) < maxUnacked/2 {
			more = closed
		}
		select {
		case <-c.done:
			return
		case <-c.ending:
			// The program's last output still goes out.
			if f := c.frame(); f != nil {
				_ = WriteMessage(c.rw, KindFrame, f)
			}
			return
		case r := <-c.reqs:
			page := c.page(r[0], r[1])
			if page == nil || WriteMessage(c.rw, KindPage, page) != nil {
				return
			}
			continue
		case key := <-c.imgReqs:
			if !slices.ContainsFunc(images, func(i *imageSend) bool { return i.key == key }) {
				images = append(images, c.image(key))
			}
			continue
		case <-more:
			im := images[0]
			if WriteMessage(c.rw, KindImgData, im.next()) != nil {
				return
			}
			if im.done() {
				images = images[1:]
			}
			continue
		case <-c.wake:
			now := c.h.clock()
			if !dirty {
				dirty, first = true, now
			}
			last = now
		case <-c.ackWake:
		case <-timeout:
			timeout = nil
		}
		if !dirty {
			continue
		}
		drain()
		c.flowMu.Lock()
		inSeq, inAt := c.inputSeq, c.inputAt
		c.flowMu.Unlock()
		now := c.h.clock()
		echo := inSeq != seenInputSeq && !inAt.IsZero() && now.Sub(inAt) < inputEchoWindow
		limit := p.unackedLimit()
		if echo {
			limit = min(limit+1, maxUnacked)
		}
		if len(unacked) >= limit || unackedBytes >= maxUnackedBytes {
			continue // an ack wakes us
		}
		wait := p.wait(now, first, last, lastSent, echo)
		c.h.mu.Lock()
		syncing, since := c.h.term.Modes().Sync, c.h.syncSince
		c.h.mu.Unlock()
		if syncing && now.Sub(since) < syncLimit {
			wait = max(wait, since.Add(syncLimit).Sub(now))
		}
		if wait > 0 {
			if timer != nil {
				timer.Stop()
			}
			timer = time.NewTimer(wait)
			timeout = timer.C
			continue
		}
		if timer != nil {
			timer.Stop()
			timer, timeout = nil, nil
		}
		dirty = false
		if f := c.frame(); f != nil {
			sent := c.h.clock()
			if WriteMessage(c.rw, KindFrame, f) != nil {
				return
			}
			if !echo {
				lastSent = sent
			}
			seenInputSeq = inSeq
			if len(unacked) == 0 {
				unackedSeq = c.seq
			}
			unacked = append(unacked, unackedFrame{bytes: len(f), sent: sent})
			unackedBytes += len(f)
		}
	}
}

var closed = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// imageSend is an image going out to a client.
type imageSend struct {
	key  uint32
	data []byte
	off  int
	sent bool
}

func (c *client) image(key uint32) *imageSend {
	c.h.mu.Lock()
	defer c.h.mu.Unlock()
	img, _ := c.h.term.Image(key)
	return &imageSend{key: key, data: img.PNG}
}

// next is the message with the image's next piece.
func (s *imageSend) next() []byte {
	end := min(s.off+imageChunk, len(s.data))
	b := uvarints(uint64(s.key), uint64(len(s.data)), uint64(s.off))
	b = append(b, s.data[s.off:end]...)
	s.off, s.sent = end, true
	return b
}

func (s *imageSend) done() bool { return s.sent && s.off >= len(s.data) }

// frame builds the next frame, or nil when nothing changed.
func (c *client) frame() []byte {
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.stolen {
		return nil
	}
	t := h.term
	needSession := !c.tokenSent && c.token != 0
	if c.ready && !needSession && c.version == t.Version() && len(c.events) == 0 {
		return nil
	}
	c.version = t.Version()
	// A reset goes first: it drops the styles the client knew.
	var head, defs, body []byte
	cols, rows := t.Size()
	first, next := t.History()
	if !c.ready {
		c.ready = true
		head = append(head, OpReset)
		head = append(head, uvarints(uint64(cols), uint64(rows), boolv(t.Alt()), first, next)...)
		c.cols, c.rows, c.alt, c.histFirst, c.histNext = cols, rows, t.Alt(), first, next
		c.grid = nil
		c.styles, c.links, c.places = nil, nil, nil
		c.cx, c.cy, c.cursorFlags, c.shape = -1, -1, -1, -1
		c.histCut = false
	}
	if needSession {
		c.tokenSent = true
		head = append(head, OpSession)
		head = binary.AppendUvarint(head, c.token)
	}
	if c.histCut {
		body = append(body, OpHistCut)
		body = binary.AppendUvarint(body, c.histNext)
		c.histCut = false
	}
	if next > c.histNext {
		body = c.scroll(body, &defs, next-c.histNext)
		c.histNext = next
	}
	if cols != c.cols || rows != c.rows {
		body = append(body, OpResize)
		body = append(body, uvarints(uint64(cols), uint64(rows))...)
		c.cols, c.rows, c.grid = cols, rows, nil
	}
	if t.Alt() != c.alt {
		body = append(body, OpAlt, byte(boolv(t.Alt())))
		c.alt, c.grid = t.Alt(), nil
	}
	if first > c.histFirst {
		body = append(body, OpHistFirst)
		body = binary.AppendUvarint(body, first)
		c.histFirst = first
	}
	body = c.rowsDiff(body, &defs)
	x, y := t.Cursor()
	m := t.Modes()
	flags := 0
	if m.CursorHidden {
		flags |= 1
	}
	if m.CursorBlink {
		flags |= 2
	}
	if x != c.cx || y != c.cy || flags != c.cursorFlags || m.CursorShape != c.shape {
		body = append(body, OpCursor)
		body = append(body, uvarints(uint64(x), uint64(y), uint64(flags), uint64(m.CursorShape))...)
		c.cx, c.cy, c.cursorFlags, c.shape = x, y, flags, m.CursorShape
	}
	modes := modeFields(m)
	if !equalUints(modes, c.modes) {
		body = append(body, OpModes)
		body = append(body, uvarints(modes...)...)
		c.modes = modes
	}
	if t.Title() != c.title {
		body = append(body, OpTitle)
		body = appendString(body, t.Title())
		c.title = t.Title()
	}
	if len(c.places) > maxClientPlaces {
		var gone []uint64
		for key := range c.places {
			if _, ok := t.Placement(key); !ok {
				delete(c.places, key)
				gone = append(gone, uint64(key))
			}
		}
		body = append(body, OpUnplace)
		body = binary.AppendUvarint(body, uint64(len(gone)))
		body = append(body, uvarints(gone...)...)
	}
	if t.Bells() != c.bells {
		body = append(body, OpBell)
		c.bells = t.Bells()
	}
	for _, e := range c.events {
		switch e.Kind {
		case screen.EventClipboard:
			body = append(body, OpClipboard)
		case screen.EventOpen:
			body = append(body, OpOpen)
		default:
			continue
		}
		body = appendString(body, e.Text)
	}
	c.events, c.eventBytes = nil, 0
	if len(head)+len(body) == 0 {
		return nil
	}
	c.seq++
	f := binary.AppendUvarint(nil, c.seq)
	f = append(f, head...)
	f = append(f, defs...)
	return append(f, body...)
}

// scroll tells the client that n rows left its screen for the history.
func (c *client) scroll(body []byte, defs *[]byte, n uint64) []byte {
	t := c.h.term
	// A client showing the alternate screen has none of these rows.
	known := min(n, uint64(len(c.grid)))
	if c.alt {
		known = 0
	}
	var changed []byte
	m := 0
	for i := uint64(0); i < known; i++ {
		line, ok := t.HistLine(c.histNext + i)
		if !ok {
			continue
		}
		if !slices.Equal(line.Img, c.grid[i].Img) {
			body = c.histImg(body, defs, c.histNext+i, line.Img)
		}
		if line.Cont == c.grid[i].Cont && bytes.Equal(screen.TrimRow(line.Data), screen.AppendRow(nil, c.grid[i].C, true)) {
			continue
		}
		m++
		changed = binary.AppendUvarint(changed, i)
		changed = append(changed, byte(boolv(line.Cont)))
		changed = appendBytes(changed, line.Data)
		c.needRow(defs, line.Data)
	}
	body = append(body, OpScroll)
	body = binary.AppendUvarint(body, n)
	body = binary.AppendUvarint(body, uint64(m))
	body = append(body, changed...)
	// The client's rows moved up; blank rows came in at the bottom.
	if c.grid != nil && !c.alt {
		k := int(known)
		copy(c.grid, c.grid[k:])
		for i := len(c.grid) - k; i < len(c.grid); i++ {
			c.grid[i] = screen.Row{C: blank(c.cols)}
		}
	}
	return body
}

func blank(n int) []screen.Cell {
	cs := make([]screen.Cell, n)
	for i := range cs {
		cs[i].W = 1
	}
	return cs
}

// rowsDiff sends the rows that differ from what the client has: whole
// rows, or the changed parts of them when those are small, and the images
// over them.
func (c *client) rowsDiff(body []byte, defs *[]byte) []byte {
	t := c.h.term
	full := c.grid == nil
	if full {
		c.grid = make([]screen.Row, c.rows)
	} else if len(c.grid) == c.rows {
		body = c.moveRows(body)
	}
	for y := 0; y < c.rows; y++ {
		cur := t.Row(y)
		body = c.cellsDiff(body, defs, y, cur, full)
		if prev := &c.grid[y]; !slices.Equal(prev.Img, cur.Img) {
			c.needPlaces(defs, cur.Img)
			body = append(body, OpImgRow)
			body = binary.AppendUvarint(body, uint64(y))
			body = appendFrags(body, cur.Img)
			prev.Img = slices.Clone(cur.Img)
		}
	}
	return body
}

// moveRows detects contiguous row shifts between c.grid and the current screen
// (alt-screen scrolling, CSI scroll regions, reverse index, split panes) and
// emits OpMoveRows before cellsDiff.
func (c *client) moveRows(body []byte) []byte {
	const (
		maxMoves  = 8
		maxShifts = 16
		maxBucket = 16
	)
	rows := c.rows
	if rows < 3 {
		return body
	}
	t := c.h.term
	cur := make([]*screen.Row, rows)
	same := make([]bool, rows)
	diffNonBlank := 0
	for y := range rows {
		cur[y] = t.Row(y)
		if rowEqual(&c.grid[y], cur[y]) {
			same[y] = true
		} else if !isBlankRow(cur[y]) {
			diffNonBlank++
		}
	}
	if diffNonBlank < 2 {
		return body
	}
	curBlank := make([]bool, rows)
	curExactBlank := make([]bool, rows)
	curHash := make([]uint64, rows)
	for y := range rows {
		curBlank[y] = isBlankRow(cur[y])
		curExactBlank[y] = isExactBlankRow(cur[y])
		curHash[y] = hashRow(cur[y])
	}
	prevHash := make([]uint64, rows)
	prevBlank := make([]bool, rows)
	for y := range rows {
		prevHash[y] = hashRow(&c.grid[y])
		prevBlank[y] = isBlankRow(&c.grid[y])
	}
	blankHash := hashRow(&screen.Row{C: blank(c.cols)})
	votes := make([]int, 2*rows)
	type shiftCand struct {
		d, votes int
	}
	type moveCand struct {
		src, dst, count int
		nonBlank, gain  int
		d               int
	}
	absInt := func(x int) int {
		if x < 0 {
			return -x
		}
		return x
	}
	for range maxMoves {
		byHash := make(map[uint64][]int, rows)
		for s := range rows {
			if !prevBlank[s] {
				byHash[prevHash[s]] = append(byHash[prevHash[s]], s)
			}
		}
		clear(votes)
		for y := range rows {
			if same[y] || curBlank[y] {
				continue
			}
			bucket := byHash[curHash[y]]
			if len(bucket) == 0 {
				continue
			}
			lo, hi := 0, len(bucket)
			if len(bucket) > maxBucket {
				pos, _ := slices.BinarySearch(bucket, y)
				lo = max(0, pos-maxBucket/2)
				hi = min(len(bucket), pos+maxBucket/2)
			}
			for _, s := range bucket[lo:hi] {
				if s != y {
					votes[s-y+rows]++
				}
			}
		}
		var shifts []shiftCand
		for idx, v := range votes {
			if v >= 2 {
				shifts = append(shifts, shiftCand{d: idx - rows, votes: v})
			}
		}
		if len(shifts) == 0 {
			break
		}
		slices.SortFunc(shifts, func(a, b shiftCand) int {
			if a.votes != b.votes {
				return b.votes - a.votes
			}
			if da, db := absInt(a.d), absInt(b.d); da != db {
				return da - db
			}
			return a.d - b.d
		})
		if len(shifts) > maxShifts {
			shifts = shifts[:maxShifts]
		}
		var best moveCand
		for _, sc := range shifts {
			d := sc.d
			yLo := max(0, -d)
			yHi := min(rows, rows-d)
			for y := yLo; y < yHi; {
				if prevHash[y+d] != curHash[y] || !rowEqual(&c.grid[y+d], cur[y]) {
					y++
					continue
				}
				rStart := y
				y++
				for y < yHi && prevHash[y+d] == curHash[y] && rowEqual(&c.grid[y+d], cur[y]) {
					y++
				}
				rEnd := y
				// Trim ends so already-matching rows are not moved or vacated.
				for rStart < rEnd {
					for rStart < rEnd && same[rStart] {
						rStart++
					}
					for rStart < rEnd && same[rEnd-1] {
						rEnd--
					}
					if rStart >= rEnd {
						break
					}
					src := rStart + d
					count := rEnd - rStart
					trimmed := false
					if d > 0 {
						for v := max(src, rEnd); v < src+count; v++ {
							if same[v] && !curExactBlank[v] {
								rEnd = v - d
								trimmed = true
								break
							}
						}
					} else {
						for v := min(src+count, rStart) - 1; v >= src; v-- {
							if same[v] && !curExactBlank[v] {
								rStart = v - d + 1
								trimmed = true
								break
							}
						}
					}
					if !trimmed {
						break
					}
				}
				count := rEnd - rStart
				if count < 2 {
					continue
				}
				nonBlank, gain := 0, 0
				for k := rStart; k < rEnd; k++ {
					if !same[k] {
						gain++
						if !curBlank[k] {
							nonBlank++
						}
					}
				}
				if nonBlank < 2 {
					continue
				}
				src := rStart + d
				if d > 0 {
					for v := max(src, rEnd); v < src+count; v++ {
						if !same[v] && curExactBlank[v] {
							gain++
						}
					}
				} else {
					for v := src; v < min(src+count, rStart); v++ {
						if !same[v] && curExactBlank[v] {
							gain++
						}
					}
				}
				if nonBlank > best.nonBlank ||
					(nonBlank == best.nonBlank && gain > best.gain) ||
					(nonBlank == best.nonBlank && gain == best.gain && count > best.count) ||
					(nonBlank == best.nonBlank && gain == best.gain && count == best.count && absInt(d) < absInt(best.d)) {
					best = moveCand{src: src, dst: rStart, count: count, nonBlank: nonBlank, gain: gain, d: d}
				}
			}
		}
		if best.count == 0 {
			break
		}
		body = append(body, OpMoveRows)
		body = append(body, uvarints(uint64(best.src), uint64(best.dst), uint64(best.count))...)
		applyMoveRows(c.grid, c.cols, best.src, best.dst, best.count)
		copy(prevHash[best.dst:best.dst+best.count], prevHash[best.src:best.src+best.count])
		copy(prevBlank[best.dst:best.dst+best.count], prevBlank[best.src:best.src+best.count])
		for y := best.dst; y < best.dst+best.count; y++ {
			same[y] = true
		}
		var vacStart, vacEnd int
		if best.dst < best.src {
			vacStart, vacEnd = max(best.src, best.dst+best.count), best.src+best.count
		} else {
			vacStart, vacEnd = best.src, min(best.src+best.count, best.dst)
		}
		for v := vacStart; v < vacEnd; v++ {
			prevHash[v] = blankHash
			prevBlank[v] = true
			same[v] = curExactBlank[v]
		}
		diffNonBlank = 0
		for y := range rows {
			if !same[y] && !curBlank[y] {
				diffNonBlank++
			}
		}
		if diffNonBlank < 2 {
			break
		}
	}
	return body
}

// applyMoveRows moves count rows from src to dst in grid, setting every vacated
// row to a fresh blank slice so no two rows ever alias the same backing array.
func applyMoveRows(grid []screen.Row, cols, src, dst, count int) {
	copy(grid[dst:dst+count], grid[src:src+count])
	if dst < src {
		for y := max(src, dst+count); y < src+count; y++ {
			grid[y] = screen.Row{C: blank(cols)}
		}
	} else {
		for y := src; y < min(src+count, dst); y++ {
			grid[y] = screen.Row{C: blank(cols)}
		}
	}
}

func rowEqual(a, b *screen.Row) bool {
	return a.Cont == b.Cont && slices.Equal(a.Img, b.Img) && slices.Equal(a.C, b.C)
}

func isBlankRow(r *screen.Row) bool {
	if r.Cont || len(r.Img) > 0 {
		return false
	}
	for _, c := range r.C {
		if (c.R != 0 && c.R != ' ') || c.Comb != "" || c.S != 0 || c.W != 1 {
			return false
		}
	}
	return true
}

func isExactBlankRow(r *screen.Row) bool {
	if r.Cont || len(r.Img) > 0 {
		return false
	}
	for _, c := range r.C {
		if c != (screen.Cell{W: 1}) {
			return false
		}
	}
	return true
}

func hashRow(r *screen.Row) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	mix := func(v uint64) {
		h ^= v
		h *= prime64
	}
	if r.Cont {
		mix(1)
	}
	mix(uint64(len(r.C)))
	for _, c := range r.C {
		mix(uint64(c.R) | uint64(c.W)<<32 | uint64(c.S)<<40)
		if c.Comb != "" {
			for i := 0; i < len(c.Comb); i++ {
				mix(uint64(c.Comb[i]))
			}
			mix(0xff)
		}
	}
	mix(uint64(len(r.Img)))
	for _, f := range r.Img {
		mix(uint64(f.P)<<32 | uint64(uint32(f.Y)))
	}
	return h
}

// cellsDiff sends row y's cells where they differ (OpRow also drops the
// client's images over the row).
func (c *client) cellsDiff(body []byte, defs *[]byte, y int, cur *screen.Row, full bool) []byte {
	prev := &c.grid[y]
	if full || prev.Cont != cur.Cont || len(prev.C) != len(cur.C) {
		return c.row(body, defs, y, cur)
	}
	var parts [][2]int
	total := 0
	for i := 0; i < len(cur.C); {
		if cur.C[i] == prev.C[i] {
			i++
			continue
		}
		a, b := i, i
		for j := i + 1; j < len(cur.C) && j <= b+6; j++ {
			if cur.C[j] != prev.C[j] {
				b = j
			}
		}
		for a > 0 && (cur.C[a].W == 0 || prev.C[a].W == 0) {
			a--
		}
		if b+1 < len(cur.C) && (cur.C[b].W == 2 || prev.C[b].W == 2) {
			b++
		}
		parts = append(parts, [2]int{a, b})
		total += b - a + 1
		i = b + 1
	}
	if len(parts) == 0 {
		return body
	}
	if total > len(cur.C)/2 {
		return c.row(body, defs, y, cur)
	}
	for _, p := range parts {
		cells := cur.C[p[0] : p[1]+1]
		c.needCells(defs, cells)
		body = append(body, OpPatch)
		body = append(body, uvarints(uint64(y), uint64(p[0]))...)
		body = appendBytes(body, screen.AppendRow(nil, cells, false))
	}
	copy(prev.C, cur.C)
	return body
}

// histImg tells the client the images over history line id.
func (c *client) histImg(body []byte, defs *[]byte, id uint64, fs []screen.Frag) []byte {
	c.needPlaces(defs, fs)
	body = append(body, OpHistImg)
	body = binary.AppendUvarint(body, id)
	return appendFrags(body, fs)
}

func appendFrags(b []byte, fs []screen.Frag) []byte {
	b = binary.AppendUvarint(b, uint64(len(fs)))
	for _, f := range fs {
		b = append(b, uvarints(uint64(f.P), uint64(f.Y))...)
	}
	return b
}

// needPlaces defines the placements of fs for the client once (an
// evicted one is left out: the client draws nothing for it).
func (c *client) needPlaces(defs *[]byte, fs []screen.Frag) {
	for _, f := range fs {
		if c.places[f.P] {
			continue
		}
		p, ok := c.h.term.Placement(f.P)
		if !ok {
			continue
		}
		if c.places == nil {
			c.places = map[uint32]bool{}
		}
		c.places[f.P] = true
		*defs = append(*defs, OpPlace)
		*defs = append(*defs, uvarints(uint64(f.P), uint64(p.Image), uint64(p.ImageW), uint64(p.ImageH), uint64(p.X),
			uint64(p.OffX), uint64(p.OffY), uint64(p.W), uint64(p.H), uint64(p.SrcX), uint64(p.SrcY), uint64(p.SrcW), uint64(p.SrcH),
			uint64(uint32(p.Z<<1)^uint32(p.Z>>31)))...)
	}
}

func (c *client) row(body []byte, defs *[]byte, y int, r *screen.Row) []byte {
	c.needCells(defs, r.C)
	body = append(body, OpRow)
	body = append(body, uvarints(uint64(y), boolv(r.Cont))...)
	body = appendBytes(body, screen.AppendRow(nil, r.C, true))
	c.grid[y] = screen.Row{C: append([]screen.Cell(nil), r.C...), Cont: r.Cont}
	return body
}

func (c *client) needCells(defs *[]byte, cs []screen.Cell) {
	last := -1
	for _, cell := range cs {
		if int(cell.S) != last {
			c.needStyle(defs, cell.S)
			last = int(cell.S)
		}
	}
}

func (c *client) needRow(defs *[]byte, data []byte) {
	runs, _ := screen.DecodeRow(data)
	for _, r := range runs {
		c.needStyle(defs, r.Style)
	}
}

// needStyle defines style id (and its link) for the client once.
func (c *client) needStyle(defs *[]byte, id uint16) {
	if id == 0 {
		return
	}
	for len(c.styles) <= int(id) {
		c.styles = append(c.styles, false)
	}
	if c.styles[id] {
		return
	}
	c.styles[id] = true
	s := c.h.term.Style(id)
	// An evicted link is sent as none (its id is never reused).
	if s.Link != 0 && c.h.term.Link(s.Link) == "" {
		s.Link = 0
	}
	if s.Link != 0 && !c.links[s.Link] {
		if c.links == nil {
			c.links = map[uint32]bool{}
		}
		c.links[s.Link] = true
		*defs = append(*defs, OpLink)
		*defs = binary.AppendUvarint(*defs, uint64(s.Link))
		*defs = appendString(*defs, c.h.term.Link(s.Link))
	}
	*defs = append(*defs, OpStyle)
	*defs = append(*defs, uvarints(uint64(id), uint64(s.FG), uint64(s.BG), uint64(s.UL), uint64(s.Flags), uint64(s.Underline), uint64(s.Link))...)
}

// page returns up to count history lines older than the id before.
func (c *client) page(before, count uint64) []byte {
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	if c.stolen {
		return nil
	}
	first, next := h.term.History()
	end := min(before, next)
	start := max(first, end-min(end, min(count, maxPage)))
	if start > end {
		start = end
	}
	var defs, body []byte
	body = append(body, OpLines)
	body = append(body, uvarints(start, end-start)...)
	var imgs []byte
	for id := start; id < end; id++ {
		line, _ := h.term.HistLine(id)
		c.needRow(&defs, line.Data)
		if len(line.Img) > 0 {
			imgs = c.histImg(imgs, &defs, id, line.Img)
		}
		body = append(body, byte(boolv(line.Cont)))
		body = appendBytes(body, line.Data)
	}
	// Pages are unacked; styles/links/places defined here are only confirmed
	// once a strictly newer frame is acked (FIFO delivery).
	if len(defs) > 0 {
		c.defSafeSeq = c.seq + 1
	}
	return append(append(defs, imgs...), body...)
}

func modeFields(m screen.Modes) []uint64 {
	var flags uint64
	for i, on := range []bool{m.AppCursor, m.AppKeypad, m.BracketedPaste, m.Focus, m.ColorScheme, m.NoAltScroll} {
		if on {
			flags |= 1 << i
		}
	}
	return []uint64{flags, uint64(m.Mouse), uint64(m.MouseEncoding)}
}

func equalUints(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func boolv(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}
