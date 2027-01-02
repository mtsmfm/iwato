package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSteadyStatus(t *testing.T) {
	s := &Server{seen: map[string]seenStatus{}, ops: map[string]*sandboxOp{}}
	now := time.Now()
	read := func(state string, after time.Duration) string {
		list := []Status{{Name: "box", State: state}}
		s.steady(list, now.Add(after))
		return list[0].State
	}
	for _, c := range []struct {
		state string
		after time.Duration
		want  string
	}{{"error", 0, "error"}, {"running", 0, "running"}, {"error", 50 * time.Second, "running"}, {"error", 70 * time.Second, "error"}, {"stopped", 80 * time.Second, "stopped"}, {"error", 90 * time.Second, "stopped"}} {
		if got := read(c.state, c.after); got != c.want {
			t.Errorf("%s after %s shows as %s", c.state, c.after, got)
		}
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
