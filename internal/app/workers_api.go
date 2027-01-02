package app

import (
	"context"
	"errors"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"iwato/internal/rent"
)

// workersOwner is a runtime that rents workers (workers.go); id is what a
// sandbox is called there.
type workersOwner interface {
	rentals() *workers
	boxID(name string) (string, error)
}

// workerSources are the places to rent from, as the page lists them.
var workerSources = []string{"runpod", "vast", "modal"}

func (s *Server) workersOwner(w http.ResponseWriter) (workersOwner, bool) {
	rt, ok := s.rt.(workersOwner)
	if !ok || rt.rentals() == nil {
		fail(w, 501, "workers unavailable")
		return nil, false
	}
	return rt, true
}

// handleWorkerSources: GET /api/worker-sources, and POST {source, key}, which
// tries the key ("": forget it). A key is never sent back.
func (s *Server) handleWorkerSources(w http.ResponseWriter, r *http.Request) {
	if !s.require(w, r, r.Method != http.MethodGet) {
		return
	}
	rt, ok := s.workersOwner(w)
	if !ok {
		return
	}
	shop := rt.rentals()
	switch r.Method {
	case http.MethodGet:
		k, err := shop.get()
		if err != nil {
			failErr(w, 500, err)
			return
		}
		out := []map[string]any{}
		for _, name := range workerSources {
			out = append(out, map[string]any{"name": name, "set": k.Keys[name] != ""})
		}
		jsonResponse(w, 200, map[string]any{"sources": out})
	case http.MethodPost:
		var body struct{ Source, Key string }
		if decode(w, r, &body) != nil || !slices.Contains(workerSources, body.Source) || strings.ContainsFunc(body.Key, func(c rune) bool { return c <= ' ' || c > '~' }) {
			fail(w, 400, "invalid request")
			return
		}
		if err := shop.setKey(r.Context(), body.Source, body.Key); err != nil {
			failErr(w, 400, err)
			return
		}
		shop.told(r.Context()) // the budgets may have changed
		jsonResponse(w, 200, map[string]bool{"ok": true})
	default:
		fail(w, 405, "method not allowed")
	}
}

// told has iwato-netd told of a change.
func (w *workers) told(ctx context.Context) {
	if err := w.runtime.Sync(context.WithoutCancel(ctx), true); err != nil {
		log.Printf("workers: telling iwato-netd (it is tried again): %v", english(err))
	}
}

func (w *workers) setKey(ctx context.Context, source, key string) error {
	w.renting.Lock() // no machine is rented with the old key meanwhile
	defer w.renting.Unlock()
	k, err := w.get()
	if err != nil {
		return err
	}
	if key != "" {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		machines, err := w.source(source, key).List(ctx, k.Prefix)
		if err != nil {
			return errCodeEn("worker_key_refused", map[string]any{"message": err.Error()}, "この API キーでは接続できませんでした: "+err.Error(), "the key was not accepted: "+err.Error(), err)
		}
		if err := w.loses(ctx, k, source, machines); err != nil {
			return err
		}
	}
	return w.change(func(k *workersKept) error {
		if key != "" {
			k.Keys[source] = key
			return nil
		}
		for _, r := range k.Book.Rentals {
			if r.Source == source {
				return errCode("worker_source_used", nil, "ここから借りているマシンがあります。先に返却してください。")
			}
		}
		delete(k.Keys, source)
		for box, b := range k.Book.Budgets {
			b.Sources = maps.Clone(b.Sources)
			delete(b.Sources, source)
			if k.Book.Budgets[box] = b; len(b.Sources) == 0 {
				delete(k.Book.Budgets, box)
			}
		}
		return nil
	})
}

// loses refuses a key whose list, machines, lacks a rental: it may be another
// account's. A present key that is no longer accepted can be replaced anyway.
func (w *workers) loses(ctx context.Context, k workersKept, source string, machines []rent.Machine) error {
	for id, r := range k.Book.Rentals {
		if r.Source != source || slices.ContainsFunc(machines, func(m rent.Machine) bool { return m.Tag == id }) {
			continue
		}
		_, err := w.source(source, k.Keys[source]).List(ctx, k.Prefix)
		var no *rent.Refused
		if errors.As(err, &no) && (no.Status == http.StatusUnauthorized || no.Status == http.StatusForbidden) {
			return nil
		}
		if err != nil {
			return err
		}
		return errCode("worker_source_used", nil, "ここから借りているマシンがあります。先に返却してください。")
	}
	return nil
}

type workerRow struct {
	Name     string    `json:"name"`
	State    string    `json:"state"`
	Source   string    `json:"source"`
	CPUs     int       `json:"cpus"`
	Memory   int       `json:"memoryGiB"`
	Disk     int       `json:"diskGiB"`
	GPUs     int       `json:"gpus"`
	GPU      string    `json:"gpu"`
	Hourly   float64   `json:"hourly"`
	Reserved float64   `json:"reserved"`
	Since    time.Time `json:"since"`
	Ends     time.Time `json:"ends"`
}

// workerMoney is a sandbox's at a source that has a key.
type workerMoney struct {
	Name    string  `json:"name"`
	Dollars float64 `json:"dollars"`
	Left    float64 `json:"left"`
	Spent   float64 `json:"spent"`
}

func dollars(m rent.Money) float64 { return float64(m) / 1e6 }

// The owner's limits on a budget.
const (
	mostDollars = 10000
	mostWorkers = 20
	mostHours   = 24 * 30
)

// handleWorkers: GET /api/sandboxes/NAME/workers, POST .../workers/budget
// {dollars, workers, hours} (dollars by source; none: no budget) and POST
// .../workers/return {name}.
func (s *Server) handleWorkers(w http.ResponseWriter, r *http.Request, parts []string) {
	sb, ok := s.sandboxFor(w, parts[:min(len(parts), 2)], 2)
	if !ok || !s.require(w, r, r.Method != http.MethodGet) {
		return
	}
	rt, ok := s.workersOwner(w)
	if !ok {
		return
	}
	box, err := rt.boxID(sb.Name)
	if err != nil {
		failErr(w, 500, err)
		return
	}
	shop := rt.rentals()
	what := strings.Join(parts[2:], "/")
	switch {
	case r.Method == http.MethodGet && what == "":
	case r.Method == http.MethodPost && what == "budget":
		var body struct {
			Dollars map[string]float64 `json:"dollars"`
			Workers int                `json:"workers"`
			Hours   float64            `json:"hours"`
		}
		if decode(w, r, &body) != nil {
			fail(w, 400, "invalid request")
			return
		}
		sources, sound := map[string]rent.Money{}, true
		for s, d := range body.Dollars {
			sound = sound && slices.Contains(workerSources, s) && d >= 0 && d <= mostDollars
			if d > 0 {
				sources[s] = rent.Dollars(d)
			}
		}
		if !sound || len(sources) > 0 && (body.Workers < 1 || body.Workers > mostWorkers || body.Hours <= 0 || body.Hours > mostHours) {
			failCode(w, 400, "worker_budget_invalid", map[string]any{"dollars": mostDollars, "workers": mostWorkers, "hours": mostHours}, "予算の値が範囲の外です。")
			return
		}
		err = shop.change(func(k *workersKept) error {
			if len(sources) == 0 {
				delete(k.Book.Budgets, box) // what is rented goes on to its end
				return nil
			}
			k.Book.Budgets[box] = rent.Budget{Sources: sources, Workers: body.Workers, Longest: hours(body.Hours)}
			return nil
		})
	case r.Method == http.MethodPost && what == "return":
		var body struct{ Name string }
		if decode(w, r, &body) != nil {
			fail(w, 400, "invalid request")
			return
		}
		err = shop.giveBack(r.Context(), box, body.Name)
	default:
		fail(w, 404, "not found")
		return
	}
	if err != nil {
		failErr(w, 500, err)
		return
	}
	if r.Method == http.MethodPost {
		shop.told(r.Context())
	}
	k, err := shop.get()
	if err != nil {
		failErr(w, 500, err)
		return
	}
	b, ok := k.Book.Budgets[box]
	sources := []workerMoney{}
	for _, s := range workerSources {
		if k.Keys[s] != "" {
			sources = append(sources, workerMoney{s, dollars(b.Sources[s]), dollars(max(k.Book.Left(box, s), 0)), dollars(k.Book.Spent[rent.SpentKey(box, s)])})
		}
	}
	out := map[string]any{"sources": sources}
	if ok {
		out["budget"] = map[string]any{"workers": b.Workers, "hours": b.Longest.Hours()}
	}
	rows := []workerRow{}
	for _, r := range k.Book.Of(box) {
		rows = append(rows, workerRow{r.Name, shown(r).State, r.Source, r.Offer.CPUs, r.Offer.MemoryGiB, r.Offer.DiskGiB, r.Offer.GPUs, r.Offer.GPUModel, dollars(r.Offer.Rate), dollars(r.Reserved), r.Since, r.Ends})
	}
	out["workers"] = rows
	jsonResponse(w, 200, out)
}
