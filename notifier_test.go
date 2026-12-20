package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"iwato/internal/screen"
	"iwato/internal/termsync"
)

// termStep is what happens before one poll: the owner's input, the
// program's alert, the program's report of its state; then wait passes
// (termPoll when 0) and the notifier polls.
type termStep struct {
	input  bool
	ring   *string
	status *screen.Status
	wait   time.Duration
}

func quiet(d time.Duration) termStep { return termStep{wait: d} }

func ring(text string) termStep { return termStep{ring: &text} }

func report(state, msg string) termStep {
	return termStep{status: &screen.Status{State: state, Msg: msg}}
}

func steps(parts ...termStep) []termStep { return parts }

// runTermSteps feeds the steps to a termWatch and returns its events as
// "step:event".
func runTermSteps(seq []termStep) []string {
	now := time.Unix(1_000_000, 0)
	var a termsync.Activity
	t := newTermWatch(now, termScreen{})
	var got []string
	for i, s := range seq {
		if s.input {
			a.Input = now
		}
		if s.ring != nil {
			a.Alerts++
			a.Recent = append(a.Recent, termsync.Alert{At: now.Add(time.Second), Input: a.Input, Text: *s.ring})
		}
		if s.status != nil {
			a.Status = *s.status
			if st := s.status.State; st == "done" || st == "blocked" || st == "error" {
				a.Ended, a.EndAt = *s.status, now.Add(time.Second)
				a.Ends++
			}
		}
		if s.wait == 0 {
			s.wait = termPoll
		}
		now = now.Add(s.wait)
		switch ev, text := t.observe(now, a); ev {
		case termAlert:
			got = append(got, fmt.Sprintf("%d:alert %s", i, text))
		case termFinished, termBlocked, termFailed:
			got = append(got, fmt.Sprintf("%d:%s %s", i, map[termEvent]string{termFinished: "finished", termBlocked: "blocked", termFailed: "failed"}[ev], text))
		}
	}
	return got
}

func TestTerminalEvents(t *testing.T) {
	for _, c := range []struct {
		name  string
		steps []termStep
		want  []string
	}{
		{"bells: at once, one a minute, not after the owner's input", steps(
			ring(""), ring("Task done"), quiet(time.Minute), ring("Waiting for input"), termStep{input: true}, ring("")),
			[]string{"0:alert ", "3:alert Waiting for input"}},
		{"reported: working holds it however long, bells aside", steps(
			report("working", ""), quiet(10*time.Minute), ring("Waiting"), quiet(time.Minute), report("done", "Fixed it"), quiet(time.Minute)),
			[]string{"4:finished Fixed it"}},
		{"reported: a done that turns to work at once is not pushed", steps(
			report("working", ""), termStep{status: &screen.Status{State: "done"}, wait: time.Second}, report("working", ""), quiet(time.Minute)),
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
		{"reported, then cleared: its bells count again", steps(
			report("working", ""), report("", ""), ring("Build done")),
			[]string{"2:alert Build done"}},
	} {
		if got := runTermSteps(c.steps); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The page's mark: set by a reported end, gone when the program works
// again or quits (its state cleared); a bell does not mark.
func TestStopMark(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	var a termsync.Activity
	w := newTermWatch(now, termScreen{})
	for _, st := range []string{"done", "working", "done", ""} {
		now = now.Add(termPoll)
		a.Status = screen.Status{State: st}
		if st == "done" {
			a.Ended, a.EndAt = a.Status, now.Add(-statusSettle)
			a.Ends++
		}
		w.observe(now, a)
		if w.stopped.IsZero() != (st != "done") {
			t.Fatalf("after %q: stopped %v", st, w.stopped)
		}
	}
	now = now.Add(termPoll)
	a.Alerts++
	a.Recent = append(a.Recent, termsync.Alert{At: now})
	if ev, _ := w.observe(now, a); ev != termAlert || !w.stopped.IsZero() {
		t.Fatalf("a bell is pushed, not marked: %v %v", ev, w.stopped)
	}
}

// A block reported after the attach but before the first poll is news; one
// in the replayed output is not.
func TestReportedBeforeFirstPoll(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	for _, replayed := range []uint64{0, 1} {
		scr := termScreen{attached: now.Add(-8 * time.Second)}
		blocked := screen.Status{State: "blocked", Kind: "permission"}
		scr.activity = termsync.Activity{Status: blocked, Ended: blocked, Ends: 1, Replayed: replayed, EndAt: now.Add(-4 * time.Second)}
		w := newTermWatch(now, scr)
		ev, _ := w.observe(now.Add(termPoll), scr.activity)
		if (ev == termBlocked) != (replayed == 0) {
			t.Errorf("replayed %d: %v", replayed, ev)
		}
	}
}
