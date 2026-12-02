package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"iwato/internal/screen"
	"iwato/internal/termsync"
)

// termStep is what happens before one poll: the owner's input (keys, a
// scroll, an attach, a detach), a page coming or going, the program's
// alert, the program's report of its state, a new screen; then wait passes (termPoll when 0) and the
// notifier polls.
type termStep struct {
	input, enter, leave bool
	ring                *string
	status              *screen.Status
	lines               []string
	wait                time.Duration
}

var termBase = []string{"$ claude", "", "", "", "╭────╮", "│ >  │"}

func screenWith(top ...string) []string {
	l := slices.Clone(termBase)
	copy(l, top)
	return l
}

// work is n polls of output that scrolls.
func work(n int, word string) []termStep {
	var out []termStep
	for i := range n {
		out = append(out, termStep{lines: screenWith(fmt.Sprintf("%s %c", word, 'a'+i), fmt.Sprintf("%s %c", word, 'b'+i), fmt.Sprintf("%s %c", word, 'c'+i))})
	}
	return out
}

// rotating is n polls of a row that changes alone (a tip, a status word)
// every other poll.
func rotating(n int) []termStep {
	words := []string{"apple", "banana", "cherry", "damson"}
	var out []termStep
	for i := range n {
		if i%2 == 1 {
			out = append(out, quiet(termPoll))
			continue
		}
		out = append(out, termStep{lines: screenWith("Done.", "", "tip: "+words[i/2%len(words)])})
	}
	return out
}

// ticking is n polls of a row that changes every poll, made by f.
func ticking(n int, f func(i int) []string) []termStep {
	var out []termStep
	for i := range n {
		out = append(out, termStep{lines: f(i)})
	}
	return out
}

func quiet(d time.Duration) termStep { return termStep{wait: d} }

func ring(text string) termStep { return termStep{ring: &text} }

func report(state, msg string) termStep {
	return termStep{status: &screen.Status{State: state, Msg: msg}}
}

func steps(parts ...any) []termStep {
	var out []termStep
	for _, p := range parts {
		switch p := p.(type) {
		case termStep:
			out = append(out, p)
		case []termStep:
			out = append(out, p...)
		}
	}
	return out
}

// runTermSteps feeds the steps to a termWatch and returns its events as
// "step:event".
func runTermSteps(seq []termStep) []string {
	now := time.Unix(1_000_000, 0)
	scr := termScreen{cols: 80, rows: len(termBase), lines: termBase}
	present, uses := false, uint64(0)
	t := newTermWatch(now, scr, present, uses)
	var got []string
	for i, s := range seq {
		if s.input {
			scr.activity.Input = now
		}
		if s.enter {
			present, uses = true, uses+1
		}
		if s.leave {
			present = false
		}
		if s.ring != nil {
			scr.activity.Alerts++
			scr.activity.Recent = append(scr.activity.Recent, termsync.Alert{At: now.Add(time.Second), Input: scr.activity.Input, Text: *s.ring})
		}
		if s.status != nil {
			scr.activity.Status = *s.status
			if st := s.status.State; st == "done" || st == "blocked" || st == "error" {
				scr.activity.Ended, scr.activity.EndAt = *s.status, now.Add(time.Second)
				scr.activity.Ends++
			}
		}
		if s.lines != nil {
			scr.lines = s.lines
		}
		if s.wait == 0 {
			s.wait = termPoll
		}
		now = now.Add(s.wait)
		switch ev, text := t.observe(now, scr, present, uses); ev {
		case termDone:
			got = append(got, fmt.Sprintf("%d:done", i))
		case termAlert:
			got = append(got, fmt.Sprintf("%d:alert %s", i, text))
		case termFinished, termBlocked, termFailed:
			got = append(got, fmt.Sprintf("%d:%s %s", i, map[termEvent]string{termFinished: "finished", termBlocked: "blocked", termFailed: "failed"}[ev], text))
		}
	}
	return got
}

func TestTerminalDone(t *testing.T) {
	scrolled := screenWith("older 1", "older 2", "older 3")
	timer := func(s string) []string { return screenWith("Done.", "", "elapsed "+s) }
	spinner := func(s string) []string { return screenWith("Done.", "", "✻ Pondering… ("+s+" · esc to interrupt)") }
	for _, c := range []struct {
		name  string
		steps []termStep
		want  []string
	}{
		{"sustained output, then quiet", steps(work(6, "build"), termStep{lines: screenWith("Done.")}, quiet(55*time.Second), quiet(5*time.Second), quiet(5*time.Minute)),
			[]string{"8:done"}},
		{"a single burst after idle (a recap)", steps(quiet(10*time.Minute), termStep{lines: screenWith("※ recap: fixed the bug")}, termStep{lines: screenWith("※ recap: fixed the bug", "next: tests")}, quiet(3*time.Minute)),
			nil},
		{"changes right after the owner's input", steps(
			termStep{input: true, lines: screenWith("typing h")}, termStep{input: true, lines: screenWith("typing he")}, termStep{input: true, lines: screenWith("typing hel")},
			termStep{input: true, lines: screenWith("typing hell")}, termStep{input: true, lines: screenWith("typing hello")}, quiet(3*time.Minute)),
			nil},
		{"the owner's input, then the program works", steps(termStep{input: true, lines: screenWith("$ make test")}, work(6, "test"), quiet(2*time.Minute)),
			[]string{"7:done"}},
		{"scroll up and back, then close", steps(
			termStep{enter: true, input: true}, termStep{input: true, lines: scrolled}, termStep{input: true, lines: termBase},
			termStep{leave: true, input: true, lines: screenWith("$ claude (redrawn)")}, termStep{input: true, lines: termBase}, quiet(5*time.Minute)),
			nil},
		{"work that ends where the owner left it", steps(work(6, "redraw"), termStep{lines: termBase}, quiet(2*time.Minute)),
			nil},
		{"a timer ticking alone", steps(termStep{lines: timer("1s")}, termStep{lines: timer("6s")}, termStep{lines: timer("11s")}, termStep{lines: timer("16s")}, termStep{lines: timer("21s")}, quiet(3*time.Minute)),
			nil},
		{"work, then a timer ticks for a while", steps(work(6, "build"), ticking(36, func(i int) []string { return timer(fmt.Sprintf("%ds", i*5)) }), slices.Repeat([]termStep{quiet(termPoll)}, 14)),
			[]string{"53:done"}},
		{"work, then progress counts up, then quiet", steps(work(6, "build"), ticking(36, func(i int) []string { return screenWith("Building… " + fmt.Sprint(i+10) + "%") }), slices.Repeat([]termStep{quiet(termPoll)}, 14)),
			[]string{"53:done"}},
		{"work, then a spinner alone", steps(work(6, "build"), ticking(60, func(i int) []string { return screenWith("Done.", "", string("⠋⠙⠹⠸"[i%4*3:i%4*3+3])) })),
			nil},
		{"work, then a clock that changes once a minute", steps(work(6, "build"), ticking(37, func(i int) []string { return screenWith("Done.", "", fmt.Sprintf("12:%02d", (i+6)/12)) })),
			[]string{"18:done"}},
		{"a ticking burst after idle (a recap)", steps(quiet(10*time.Minute), ticking(2, func(i int) []string { return screenWith("※ recap: fixed the bug", fmt.Sprint(i)) }), quiet(3*time.Minute)),
			nil},
		{"work, then a row that changes alone", steps(work(6, "build"), rotating(30)), []string{"22:done"}},
		{"a working hint holds it, its end is done", steps(
			termStep{lines: spinner("1s")}, termStep{lines: spinner("6s")}, termStep{lines: spinner("11s")}, termStep{lines: spinner("16s")}, termStep{lines: spinner("21s")},
			slices.Repeat([]termStep{quiet(termPoll)}, 36), termStep{lines: screenWith("Done.", "", "✻ Worked for 3m")}),
			[]string{"41:done"}},
		{"bells: at once, one a minute, not after the owner's input", steps(
			ring(""), ring("Task done"), quiet(time.Minute), ring("Waiting for input"), termStep{input: true}, ring("")),
			[]string{"0:alert ", "3:alert Waiting for input"}},
		{"reported: working holds it however quiet, bells aside", steps(
			report("working", ""), work(6, "build"), quiet(10*time.Minute), ring("Waiting"), quiet(time.Minute), report("done", "Fixed it"), quiet(time.Minute)),
			[]string{"10:finished Fixed it"}},
		{"reported: a done that turns to work at once is not pushed", steps(
			report("working", ""), work(6, "build"), termStep{status: &screen.Status{State: "done"}, wait: time.Second}, report("working", ""), quiet(time.Minute)),
			nil},
		{"reported: each block is pushed, an error too", steps(
			report("working", ""), report("blocked", "approve Bash: make"), report("working", ""), report("blocked", "answer: which?"), quiet(time.Minute), report("error", "")),
			[]string{"1:blocked approve Bash: make", "3:blocked answer: which?", "5:failed "}},
		{"reported done: later bells are still the agent's", steps(
			report("working", ""), report("done", ""), quiet(time.Minute), ring("waiting for your input"), quiet(time.Minute)),
			[]string{"1:finished "}},
		{"reported block without a line: what it waits for", steps(
			termStep{status: &screen.Status{State: "blocked", Kind: "auth"}}),
			[]string{"0:blocked サインインを待っています"}},
		{"reported done, then a clear or idle at once: still pushed", steps(
			report("working", ""), termStep{status: &screen.Status{State: "done", Msg: "one-shot"}, wait: time.Second}, report("", ""),
			report("working", ""), termStep{status: &screen.Status{State: "done", Msg: "turn"}, wait: time.Second}, report("idle", "")),
			[]string{"2:finished one-shot", "5:finished turn"}},
		{"reported block answered within the settle: not pushed", steps(
			termStep{status: &screen.Status{State: "blocked", Kind: "permission"}, wait: time.Second}, report("idle", ""), quiet(time.Minute)),
			nil},
		{"reported, then cleared: the screen's judgement starts afresh", steps(
			report("working", ""), work(6, "build"), report("", ""), quiet(3*time.Minute)),
			nil},
	} {
		if got := runTermSteps(c.steps); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestReportedStopMark(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	scr := termScreen{cols: 80, rows: len(termBase), lines: termBase}
	w := newTermWatch(now, scr, false, 0)
	for _, st := range []string{"done", "working"} {
		now = now.Add(termPoll)
		scr.activity.Status = screen.Status{State: st}
		if st == "done" {
			scr.activity.Ended, scr.activity.Ends, scr.activity.EndAt = scr.activity.Status, 1, now.Add(-statusSettle)
		}
		w.observe(now, scr, false, 0)
		if w.stopped.IsZero() != (st == "working") {
			t.Fatalf("after %s: stopped %v", st, w.stopped)
		}
	}
}

// A block reported after the attach but before the first poll is news; one
// in the replayed output is not.
func TestReportedBeforeFirstPoll(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	for _, replayed := range []uint64{0, 1} {
		scr := termScreen{cols: 80, rows: len(termBase), lines: termBase, attached: now.Add(-8 * time.Second)}
		blocked := screen.Status{State: "blocked", Kind: "permission"}
		scr.activity = termsync.Activity{Status: blocked, Ended: blocked, Ends: 1, Replayed: replayed, EndAt: now.Add(-4 * time.Second)}
		w := newTermWatch(now, scr, false, 0)
		ev, _ := w.observe(now.Add(termPoll), scr, false, 0)
		if (ev == termBlocked) != (replayed == 0) {
			t.Errorf("replayed %d: %v", replayed, ev)
		}
	}
}
