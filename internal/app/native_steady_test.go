package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"iwato/internal/native"
)

func TestNativeSteady(t *testing.T) {
	n := &Native{}
	now, no := time.Now(), errors.New("no answer")
	running := native.BoxState{ID: "a", Running: true}
	read := func(box native.BoxState, err error, after time.Duration) (bool, error) {
		got, err := n.steady("box", n.changes, box, err, now.Add(after))
		return got.Running, err
	}
	if _, err := read(native.BoxState{}, no, 0); err == nil {
		t.Error("nothing was read yet")
	}
	_, _ = read(running, nil, 0)
	if on, err := read(native.BoxState{}, no, 50*time.Second); !on || err != nil {
		t.Error("a slow engine hides that it runs:", err)
	}
	if _, err := read(native.BoxState{}, no, 70*time.Second); err == nil {
		t.Error("an old state still counts")
	}
	before := n.changes
	n.operate("box", "stopping")()
	_, _ = n.steady("box", before, running, nil, now)
	if _, err := read(native.BoxState{}, no, 0); err == nil {
		t.Error("a state read before the stop counts after it")
	}
}

func TestEngineOutOfTime(t *testing.T) {
	e := &Engine{exe: lookPath("sleep")}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := e.cli(ctx, "5"); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
}
