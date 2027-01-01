//go:build linux

package netd

import (
	"path/filepath"
	"testing"

	"iwato/internal/worker"
)

// Two netds carry for one worker during an update, and a third comes after.
func TestLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "carried")
	owner, _, err := worker.Pair(1)
	if err != nil {
		t.Fatal(err)
	}
	carries := func(l *ledger, tun *tunnel, n, want int64) {
		t.Helper()
		tun.carried.Add(n)
		sums, err := l.settle(tun)
		if err != nil || sums[CarriedKey(owner)] != want || tun.carried.Load() != want {
			t.Error(sums, tun.carried.Load(), want, err)
		}
	}
	w := WorkerState{Owner: owner}
	a, b := &ledger{path: path}, &ledger{path: path}
	one, two := &tunnel{WorkerState: w}, &tunnel{WorkerState: w}
	carries(a, one, 10, 10)
	carries(b, two, 0, 10)
	carries(b, two, 5, 15)
	carries(a, one, 1, 16)
	carries(a, one, 0, 16)
	carries(&ledger{path: path}, &tunnel{WorkerState: w}, 2, 18)

	// Iwato's count holds while the ledger cannot be read, and is not added to it.
	w.Most, w.Carried = 100, 18
	late := &tunnel{WorkerState: w}
	late.count(w, &ledger{path: t.TempDir()})
	if late.carried.Load() != 18 {
		t.Error("Iwato's count does not hold:", late.carried.Load())
	}
	carries(a, late, 0, 18)
}
