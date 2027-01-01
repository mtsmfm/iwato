//go:build linux

package netd

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"iwato/internal/rent"
	"iwato/internal/worker"
)

// The agents' side of the workers (ADR 0053): http://policy.local/v1/workers.
// Iwato rents, so what an agent asks for waits here until Iwato takes it.

const (
	maxAsks    = 8
	deskWait   = 90 * time.Second // for Iwato's answer
	maxAskBody = 16 << 10
	// deskHeard is how long after Iwato last looked it counts as running.
	deskHeard = 30 * time.Second
)

const workerGuidePath = "/v1/workers/guide"

//go:embed workers.md
var workerGuide []byte

type desk struct {
	mu    sync.Mutex
	asks  map[string][]*waitingAsk // by sandbox
	heard time.Time
}

type waitingAsk struct {
	WorkerAsk
	done chan WorkerDone
}

func newDesk() *desk { return &desk{asks: map[string][]*waitingAsk{}} }

// take is what waits, for Iwato, which may be told of an ask more than once.
func (d *desk) take() map[string][]WorkerAsk {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.heard = time.Now()
	out := map[string][]WorkerAsk{}
	for box, asks := range d.asks {
		for _, a := range asks {
			out[box] = append(out[box], a.WorkerAsk)
		}
	}
	return out
}

func (d *desk) answer(r WorkerDone) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, a := range d.asks[r.Sandbox] {
		if a.ID == r.ID {
			select {
			case a.done <- r:
			default:
			}
		}
	}
}

var (
	errAskMany   = errors.New("too many requests wait already")
	errNobody    = errors.New("Iwato is not running on the owner's computer: workers cannot be rented, extended or returned until it is. The ones there are go on")
	errNoOutcome = errors.New("Iwato has not finished in time: look at GET /v1/workers before asking again")
)

func (d *desk) ask(ctx context.Context, box string, a WorkerAsk) (WorkerDone, error) {
	a.ID = rand.Text()
	w := &waitingAsk{a, make(chan WorkerDone, 1)}
	d.mu.Lock()
	switch {
	case time.Since(d.heard) > deskHeard:
		d.mu.Unlock()
		return WorkerDone{}, errNobody
	case len(d.asks[box]) >= maxAsks:
		d.mu.Unlock()
		return WorkerDone{}, errAskMany
	}
	d.asks[box] = append(d.asks[box], w)
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.asks[box] = slices.DeleteFunc(d.asks[box], func(o *waitingAsk) bool { return o == w })
		if len(d.asks[box]) == 0 {
			delete(d.asks, box)
		}
	}()
	t := time.NewTimer(deskWait)
	defer t.Stop()
	select {
	case r := <-w.done:
		return r, nil
	case <-ctx.Done():
		return WorkerDone{}, ctx.Err()
	case <-t.C:
		return WorkerDone{}, errNoOutcome
	}
}

// workerRoutes are the agents' routes of one sandbox.
func (s *Server) workerRoutes(mux *http.ServeMux, box string, answer func(http.ResponseWriter, int, any)) {
	refuse := func(w http.ResponseWriter, status int, code, detail string) {
		answer(w, status, map[string]string{"error": code, "detail": detail})
	}
	// view is what Iwato says of the workers, with whether each can be reached.
	view := func(w http.ResponseWriter) *WorkerView {
		s.mu.Lock()
		defer s.mu.Unlock()
		b := s.boxes[box]
		if b == nil || b.WorkerView == nil {
			refuse(w, http.StatusForbidden, "no_budget", "the owner has not given this sandbox a budget for workers; ask them to set one in Iwato")
			return nil
		}
		v := *b.WorkerView
		v.Guide = "http://policy.local" + workerGuidePath
		v.Workers = slices.Clone(v.Workers)
		for i := range v.Workers {
			n := &v.Workers[i]
			n.Host = n.Name + workerDomain
			t := b.workers[n.Name]
			var sp *worker.Speed
			if t != nil {
				sp = t.measured()
				n.Breaks, n.LastBreak = t.broken()
				if n.TrafficGB > 0 {
					n.CarriedGB = math.Ceil(float64(t.carried.Load())/1e7) / 100
				}
			}
			if sp != nil {
				n.RoundTrip, n.Upload = int(sp.RoundTrip.Milliseconds()), math.Round(sp.Upload/1e4)/100
			}
			switch there := t != nil && t.connected(); {
			case n.State == WorkerReady && !there:
				n.State = WorkerUnreachable
			case n.State == WorkerReady && sp == nil:
				n.State = WorkerPreparing // its speed is measured
			case n.State == WorkerPreparing && there && sp != nil:
				n.State = WorkerReady
			}
		}
		return &v
	}
	pass := func(w http.ResponseWriter, r *http.Request, a WorkerAsk) {
		v := view(w)
		if v == nil {
			return
		}
		if a.Name != "" && !slices.ContainsFunc(v.Workers, func(o WorkerShown) bool { return o.Name == a.Name }) {
			refuse(w, http.StatusNotFound, "no_such_worker", "there is no such worker (any more)")
			return
		}
		d, err := s.desk.ask(r.Context(), box, a)
		switch {
		case errors.Is(err, errAskMany):
			refuse(w, http.StatusTooManyRequests, "try_again", err.Error())
		case err != nil:
			refuse(w, http.StatusServiceUnavailable, "try_again", err.Error())
		case d.Code != "":
			refuse(w, http.StatusConflict, d.Code, d.Detail)
		case a.Kind == AskOffers:
			answer(w, http.StatusOK, map[string]any{"offers": slices.Concat([]WorkerOffer{}, d.Offers)})
		default:
			answer(w, http.StatusOK, d.Worker)
		}
	}
	read := func(w http.ResponseWriter, r *http.Request, v any) bool {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAskBody))
		if err == nil {
			d := json.NewDecoder(strings.NewReader(string(b)))
			d.DisallowUnknownFields() // a need that is not understood is not met
			err = d.Decode(v)
		}
		if err != nil {
			refuse(w, http.StatusBadRequest, "invalid_request", "the body: "+err.Error())
		}
		return err == nil
	}
	mux.HandleFunc("GET "+workerGuidePath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		_, _ = w.Write(workerGuide)
	})
	mux.HandleFunc("GET /v1/workers", func(w http.ResponseWriter, r *http.Request) {
		if v := view(w); v != nil {
			answer(w, http.StatusOK, v)
		}
	})
	// With ?wait=SECONDS it answers once the worker is no longer being made.
	mux.HandleFunc("GET /v1/workers/{name}", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("wait"))
		until := time.Now().Add(min(time.Duration(n)*time.Second, maxProposalWait))
		for {
			v := view(w)
			if v == nil {
				return
			}
			i := slices.IndexFunc(v.Workers, func(o WorkerShown) bool { return o.Name == r.PathValue("name") })
			if e := slices.IndexFunc(v.Ended, func(o WorkerEnded) bool { return o.Name == r.PathValue("name") }); i < 0 && e >= 0 {
				refuse(w, http.StatusNotFound, "ended", v.Ended[e].Why)
				return
			}
			if i < 0 {
				refuse(w, http.StatusNotFound, "no_such_worker", "there is no such worker (any more)")
				return
			}
			if v.Workers[i].State != WorkerPreparing || !time.Now().Before(until) {
				answer(w, http.StatusOK, v.Workers[i])
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Second):
			}
		}
	})
	mux.HandleFunc("POST /v1/workers/offers", func(w http.ResponseWriter, r *http.Request) {
		a := WorkerAsk{Kind: AskOffers}
		if !read(w, r, &a.Rent) {
			return
		}
		if a.Rent.Hours <= 0 {
			refuse(w, http.StatusBadRequest, "invalid_request", "hours is needed: how long the machine is for")
			return
		}
		pass(w, r, a)
	})
	mux.HandleFunc("POST /v1/workers", func(w http.ResponseWriter, r *http.Request) {
		a := WorkerAsk{Kind: AskRent}
		if !read(w, r, &a.Rent) {
			return
		}
		a.Rent.Reason = plain(a.Rent.Reason, maxIntent)
		if a.Rent.Reason == "" || a.Rent.Hours <= 0 {
			refuse(w, http.StatusBadRequest, "invalid_request", "hours and reason are needed")
			return
		}
		pass(w, r, a)
	})
	mux.HandleFunc("POST /v1/workers/{name}/extend", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Hours   float64 `json:"hours"`
			Traffic float64 `json:"traffic_gb"`
		}
		if !read(w, r, &q) {
			return
		}
		if q.Hours < 0 || q.Traffic < 0 || q.Hours+q.Traffic == 0 {
			refuse(w, http.StatusBadRequest, "invalid_request", "hours is how much longer, traffic_gb how much more to copy")
			return
		}
		pass(w, r, WorkerAsk{Kind: AskExtend, Name: r.PathValue("name"), Rent: WorkerWish{Hours: q.Hours, Need: rent.Need{TrafficGB: q.Traffic}}})
	})
	mux.HandleFunc("DELETE /v1/workers/{name}", func(w http.ResponseWriter, r *http.Request) {
		pass(w, r, WorkerAsk{Kind: AskReturn, Name: r.PathValue("name")})
	})
}
