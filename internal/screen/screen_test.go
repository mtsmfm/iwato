package screen

import (
	"encoding/base64"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// rowText is row y as text (erased cells as spaces, right halves left out).
func rowText(t *Term, y int) string {
	return strings.TrimRight(Text(AppendRow(nil, t.Row(y).C, false)), " ")
}

func histText(t *Term) []string {
	first, next := t.History()
	var out []string
	for id := first; id < next; id++ {
		l, _ := t.HistLine(id)
		s := Text(l.Data)
		if l.Cont {
			s = "+" + s
		}
		out = append(out, s)
	}
	return out
}

func TestPrintWrapAndHistory(t *testing.T) {
	tm := New(5, 2)
	tm.Write([]byte("abcdefg\r\nxy\r\nz"))
	// "abcde" wrapped to "fg", then two line feeds: the first two rows left.
	if got := histText(tm); fmt.Sprint(got) != "[abcde +fg]" {
		t.Fatalf("history %q", got)
	}
	if rowText(tm, 0) != "xy" || rowText(tm, 1) != "z" {
		t.Fatalf("screen %q %q", rowText(tm, 0), rowText(tm, 1))
	}
	first, next := tm.History()
	if first != 0 || next != 2 {
		t.Fatalf("ids %d %d", first, next)
	}
}

func TestWideAndStyles(t *testing.T) {
	tm := New(10, 1)
	tm.Write([]byte("a\x1b[31m日本\x1b[0mb"))
	runs, ok := DecodeRow(AppendRow(nil, tm.Row(0).C, true))
	if !ok || len(runs) != 3 {
		t.Fatalf("runs %+v", runs)
	}
	if runs[1].Width != 2 || runs[1].Text != "日本" || tm.Style(runs[1].Style).FG != PaletteColor|1 {
		t.Fatalf("wide run %+v", runs[1])
	}
	if runs[2].Text != "b" || runs[2].Style != 0 {
		t.Fatalf("last run %+v", runs[2])
	}
	x, _ := tm.Cursor()
	if x != 6 {
		t.Fatalf("cursor x %d", x)
	}
}

func TestCombining(t *testing.T) {
	tm := New(10, 1)
	tm.Write([]byte("éx"))
	runs, _ := DecodeRow(AppendRow(nil, tm.Row(0).C, true))
	if len(runs) != 2 || !runs[0].Single || runs[0].Text != "é" || runs[1].Text != "x" {
		t.Fatalf("runs %+v", runs)
	}
}

func TestReplies(t *testing.T) {
	tm := New(80, 24)
	var got []string
	tm.Reply = func(b []byte) { got = append(got, string(b)) }
	tm.Write([]byte("\x1b[5;7H\x1b[6n\x1b[c\x1b[>c\x1b[?2026$p\x1b[?2026h\x1b[?2026$p\x1b]11;?\x07\x1b[18t"))
	want := []string{"\x1b[5;7R", "\x1b[?1;2c", "\x1b[>0;276;0c", "\x1b[?2026;2$y", "\x1b[?2026;1$y", "\x1b]11;rgb:1111/1414/1919\x1b\\", "\x1b[8;24;80t"}
	if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
		t.Fatalf("replies %q", got)
	}
	if !tm.Modes().Sync {
		t.Fatal("sync mode not set")
	}
}

func TestEvents(t *testing.T) {
	tm := New(10, 2)
	tm.Write([]byte("\x1b]52;c;aGk=\x07\x1b]52;c;?\x07\x1b]6464;open;https://example.com/\x1b\\\x1b]0;title\x07"))
	ev := tm.TakeEvents()
	if len(ev) != 2 || ev[0] != (Event{EventClipboard, "hi"}) || ev[1] != (Event{EventOpen, "https://example.com/"}) {
		t.Fatalf("events %+v", ev)
	}
	if tm.Title() != "title" {
		t.Fatalf("title %q", tm.Title())
	}
	tm.Write([]byte("\x1b]7;file://host/home/dev/my%20work\x07\x1b]7;http://x/y\x07"))
	if tm.Dir() != "/home/dev/my work" {
		t.Fatalf("OSC 7: %q", tm.Dir())
	}
}

func TestLink(t *testing.T) {
	tm := New(20, 1)
	tm.Write([]byte("\x1b]8;;https://a.example/\x1b\\link\x1b]8;;\x1b\\ x"))
	runs, _ := DecodeRow(AppendRow(nil, tm.Row(0).C, true))
	if len(runs) != 2 || tm.Link(tm.Style(runs[0].Style).Link) != "https://a.example/" || runs[1].Style != 0 {
		t.Fatalf("runs %+v", runs)
	}
}

func TestResizeRows(t *testing.T) {
	tm := New(10, 5)
	tm.Write([]byte("1\r\n2\r\n3"))
	// Blank rows below the cursor go first: no history.
	tm.Resize(10, 3)
	if first, next := tm.History(); next-first != 0 || rowText(tm, 2) != "3" {
		t.Fatalf("history %v screen %q", histText(tm), rowText(tm, 2))
	}
	// Then the top rows move to the history.
	tm.Resize(10, 2)
	if fmt.Sprint(histText(tm)) != "[1]" || rowText(tm, 0) != "2" {
		t.Fatalf("history %v screen %q", histText(tm), rowText(tm, 0))
	}
	// Growing adds blank rows at the bottom.
	tm.Resize(4, 4)
	if _, y := tm.Cursor(); y != 1 || rowText(tm, 3) != "" {
		t.Fatalf("cursor row %d", y)
	}
}

func TestClearHistoryKeepsIDs(t *testing.T) {
	tm := New(5, 1)
	tm.Write([]byte("a\r\nb\r\nc"))
	tm.Write([]byte("\x1b[3J"))
	first, next := tm.History()
	if first != 2 || next != 2 {
		t.Fatalf("ids %d %d", first, next)
	}
	tm.Write([]byte("\r\nd"))
	if l, ok := tm.HistLine(2); !ok || Text(l.Data) != "c" {
		t.Fatalf("line 2 %q", l.Data)
	}
}

func TestScrollUpInRegionAtTopKeepsHistory(t *testing.T) {
	tm := New(5, 3)
	tm.Write([]byte("a\r\nb\r\nc\x1b[1;2r\x1b[S"))
	if fmt.Sprint(histText(tm)) != "[a]" {
		t.Fatalf("history %v", histText(tm))
	}
}

func TestHistoryBounds(t *testing.T) {
	tm := New(5, 1)
	tm.MaxHistLines = 3
	for i := 0; i < 10; i++ {
		tm.Write([]byte(fmt.Sprintf("%d\r\n", i)))
	}
	first, next := tm.History()
	if first != 7 || next != 10 || fmt.Sprint(histText(tm)) != "[7 8 9]" {
		t.Fatalf("ids %d %d %v", first, next, histText(tm))
	}
}

func TestLinkTableBounded(t *testing.T) {
	tm := New(20, 2)
	tm.Write([]byte("\x1b]8;;https://kept.example/\x1b\\kept\x1b]8;;\x1b\\\r\n"))
	kept := tm.Style(tm.Row(0).C[0].S).Link
	// Links no cell uses: evicted as the table fills, whatever their number.
	long := strings.Repeat("x", 8000)
	for i := range 5000 {
		fmt.Fprintf(tm, "\x1b]8;;https://e.example/%d/%s\x1b\\\x1b]8;;\x1b\\", i, long)
	}
	if tm.LinkBytes() > maxLinkBytes || tm.Links() > maxLinks {
		t.Fatalf("%d links, %d bytes", tm.Links(), tm.LinkBytes())
	}
	if got := tm.Link(kept); got != "https://kept.example/" {
		t.Fatalf("link on screen became %q", got)
	}
	// An evicted id names no URL; the same URL again gets a new id.
	tm.Write([]byte("\x1b]8;;https://e.example/0/" + long + "\x1b\\a"))
	if id := tm.Style(tm.Row(1).C[0].S).Link; id <= kept+1 || tm.Link(kept+1) != "" {
		t.Fatalf("id %d, old id's URL %q", id, tm.Link(kept+1))
	}
}

func TestBellsAndNotifications(t *testing.T) {
	for _, c := range []struct {
		in     string
		bells  int
		notify []string
	}{
		{"done\a", 1, nil},
		{"\x1b]0;title\a\x1bP1$r\a", 0, nil},
		{"\x1b]9;Build finished\a", 0, []string{"Build finished"}},
		{"\x1b]9;4;1;50\x1b\\", 0, nil},
		{"\x1b]777;notify;Claude Code;Task done\x1b\\", 0, []string{"Claude Code\nTask done"}},
		{"\x1b]777;other;x\a", 0, nil},
		{"\x1b]99;i=1:d=0;Title\x1b\\\x1b]99;i=1:p=body;Body\x1b\\", 0, []string{"Body"}},
		{"\x1b]99;e=1;" + "aGk=" + "\x1b\\\x1b]99;p=?;\x1b\\", 0, []string{"hi"}},
		{"\x1b]9;" + strings.Repeat("é", 3000) + "\a", 0, []string{strings.Repeat("é", 2048)}},
	} {
		tm := New(20, 2)
		tm.Write([]byte(c.in))
		var got []string
		for _, e := range tm.TakeEvents() {
			if e.Kind == EventNotify {
				got = append(got, e.Text)
			}
		}
		if tm.Bells() != c.bells || fmt.Sprint(got) != fmt.Sprint(c.notify) {
			t.Errorf("%q: bells %d, notifications %q", c.in, tm.Bells(), got)
		}
	}
}

// A shrink undone before any output leaves the screen as the program drew
// it: the program sees the same size and does not redraw.
func TestResizeBackRestores(t *testing.T) {
	tm := New(10, 4)
	tm.Write([]byte("1\r\n2\r\n3\r\n4\x1b[3;1H"))
	tm.Resize(10, 3)
	tm.Resize(10, 4)
	if rowText(tm, 0) != "1" || rowText(tm, 3) != "4" {
		t.Fatalf("screen %q %q", rowText(tm, 0), rowText(tm, 3))
	}
	if _, y := tm.Cursor(); y != 2 {
		t.Fatalf("cursor row %d", y)
	}
	// The row the shrink moved to the history is on the screen again, not
	// in both (a phone's keyboard opening and closing; Claude Code then
	// draws its last lines from the top, the history's last one too).
	if got := histText(tm); len(got) != 0 {
		t.Fatalf("history %q", got)
	}
	// Output in between stays, and the row the shrink took comes back
	// above it: the program, still drawing for 4 rows, wrote to its bottom
	// row (where the shrunk screen's cursor stopped).
	tm.Resize(10, 3)
	tm.Write([]byte("\x1b[H\x1b[3Bx"))
	tm.Resize(10, 4)
	if got := fmt.Sprint(rowText(tm, 0), rowText(tm, 1), rowText(tm, 2), rowText(tm, 3)); got != "123x" {
		t.Fatalf("screen %q", got)
	}
	if got := histText(tm); len(got) != 0 {
		t.Fatalf("history after output %q", got)
	}
	// Output that scrolled in between: the usual resize.
	tm.Resize(10, 3)
	tm.Write([]byte("\x1b[3;1H\n"))
	tm.Resize(10, 4)
	if rowText(tm, 3) != "" {
		t.Fatalf("bottom row %q", rowText(tm, 3))
	}
	// The alternate screen keeps the part with the cursor: its bottom row
	// goes, and comes back.
	tm = New(10, 3)
	tm.Write([]byte("\x1b[?1049ha\r\nb\r\nc\x1b[1;1H"))
	tm.Resize(10, 2)
	tm.Write([]byte("x"))
	tm.Resize(10, 3)
	if got := fmt.Sprint(rowText(tm, 0), rowText(tm, 1), rowText(tm, 2)); got != "xbc" {
		t.Fatalf("alternate screen %q", got)
	}
}

// Output that scrolled between a shrink and the resize back: what a program
// then draws again from the top leaves the history. Nothing else does.
func TestResizeBackRedrawn(t *testing.T) {
	lines := func(from, to int) string {
		var s []string
		for i := from; i <= to; i++ {
			s = append(s, fmt.Sprintf("\x1b[2K%d", i))
		}
		return strings.Join(s, "\r\n")
	}
	for _, c := range []struct {
		name          string
		writes        []string
		history, from int
	}{
		{"redrawn", []string{"\x1b[H" + lines(2, 7)}, 1, 2},
		{"redrawn in pieces", []string{"\r\n\x1b[H" + lines(2, 3), "\r\n" + lines(4, 7)}, 1, 2},
		{"a line the history lacks", []string{"\x1b[H" + lines(2, 3) + "\r\nx\r\n" + lines(4, 6)}, 1, 2},
		{"one line changed", []string{"\x1b[H" + lines(2, 2) + "\r\nx\r\n" + lines(4, 7)}, 4, 2},
		{"something written first", []string{"\x1b[6;1Hx\x1b[H" + lines(2, 7)}, 4, 2},
		{"other lines", []string{"\x1b[H" + lines(12, 17)}, 4, 12},
	} {
		tm := New(10, 6)
		tm.Write([]byte("\x1b[H" + lines(1, 6)))
		tm.Resize(10, 3)
		tm.Write([]byte("\x1b[H" + lines(4, 6) + "\r\n7"))
		tm.Resize(10, 6)
		for _, w := range c.writes {
			tm.Write([]byte(w))
		}
		if got := histText(tm); len(got) != c.history || rowText(tm, 0) != fmt.Sprint(c.from) || rowText(tm, 5) == "" {
			t.Errorf("%s: history %q, screen %q … %q", c.name, got, rowText(tm, 0), rowText(tm, 5))
		}
	}
}

// The resize back in steps, or with a reconnecting phone's row less and back
// in between, and output that repeats after the redraw.
func TestResizeBackRedrawnLater(t *testing.T) {
	shrunk := func() *Term {
		tm := New(10, 6)
		tm.Write([]byte("1\r\n2\r\n3\r\n4\r\n5\r\n6"))
		tm.Resize(10, 3)
		tm.Write([]byte("\r\n7"))
		return tm
	}
	redrawn := "\x1b[H\x1b[J2\r\n3\r\n4\r\n5\r\n6\r\n7"
	for name, rows := range map[string][]int{"in steps": {5, 6}, "reconnected": {6, 5, 6}} {
		tm := shrunk()
		for _, r := range rows {
			tm.Resize(10, r)
		}
		tm.Write([]byte(redrawn))
		if got := histText(tm); len(got) != 1 {
			t.Errorf("%s: history %q", name, got)
		}
	}
	// Another resize to more rows, once other output has scrolled.
	tm := shrunk()
	tm.Resize(10, 6)
	tm.Write([]byte(redrawn + strings.Repeat("\r\n", 6) + "$ ls\r\na\r\nb" + strings.Repeat("\r\n", 6)))
	before := len(histText(tm))
	tm.Resize(10, 8)
	tm.Write([]byte("\x1b[H\x1b[2J$ ls\r\na\r\nb"))
	if got := len(histText(tm)); got != before {
		t.Errorf("a later resize: %d history lines, want %d", got, before)
	}
	for name, first := range map[string]string{"a changed row": "\x1b[H\x1b[Jx\r\n", "a scroll region": "\x1b[1;6r\x1b[6;1H"} {
		tm := shrunk()
		tm.Resize(10, 6)
		tm.Write([]byte(first))
		for range 20 {
			tm.Write([]byte("a\r\nb\r\n"))
		}
		all := len(histText(tm))
		tm = shrunk()
		tm.Resize(10, 6)
		tm.redraw = nil
		tm.Write([]byte(first))
		for range 20 {
			tm.Write([]byte("a\r\nb\r\n"))
		}
		if want := len(histText(tm)); all != want {
			t.Errorf("%s: %d history lines, want %d", name, all, want)
		}
	}
}

// A phone's keyboard closing in two steps: each gives back as many rows as
// it adds, so what the program redraws is not in the history too.
func TestResizeBackInSteps(t *testing.T) {
	draw := func(tm *Term, from int) {
		tm.Write([]byte("\x1b[H"))
		for i := from; i <= 6; i++ {
			tm.Write([]byte(fmt.Sprintf("\x1b[2K%d", i)))
			if i < 6 {
				tm.Write([]byte("\r\n"))
			}
		}
	}
	for _, drawn := range []bool{false, true} {
		tm := New(10, 6)
		draw(tm, 1)
		for i, rows := range []int{2, 5, 6} {
			tm.Resize(10, rows)
			if drawn {
				draw(tm, 7-rows)
			}
			if got, want := len(histText(tm)), 6-rows; got != want {
				t.Fatalf("drawn %v, step %d: %d history lines, want %d", drawn, i, got, want)
			}
			if _, y := tm.Cursor(); rowText(tm, 0) != fmt.Sprint(7-rows) || rowText(tm, rows-1) != "6" || y != rows-1 {
				t.Fatalf("drawn %v, step %d: screen %q … %q, cursor row %d", drawn, i, rowText(tm, 0), rowText(tm, rows-1), y)
			}
		}
	}
	// Rows cleared with the history in between do not come back.
	for _, rows := range []int{5, 6} {
		tm := New(10, 6)
		draw(tm, 1)
		tm.Resize(10, 2)
		tm.Write([]byte("\x1b[H\x1b[2J\x1b[3J$"))
		tm.Resize(10, rows)
		if rowText(tm, 0) != "$" || rowText(tm, 1) != "" {
			t.Fatalf("cleared, then %d rows: %q, %q", rows, rowText(tm, 0), rowText(tm, 1))
		}
	}
	// The alternate screen's rows came off its bottom.
	tm := New(10, 4)
	tm.Write([]byte("\x1b[?1049ha\r\nb\r\nc\r\nd\x1b[1;1H"))
	tm.Resize(10, 1)
	tm.Write([]byte("x"))
	tm.Resize(10, 3)
	tm.Resize(10, 4)
	if got := fmt.Sprint(rowText(tm, 0), rowText(tm, 1), rowText(tm, 2), rowText(tm, 3)); got != "xbcd" {
		t.Fatalf("alternate screen %q", got)
	}
}

func TestEmojiWidths(t *testing.T) {
	for r, want := range map[rune]int{'⚡': 2, '⭐': 2, '✅': 2, '🔒': 2, '🀄': 2, '✳': 1, '⏺': 1, '✻': 1, '♥': 1, 0x1F1EF: 1, 'a': 1} {
		if got := Width(r); got != want {
			t.Errorf("%U: %d, want %d", r, got, want)
		}
	}
	// The page's copy (web/term.js, for the text an IME composes) is the same table.
	b, err := os.ReadFile("../../web/term.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const emojiPresentation = \[([^\]]*)\]`).FindSubmatch(b)
	var want []string
	for _, r := range emojiPresentation {
		want = append(want, fmt.Sprintf("0x%x,0x%x", r.lo, r.hi))
	}
	if m == nil || string(m[1]) != strings.Join(want, ",") {
		t.Error("web/term.js's emojiPresentation differs from width.go's")
	}
}

func TestProgramStatus(t *testing.T) {
	tm := New(10, 2)
	tm.Statuses = true
	var got []string
	tm.Reply = func(b []byte) { got = append(got, string(b)) }
	tm.Write([]byte("\x1b]7501;?\x1b\\\x1b[c"))
	if len(got) != 2 || got[0] != statusReply {
		t.Fatalf("replies %q", got)
	}
	msg := base64.StdEncoding.EncodeToString([]byte("approve Bash: make"))
	for _, c := range []struct{ out, want string }{
		{"state=working:app=claude-code", "{working  }"},
		{"id=a1:state=blocked", "{working  }"}, // a subagent's
		{"state=blocked:kind=permission:msg=" + msg, "{blocked permission approve Bash: make}"},
		{"state=bogus", "{blocked permission approve Bash: make}"},
		{"state= done :kind=auth:msg=" + base64.StdEncoding.EncodeToString([]byte("a\nb")), "{done  a b}"},
		{"state=error:msg=" + base64.StdEncoding.EncodeToString([]byte("a\x07")), "{error  }"},
		{"state=clear", "{  }"},
		{"state=idle", "{idle  }"},
	} {
		tm.Write([]byte("\x1b]7501;" + c.out + "\x07"))
		if s := fmt.Sprint(tm.Status()); s != c.want {
			t.Errorf("after %q: %s, want %s", c.out, s, c.want)
		}
	}
	_, before := tm.Ended()
	tm.Write([]byte("\x1b]7501;state=error\x07\x1b]7501;state=error\x07\x1b]7501;state=error:msg=YQ\x07"))
	tm.Write([]byte("\x1b]7501;state=error\x07"))
	if e, n := tm.Ended(); n != before+2 || e.Msg != "a" {
		t.Errorf("a repeated error, one with a new line and one without: %d, %+v", n-before, e)
	}
	_, before = tm.Ended()
	tm.Write([]byte("\x1b]7501;state=done\x07\x1b]7501;state=working\x07\x1b]7501;state=done\x07\x1b]7501;state=clear\x07"))
	if ended, n := tm.Ended(); n != before+2 || ended.State != "done" || tm.Status() != (Status{}) {
		t.Errorf("two ends in one write: %+v %d (from %d), status %+v", ended, n, before, tm.Status())
	}
	// An answer with work left running, as Claude Code reports it.
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	tm.Write([]byte("\x1b]7501;state=working\x07\x1b]7501;state=working:id=a:title=" + b64("tests") + "\x07\x1b]7501;state=working:id=b:title=" + b64("server") + "\x07"))
	if tm.Status().State != "working" || tm.Background() != nil {
		t.Errorf("in its turn: %+v %q", tm.Status(), tm.Background())
	}
	_, before = tm.Ended()
	tm.Write([]byte("\x1b]7501;state=blocked:id=b\x07\x1b]7501;state=working:id=b\x07")) // keeps its title
	tm.Write([]byte("\x1b]7501;state=clear:id=a\x07\x1b]7501;state=working:msg=" + b64("1 shell still running") + "\x07"))
	if _, n := tm.Ended(); n != before || tm.Status().State != "background" || !slices.Equal(tm.Background(), []string{"server"}) {
		t.Errorf("answered: %+v %q, ends %d (from %d)", tm.Status(), tm.Background(), n, before)
	}
	tm.Write([]byte("\x1b]7501;state=working\x07"))
	if tm.Status() != (Status{State: "working"}) {
		t.Errorf("at work again: %+v", tm.Status())
	}
	tm.Write([]byte("\x1b]7501;state=done\x07\x1b]7501;state=working:msg=" + b64("1 shell still running") + "\x07"))
	if b := tm.Background(); b != nil {
		t.Errorf("done, yet still listed: %q", b)
	}
	tm.Write([]byte("\x1bc"))
	if tm.Status() != (Status{}) {
		t.Errorf("after RIS: %+v", tm.Status())
	}
}
