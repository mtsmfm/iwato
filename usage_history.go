package main

import (
	"bufio"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The subscriptions' usage over time (docs/adr/0031): each window's reading
// when it changes, kept for usageKeep in usage-history.jsonl in the config
// folder, and from it how the window is heading.

const usageKeep = 8 * 7 * 24 * time.Hour

// usagePoint is one window's reading.
type usagePoint struct {
	At       time.Time `json:"at"`
	Service  string    `json:"service"`
	Kind     string    `json:"kind"`
	Model    string    `json:"model,omitempty"`
	Used     float64   `json:"used"`
	ResetsAt time.Time `json:"resetsAt,omitzero"`
}

func (p usagePoint) key() string { return p.Service + "\n" + p.Kind + "\n" + p.Model }

// usageForecast is where a window is heading at its current pace.
type usageForecast struct {
	// AtReset is the percent expected at the reset (above 100 when it
	// runs out first); FullAt when it reaches 100, if before the reset.
	AtReset float64   `json:"atReset"`
	FullAt  time.Time `json:"fullAt,omitzero"`
}

// usageHistory is guarded by usageMonitor.mu.
type usageHistory struct {
	path      string // "" keeps it in memory only
	points    []usagePoint
	last      map[string]int
	compacted time.Time
}

// loadUsageHistory reads the file, leaving out what is older than
// usageKeep and lines it cannot read.
func loadUsageHistory(path string, now time.Time) *usageHistory {
	h := &usageHistory{path: path}
	if path != "" {
		if f, err := os.Open(path); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				var p usagePoint
				// A service no longer read (Gemini) is left out.
				if json.Unmarshal(sc.Bytes(), &p) == nil && slices.ContainsFunc(usageServices, func(s usageService) bool { return s.id == p.Service }) && p.Kind != "" && !p.At.IsZero() {
					h.points = append(h.points, p)
				}
			}
			f.Close()
		}
	}
	h.compact(now)
	return h
}

// compact drops readings older than usageKeep and rewrites the file.
func (h *usageHistory) compact(now time.Time) {
	h.compacted = now
	cut := 0
	for cut < len(h.points) && now.Sub(h.points[cut].At) > usageKeep {
		cut++
	}
	h.points = append([]usagePoint(nil), h.points[cut:]...)
	h.index()
	if h.path == "" {
		return
	}
	var b strings.Builder
	for _, p := range h.points {
		line, _ := json.Marshal(p)
		b.Write(line)
		b.WriteByte('\n')
	}
	tmp, err := os.CreateTemp(filepath.Dir(h.path), ".usage-history-*")
	if err != nil {
		return
	}
	_, err = tmp.WriteString(b.String())
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp.Name(), h.path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
}

func (h *usageHistory) index() {
	h.last = map[string]int{}
	for i, p := range h.points {
		h.last[p.key()] = i
	}
}

// add keeps each window of a reading that changed since its last one.
func (h *usageHistory) add(r usageReport) {
	if h == nil || r.At.IsZero() {
		return
	}
	var lines []byte
	for _, w := range r.Windows {
		p := usagePoint{At: r.At, Service: r.Service, Kind: w.Kind, Model: w.Model, Used: math.Round(w.Used*10) / 10, ResetsAt: w.ResetsAt}
		if i, ok := h.last[p.key()]; ok {
			prev := h.points[i]
			if prev.Used == p.Used && absDuration(prev.ResetsAt.Sub(p.ResetsAt)) < 10*time.Minute {
				continue
			}
		}
		h.points = append(h.points, p)
		h.last[p.key()] = len(h.points) - 1
		line, _ := json.Marshal(p)
		lines = append(append(lines, line...), '\n')
	}
	if r.At.Sub(h.compacted) > 24*time.Hour {
		h.compact(r.At)
		return
	}
	if h.path != "" && len(lines) > 0 {
		if f, err := os.OpenFile(h.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600); err == nil {
			f.Write(lines)
			f.Close()
		}
	}
}

func (h *usageHistory) clear() {
	if h == nil {
		return
	}
	h.points, h.last = nil, map[string]int{}
	if h.path != "" {
		os.Remove(h.path)
	}
}

// series is one window's readings since a time, oldest first.
func (h *usageHistory) series(service, kind, model string, since time.Time) []usagePoint {
	var out []usagePoint
	if h == nil {
		return out
	}
	key := usagePoint{Service: service, Kind: kind, Model: model}.key()
	for _, p := range h.points {
		if p.key() == key && !p.At.Before(since) {
			out = append(out, p)
		}
	}
	return out
}

// windowHours is a window's length from its kind (5h, 7d-opus, 12h): 0
// when unknown.
func windowHours(kind string) float64 {
	n := strings.SplitN(kind, "-", 2)[0]
	if len(n) < 2 {
		return 0
	}
	v, err := strconv.Atoi(n[:len(n)-1])
	if err != nil || v <= 0 {
		return 0
	}
	switch n[len(n)-1] {
	case 'h':
		return float64(v)
	case 'd':
		return float64(v) * 24
	}
	return 0
}

// forecast goes on at the faster of the window's average pace and its
// last day's (the last hour's for windows of a day or less), from the
// reading at `at` to the reset. pts are the window's earlier readings.
func forecast(w usageWindow, at time.Time, pts []usagePoint) *usageForecast {
	hours := windowHours(w.Kind)
	if hours == 0 || w.ResetsAt.IsZero() || !at.Before(w.ResetsAt) {
		return nil
	}
	start := w.ResetsAt.Add(-time.Duration(hours * float64(time.Hour)))
	elapsed := at.Sub(start).Hours()
	if elapsed <= 0 {
		return nil
	}
	rate := w.Used / elapsed
	back := 24.0
	if hours <= 24 {
		back = 1
	}
	from := at.Add(-time.Duration(back * float64(time.Hour)))
	if !from.Before(start) {
		// The value at `from` is the last reading at or before it.
		for i := len(pts) - 1; i >= 0; i-- {
			if !pts[i].At.After(from) {
				if !pts[i].At.Before(start) {
					rate = math.Max(rate, (w.Used-pts[i].Used)/back)
				}
				break
			}
		}
	}
	left := w.ResetsAt.Sub(at).Hours()
	f := &usageForecast{AtReset: math.Round((w.Used+rate*left)*10) / 10}
	if w.Used >= 100 {
		f.FullAt = at
	} else if rate > 0 && (100-w.Used)/rate < left {
		f.FullAt = at.Add(time.Duration((100 - w.Used) / rate * float64(time.Hour))).UTC().Truncate(time.Minute)
	}
	return f
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// handleUsageHistory is GET /api/usage/history?service=claude: each window
// of the last reading with its readings since the start of the window
// before it (for the previous window's line).
func (s *Server) handleUsageHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	if !s.require(w, r, false) {
		return
	}
	service := r.URL.Query().Get("service")
	type series struct {
		Kind     string       `json:"kind"`
		Model    string       `json:"model,omitempty"`
		Hours    float64      `json:"hours"`
		ResetsAt time.Time    `json:"resetsAt,omitzero"`
		Points   [][3]float64 `json:"points"` // [unix ms, percent, reset unix ms or 0]
	}
	out := []series{}
	m := &s.usage
	m.mu.Lock()
	rep, ok := m.reports[service]
	if ok {
		for _, win := range rep.Windows {
			hours := windowHours(win.Kind)
			since := rep.At.Add(-2 * time.Duration(hours*float64(time.Hour)))
			if !win.ResetsAt.IsZero() {
				since = win.ResetsAt.Add(-2 * time.Duration(hours*float64(time.Hour)))
			}
			sr := series{Kind: win.Kind, Model: win.Model, Hours: hours, ResetsAt: win.ResetsAt, Points: [][3]float64{}}
			for _, p := range m.history.series(service, win.Kind, win.Model, since) {
				reset := 0.0
				if !p.ResetsAt.IsZero() {
					reset = float64(p.ResetsAt.UnixMilli())
				}
				sr.Points = append(sr.Points, [3]float64{float64(p.At.UnixMilli()), p.Used, reset})
			}
			out = append(out, sr)
		}
	}
	m.mu.Unlock()
	jsonResponse(w, 200, map[string]any{"service": service, "windows": out})
}
