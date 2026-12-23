package screen

import (
	"bytes"
	"encoding/gob"
)

// State and FromState carry a Term's whole state, the parser's included, so
// that a terminal recording can start a new part where the last one ended
// (internal/hostterm) and cmd/term-replay can go on from there. Only the
// newest stateHist history lines are kept: a part is for what comes next.
// Images and placements are left out: the rows keep their fragments, which
// then show nothing (ids go on from where they were).

const stateHist = 2000

type gridState struct {
	Rows     []*Row
	X, Y     int
	WrapNext bool
	Top, Bot int
	Saved    *cursorState
}

type cursorState struct {
	X, Y     int
	WrapNext bool
	Pen      Style
	Origin   bool
	G        [2]bool
	GL       int
}

type undoState struct {
	Cols, Rows      int
	Version         uint64
	Main, Alt       gridState
	AltActive       bool
	MainTop, AltTop int
	Hist            uint64
}

type parserState struct {
	State  int
	Params []int32
	Sub    []bool
	Cur    int32
	Has    bool
	Colon  bool
	Priv   byte
	Inter  []byte
	OSC    []byte
	APC    []byte
	APCBig bool
	UTF8   [4]byte
	Un     int
	Need   int
}

type termState struct {
	Cols, Rows                 int
	Main, Alt                  gridState
	AltActive                  bool
	Pen                        Style
	PenID                      uint16
	PenOK                      bool
	G                          [2]bool
	GL                         int
	Autowrap, Origin, Insert   bool
	Modes                      Modes
	Tabs                       []bool
	Styles                     []Style
	Links                      map[uint32]string
	LinkUsed                   map[uint32]uint64
	LastLink                   uint32
	LastImage, LastPlace       uint32
	LinkBytes                  int
	LinkUse                    uint64
	Hist                       []HistLine
	HistFirst                  uint64
	HistBytes                  int
	MaxHistLines, MaxHistBytes int
	Title, Dir                 string
	Status, Ended              Status
	Topic                      string
	Children                   []child
	Ends                       uint64
	Bells                      int
	Version                    uint64
	Undo                       *undoState
	FG, BG, CursorColor        uint32
	Palette                    [16]uint32
	Parser                     parserState
}

func cursorOut(c *cursor) *cursorState {
	if c == nil {
		return nil
	}
	return &cursorState{c.x, c.y, c.wrapNext, c.pen, c.origin, c.g, c.gl}
}

func cursorIn(c *cursorState) *cursor {
	if c == nil {
		return nil
	}
	return &cursor{c.X, c.Y, c.WrapNext, c.Pen, c.Origin, c.G, c.GL}
}

func gridOut(g grid) gridState {
	return gridState{g.rows, g.x, g.y, g.wrapNext, g.top, g.bot, cursorOut(g.saved)}
}

func gridIn(g gridState) grid {
	return grid{g.Rows, g.X, g.Y, g.WrapNext, g.Top, g.Bot, cursorIn(g.Saved)}
}

// State encodes the terminal's state.
func (t *Term) State() ([]byte, error) {
	s := termState{Cols: t.cols, Rows: t.rows, Main: gridOut(t.main), Alt: gridOut(t.alt), AltActive: t.altActive,
		Pen: t.pen, PenID: t.penID, PenOK: t.penOK, G: t.g, GL: t.gl, Autowrap: t.autowrap, Origin: t.origin, Insert: t.insert,
		Modes: t.modes, Tabs: t.tabs, Styles: t.styles, Links: map[uint32]string{}, LinkUsed: map[uint32]uint64{},
		LastLink: t.lastLink, LastImage: t.lastImage, LastPlace: t.lastPlace, LinkBytes: t.linkBytes, LinkUse: t.linkUse, HistFirst: t.histFirst,
		MaxHistLines: t.MaxHistLines, MaxHistBytes: t.MaxHistBytes, Title: t.title, Dir: t.dir, Status: t.status, Topic: t.topic, Children: t.children, Ended: t.ended, Ends: t.ends, Bells: t.bells, Version: t.version,
		FG: t.FG, BG: t.BG, CursorColor: t.CursorColor, Palette: t.Palette,
		Parser: parserState{t.p.state, t.p.params, t.p.sub, t.p.cur, t.p.has, t.p.colon, t.p.priv, t.p.inter, t.p.osc, t.p.apc, t.p.apcBig, t.p.utf8, t.p.un, t.p.need}}
	for id, l := range t.links {
		s.Links[id], s.LinkUsed[id] = l.url, l.used
	}
	hist := t.hist
	if drop := len(hist) - stateHist; drop > 0 {
		hist, s.HistFirst = hist[drop:], t.histFirst+uint64(drop)
	}
	s.Hist = hist
	for _, h := range hist {
		s.HistBytes += len(h.Data)
	}
	if u := t.undo; u != nil {
		s.Undo = &undoState{u.cols, u.rows, u.version, gridOut(u.main), gridOut(u.alt), u.altActive, u.mainTop, u.altTop, u.hist}
	}
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(s); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// FromState makes a terminal from State's encoding. Reply is unset.
func FromState(data []byte) (*Term, error) {
	var s termState
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&s); err != nil {
		return nil, err
	}
	t := &Term{cols: s.Cols, rows: s.Rows, main: gridIn(s.Main), alt: gridIn(s.Alt), altActive: s.AltActive,
		pen: s.Pen, penID: s.PenID, penOK: s.PenOK, g: s.G, gl: s.GL, autowrap: s.Autowrap, origin: s.Origin, insert: s.Insert,
		modes: s.Modes, tabs: s.Tabs, styles: s.Styles, styleIDs: map[Style]uint16{}, links: map[uint32]link{}, linkIDs: map[string]uint32{},
		lastLink: s.LastLink, lastImage: s.LastImage, lastPlace: s.LastPlace, linkBytes: s.LinkBytes, linkUse: s.LinkUse, hist: s.Hist, histFirst: s.HistFirst, histBytes: s.HistBytes,
		MaxHistLines: s.MaxHistLines, MaxHistBytes: s.MaxHistBytes, title: s.Title, dir: s.Dir, status: s.Status, topic: s.Topic, children: s.Children, ended: s.Ended, ends: s.Ends, bells: s.Bells, version: s.Version,
		FG: s.FG, BG: s.BG, CursorColor: s.CursorColor, Palette: s.Palette,
		p:      parser{s.Parser.State, s.Parser.Params, s.Parser.Sub, s.Parser.Cur, s.Parser.Has, s.Parser.Colon, s.Parser.Priv, s.Parser.Inter, s.Parser.OSC, s.Parser.APC, s.Parser.APCBig, s.Parser.UTF8, s.Parser.Un, s.Parser.Need},
		images: map[uint32]*storedImage{}, imageKeys: map[uint32]uint32{}, places: map[uint32]*storedPlacement{}}
	if len(t.styles) == 0 {
		t.styles = []Style{{}}
	}
	for i, st := range t.styles {
		if _, ok := t.styleIDs[st]; !ok {
			t.styleIDs[st] = uint16(i)
		}
	}
	for id, url := range s.Links {
		t.links[id] = link{url: url, used: s.LinkUsed[id]}
		t.linkIDs[url] = id
	}
	if u := s.Undo; u != nil {
		t.undo = &resizeUndo{cols: u.Cols, rows: u.Rows, version: u.Version, main: gridIn(u.Main), alt: gridIn(u.Alt), altActive: u.AltActive, mainTop: u.MainTop, altTop: u.AltTop, hist: u.Hist}
	}
	return t, nil
}
