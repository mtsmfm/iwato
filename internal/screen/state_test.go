package screen

import (
	"encoding/base64"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// A terminal made from State goes on exactly as the original: the same
// screen, history, styles and links after the same output, even when the
// state was taken in the middle of an escape sequence or a UTF-8 character.
func TestStateRoundTrip(t *testing.T) {
	var out strings.Builder
	for i := range 2500 {
		fmt.Fprintf(&out, "\x1b[3%dmline %d \x1b]8;;https://example.com/%d\x1b\\link\x1b]8;;\x1b\\ 漢字\x1b[0m\r\n", i%8, i, i%5)
	}
	out.WriteString("\x1b[5;20r\x1b[?2004h\x1b]0;title\x07\x1b[10;3H\x1b7\x1b[?1049h\x1b[2Jalt\x1b[?25l")
	first := out.String()
	rest := "\x1b[1;31mred\x1b[?1049l\x1b8after\x1b[r\x1b[999;1H\r\nmore 漢\r\n"
	for _, cut := range []int{0, 2, 5, len(rest) - 4} { // mid CSI, mid SGR, mid UTF-8
		a := New(40, 12)
		a.MaxHistLines = 100000
		a.Write([]byte(first + rest[:cut]))
		_, taken := a.History()
		data, err := a.State()
		if err != nil {
			t.Fatal(err)
		}
		b, err := FromState(data)
		if err != nil {
			t.Fatal(err)
		}
		a.Write([]byte(rest[cut:]))
		b.Write([]byte(rest[cut:]))
		a.Resize(30, 10)
		b.Resize(30, 10)
		if got, want := dump(b), dump(a); got != want {
			t.Errorf("cut %d: the restored terminal differs:\n%s\nwant:\n%s", cut, got, want)
		}
		af, an := a.History()
		bf, bn := b.History()
		if an != bn || bf != taken-stateHist || af != 0 {
			t.Errorf("cut %d: history %d..%d, want %d..%d", cut, bf, bn, taken-stateHist, an)
		}
		if l, _ := b.HistLine(bn - 1); !reflect.DeepEqual(l, mustHist(a, an-1)) {
			t.Errorf("cut %d: the last history line differs", cut)
		}
	}
}

func mustHist(t *Term, id uint64) HistLine { l, _ := t.HistLine(id); return l }

func dump(t *Term) string {
	cols, rows := t.Size()
	x, y := t.Cursor()
	s := fmt.Sprintf("%dx%d %d,%d alt=%v title=%q modes=%+v\n", cols, rows, x, y, t.Alt(), t.Title(), t.Modes())
	for i := 0; i < rows; i++ {
		r := t.Row(i)
		s += fmt.Sprintf("%v|", r.Cont)
		for _, c := range r.C {
			st := t.Style(c.S)
			url := ""
			if st.Link != 0 {
				url = t.Link(st.Link)
			}
			s += fmt.Sprintf("%c%d%x%s,", max(c.R, ' '), c.W, st.FG, url)
		}
		s += "\n"
	}
	return s
}

// A resize waiting to be undone (resizeUndo) carries over: sizing back
// without output in between puts the same screen back on both.
func TestStateKeepsAResizeToUndo(t *testing.T) {
	a := New(40, 12)
	for i := range 30 {
		a.Write([]byte(fmt.Sprintf("row %d with some text to wrap around\r\n", i)))
	}
	a.Resize(20, 6)
	data, err := a.State()
	if err != nil {
		t.Fatal(err)
	}
	b, err := FromState(data)
	if err != nil {
		t.Fatal(err)
	}
	a.Resize(40, 12)
	b.Resize(40, 12)
	if got, want := dump(b), dump(a); got != want {
		t.Errorf("after sizing back:\n%s\nwant:\n%s", got, want)
	}
}

// A topic (iwato-topic) lasts as long as the program that told it.
func TestTopic(t *testing.T) {
	term := New(80, 24)
	term.Statuses = true
	tell := func(s string) {
		term.Write([]byte("\x1b]6464;topic;" + base64.StdEncoding.EncodeToString([]byte(s)) + "\x1b\\"))
	}
	tell("検索を速くする")
	term.Write([]byte("\x1b]7501;state=done\x1b\\"))
	data, err := term.State()
	if err != nil {
		t.Fatal(err)
	}
	if term, err = FromState(data); err != nil || term.Topic() != "検索を速くする" {
		t.Fatal(term.Topic(), err)
	}
	term.Statuses = true
	tell("a\x1b[2Jb")
	if term.Topic() != "" {
		t.Fatalf("control characters kept: %q", term.Topic())
	}
	tell("x")
	term.ClearStatus()
	if term.Topic() != "" {
		t.Fatal("outlives its program")
	}
}
