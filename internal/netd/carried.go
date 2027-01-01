//go:build linux

package netd

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	carriedEvery = 2 * time.Second
	// carriedKept is longer than a rental can be.
	carriedKept = 40 * 24 * time.Hour
)

// ledger has the bytes carried to and from each worker with a limit, by
// CarriedKey. Each netd adds its part: during an update two carry, and a
// restart must not forget any.
type ledger struct {
	path string // "": only in memory
	mu   sync.Mutex
	all  map[string]carriedEntry
}

type carriedEntry struct {
	Bytes int64     `json:"bytes"`
	At    time.Time `json:"at"` // last added to
}

// settle adds what the tunnels carried since the last time, tells them the
// sums, and returns everyone's.
func (l *ledger) settle(ts ...*tunnel) (map[string]int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	all := l.all
	if l.path != "" {
		f, err := os.OpenFile(l.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		defer f.Close() // and with it the lock
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
			return nil, err
		}
		b, err := os.ReadFile(l.path)
		if err == nil {
			all = nil
			err = json.Unmarshal(b, &all)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if all == nil {
		all = map[string]carriedEntry{}
	}
	now, changed := time.Now(), false
	seen := make([]int64, len(ts))
	for i, t := range ts {
		seen[i] = t.carried.Load()
		if more := seen[i] - t.settled; more > 0 {
			k := CarriedKey(t.Owner)
			all[k] = carriedEntry{all[k].Bytes + more, now}
			changed = true
		}
	}
	if changed {
		for k, e := range all {
			if now.Sub(e.At) > carriedKept {
				delete(all, k)
			}
		}
		if l.path != "" {
			b, err := json.Marshal(all)
			if err == nil {
				err = save(l.path, b)
			}
			if err != nil {
				return nil, err
			}
		}
	}
	l.all = all
	for i, t := range ts {
		t.settled = all[CarriedKey(t.Owner)].Bytes
		t.carried.Add(t.settled - seen[i])
	}
	sums := map[string]int64{}
	for k, e := range all {
		sums[k] = e.Bytes
	}
	return sums, nil
}

// settling goes on until the tunnel has ended.
func (t *tunnel) settling(l *ledger) {
	failing := false
	for ended := false; !ended; {
		select {
		case <-t.ctx.Done():
			ended = true
			time.Sleep(time.Second) // its connections are closing
		case <-time.After(carriedEvery):
		}
		_, err := l.settle(t)
		if (err != nil) != failing {
			if failing = err != nil; failing {
				log.Printf("writing down the workers' traffic: %v", err)
			}
		}
	}
}

// carried tells the bytes of every worker with a limit, by CarriedKey.
func (s *Server) carried() (map[string]int64, error) {
	s.mu.Lock()
	var ts []*tunnel
	for _, b := range s.boxes {
		for _, t := range b.workers {
			if t.most.Load() > 0 {
				ts = append(ts, t)
			}
		}
	}
	s.mu.Unlock()
	return s.ledger.settle(ts...)
}
