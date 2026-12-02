package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The subscriptions' usage (docs/adr/0026): Claude's and Codex's windows
// (5 hours, the week), read inside a running sandbox the
// provider is attached to, with one exec of curl. The token is the provider's
// placeholder in that sandbox; the sandbox's proxy puts the gateway's
// credential in on the way out, so Iwato never holds it. Gemini's is agy's
// own usage report, run where agy is installed (docs/adr/0033).

// usageWindow is one limit window: how much of it is used and when it
// resets.
type usageWindow struct {
	// Kind is 5h, 7d, 7d-opus, 7d-sonnet, 5h-model or 7d-model (Model
	// names the model or group; others: the window's hours, 12h).
	Kind     string    `json:"kind"`
	Model    string    `json:"model,omitempty"`
	Used     float64   `json:"used"` // percent, 0-100
	ResetsAt time.Time `json:"resetsAt,omitzero"`
	// Forecast is filled in by list, from the history.
	Forecast *usageForecast `json:"forecast,omitempty"`
}

// usageReport is a service's last reading.
type usageReport struct {
	Service string        `json:"service"`
	Windows []usageWindow `json:"windows"`
	// At is when Windows were read (zero: never); Sandbox where.
	At      time.Time `json:"at,omitzero"`
	Sandbox string    `json:"sandbox,omitempty"`
	// Code says why the last try failed (the windows are older then):
	// usage_no_sandbox, usage_no_cli, usage_no_token, usage_http, usage_failed.
	Code   string         `json:"code,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// usageService reads one subscription.
type usageService struct {
	id string
	// profile is the provider profile whose placeholder the script uses;
	// without one the script runs in any running sandbox and prints
	// usageNoCLI where its program is missing (usage_no_cli).
	profile string
	script  string
	timeout time.Duration // without a profile
	parse   func(body []byte, now time.Time) ([]usageWindow, error)
}

// The scripts print the body, then the HTTP status on a line of its own,
// or usageNoToken when the provider's variable is missing.
const (
	usageNoToken = "iwato-no-token"
	usageNoCLI   = "iwato-no-cli"
)

var usageServices = []usageService{
	{id: "claude", profile: claudeSubscriptionProfileID, parse: parseClaudeUsage, script: `[ -n "${` + claudeOAuthCredentialKey + `-}" ] || { echo ` + usageNoToken + `; exit 0; }
exec curl -sS --max-time 20 -w '\n%{http_code}' -H "Authorization: Bearer $` + claudeOAuthCredentialKey + `" -H 'anthropic-beta: oauth-2025-04-20' https://api.anthropic.com/api/oauth/usage`},
	{id: "codex", profile: codexSubscriptionProfileID, parse: parseCodexUsage, script: `[ -n "${` + codexOAuthCredentialKey + `-}" ] && [ -n "${` + codexAccountKey + `-}" ] || { echo ` + usageNoToken + `; exit 0; }
exec curl -sS --max-time 20 -w '\n%{http_code}' -H "Authorization: Bearer $` + codexOAuthCredentialKey + `" -H "chatgpt-account-id: $` + codexAccountKey + `" https://chatgpt.com/backend-api/wham/usage`},
	{id: "gemini", parse: parseGeminiUsage, script: geminiUsageScript, timeout: 2 * time.Minute},
}

// geminiUsageScript runs agy's usage report (`agy -p /usage`, which Google
// allows: docs/adr/0033) with agy's own sign-in, from a temporary folder,
// with its auto-update off and a browser that fails: a sign-in that needs
// the owner must not open a page every 5 minutes (CodexBar #4441), and a
// background run must not download updates (CodexBar #4739). It prints
// agy's JSON and 200.
const geminiUsageScript = `cd "$HOME" 2>/dev/null || exit 0
PATH="$HOME/.local/bin:$PATH"
a=$(mise which agy 2>/dev/null) || a=$(command -v agy) || { echo ` + usageNoCLI + `; exit 0; }
d=$(mktemp -d) || exit 0
trap 'rm -rf "$d"' EXIT
printf '#!/bin/sh\nexit 1\n' >"$d/open" && chmod 700 "$d/open" && ln -s open "$d/xdg-open" && cd "$d" || exit 0
PATH="$d:$PATH" BROWSER="$d/open" AGY_CLI_DISABLE_AUTO_UPDATE=true timeout 100 "$a" -p /usage --output-format json --print-timeout 90s </dev/null 2>/dev/null
printf '\n200\n'`

// scriptRunner runs a shell script in a running sandbox as its user and
// returns what it printed (OpenShell, Fake).
type scriptRunner interface {
	RunScript(ctx context.Context, w Sandbox, script string) ([]byte, error)
}

// Readings are refreshed this often while a page is in use, else rarely
// (the tray's tooltip): the endpoints limit how often they are asked.
const (
	usageEvery     = 5 * time.Minute
	usageIdleEvery = 30 * time.Minute
)

type usageMonitor struct {
	mu      sync.Mutex
	reports map[string]usageReport
	tried   map[string]time.Time
	history *usageHistory
}

// list is the last readings, each window with its forecast.
func (m *usageMonitor) list() []usageReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []usageReport{}
	for _, svc := range usageServices {
		r, ok := m.reports[svc.id]
		if !ok {
			continue
		}
		r.Windows = slices.Clone(r.Windows)
		for i, w := range r.Windows {
			if h := windowHours(w.Kind); h > 0 && !w.ResetsAt.IsZero() {
				pts := m.history.series(r.Service, w.Kind, w.Model, w.ResetsAt.Add(-time.Duration(h*float64(time.Hour))))
				r.Windows[i].Forecast = forecast(w, r.At, pts)
			}
		}
		out = append(out, r)
	}
	return out
}

// loop reads each service whose provider exists, every usageEvery while a
// page is in use and every usageIdleEvery otherwise.
func (s *Server) usageLoop(ctx context.Context) {
	for {
		s.readUsage(ctx, false)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// readUsage reads the services due (all with force).
func (s *Server) readUsage(ctx context.Context, force bool) {
	pr, ok := s.rt.(providerRuntime)
	run, ok2 := s.rt.(scriptRunner)
	if !ok || !ok2 {
		return
	}
	if _, ready := s.imagesReady(); !ready {
		return
	}
	every := usageIdleEvery
	if s.presence.active() {
		every = usageEvery
	}
	m := &s.usage
	m.mu.Lock()
	if m.reports == nil {
		m.reports, m.tried = map[string]usageReport{}, map[string]time.Time{}
	}
	due := []usageService{}
	for _, svc := range usageServices {
		if force || time.Since(m.tried[svc.id]) >= every {
			due = append(due, svc)
		}
	}
	m.mu.Unlock()
	if len(due) == 0 {
		return
	}
	lctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	providers, attached, err := pr.ListProviders(lctx)
	cancel()
	if err != nil {
		return
	}
	for _, svc := range due {
		names := []string{}
		for _, p := range providers {
			if svc.profile != "" && providerBase(p) == svc.profile {
				names = append(names, p.Name)
			}
		}
		m.mu.Lock()
		m.tried[svc.id] = time.Now()
		if svc.profile != "" && len(names) == 0 {
			delete(m.reports, svc.id)
			m.mu.Unlock()
			continue
		}
		last := m.reports[svc.id].Sandbox
		m.mu.Unlock()
		r := s.readService(ctx, run, svc, names, attached, last)
		m.mu.Lock()
		old, seen := m.reports[svc.id]
		if r.Code == "usage_no_cli" && !seen {
			// No running sandbox has agy: Gemini is not shown.
			m.mu.Unlock()
			continue
		}
		if r.Code != "" {
			old.Service, old.Code, old.Params = svc.id, r.Code, r.Params
			r = old
		} else {
			m.history.add(r)
		}
		m.reports[svc.id] = r
		m.mu.Unlock()
	}
}

// readService runs the service's script in the first running sandbox with
// one of its providers attached; a service without a profile, in agy's.
func (s *Server) readService(ctx context.Context, run scriptRunner, svc usageService, names []string, attached map[string][]string, last string) usageReport {
	if svc.profile == "" {
		return s.readCLIService(ctx, run, svc, last)
	}
	for _, sb := range s.sandboxList() {
		if !slices.ContainsFunc(attached[sb.Name], func(p string) bool { return slices.Contains(names, p) }) || !s.usageRunning(ctx, sb) {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		out, err := run.RunScript(rctx, sb, svc.script)
		cancel()
		return readServiceOutput(svc, sb.Name, out, err)
	}
	return usageReport{Service: svc.id, Code: "usage_no_sandbox"}
}

// readCLIService reads where the program last answered while that sandbox
// runs and has it: another sandbox's may be signed in to another account.
// Otherwise it tries the running sandboxes until one answers, within one
// overall limit (agy's start is not repeated in every sandbox, and the
// other services' readings wait for this one).
func (s *Server) readCLIService(ctx context.Context, run scriptRunner, svc usageService, last string) usageReport {
	ctx, cancel := context.WithTimeout(ctx, svc.timeout+30*time.Second)
	defer cancel()
	list := s.sandboxList()
	slices.SortStableFunc(list, func(a, b Sandbox) int {
		return boolOrder(b.Name == last) - boolOrder(a.Name == last)
	})
	var failed *usageReport
	for _, sb := range list {
		if !s.usageRunning(ctx, sb) {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, svc.timeout)
		out, err := run.RunScript(rctx, sb, svc.script)
		cancel()
		r := readServiceOutput(svc, sb.Name, out, err)
		switch {
		case r.Code == "", sb.Name == last && r.Code != "usage_no_cli":
			return r
		case err == nil && r.Code != "usage_no_cli" && failed == nil:
			// agy ran there (an exec that failed elsewhere does not show Gemini).
			failed = &r
		}
	}
	if failed != nil {
		return *failed
	}
	return usageReport{Service: svc.id, Code: "usage_no_cli"}
}

func (s *Server) usageRunning(ctx context.Context, sb Sandbox) bool {
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.rt.Status(sctx, sb).State == "running"
}

func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}

// readServiceOutput makes a report of what the script printed in sandbox.
func readServiceOutput(svc usageService, sandbox string, out []byte, err error) usageReport {
	fail := func(code string, params map[string]any) usageReport {
		return usageReport{Service: svc.id, Code: code, Params: params}
	}
	if err != nil {
		log.Printf("usage %s in %s: %v", svc.id, sandbox, english(err))
		return fail("usage_failed", map[string]any{"sandbox": sandbox})
	}
	if string(bytes.TrimSpace(out)) == usageNoCLI {
		return fail("usage_no_cli", nil)
	}
	body, status, err := splitUsageOutput(out)
	switch {
	case err != nil:
		log.Printf("usage %s in %s: %v", svc.id, sandbox, err)
		return fail("usage_failed", map[string]any{"sandbox": sandbox})
	case status == 0:
		return fail("usage_no_token", map[string]any{"sandbox": sandbox})
	case status != http.StatusOK:
		log.Printf("usage %s in %s: HTTP %d", svc.id, sandbox, status)
		return fail("usage_http", map[string]any{"sandbox": sandbox, "status": strconv.Itoa(status)})
	}
	windows, err := svc.parse(body, time.Now())
	if err != nil {
		log.Printf("usage %s in %s: %v", svc.id, sandbox, err)
		return fail("usage_failed", map[string]any{"sandbox": sandbox})
	}
	return usageReport{Service: svc.id, Windows: windows, At: time.Now().UTC(), Sandbox: sandbox}
}

// splitUsageOutput takes the body and the status curl printed after it;
// status 0 is usageNoToken.
func splitUsageOutput(out []byte) ([]byte, int, error) {
	out = bytes.TrimRight(out, "\r\n")
	if string(out) == usageNoToken {
		return nil, 0, nil
	}
	i := bytes.LastIndexByte(out, '\n')
	if i < 0 {
		return nil, 0, fmt.Errorf("unexpected output (%d bytes)", len(out))
	}
	status, err := strconv.Atoi(strings.TrimSpace(string(out[i+1:])))
	if err != nil || status < 100 || status > 599 {
		return nil, 0, fmt.Errorf("unexpected output (%d bytes)", len(out))
	}
	return out[:i], status, nil
}

// parseClaudeUsage reads api.anthropic.com/api/oauth/usage: five_hour,
// seven_day and per-model weekly windows, each {utilization, resets_at}
// (a window may be null), and limits[]'s weekly_scoped rows, the other
// models' weeks ({percent, resets_at, scope.model.display_name}; Claude
// Code's /usage reads them the same way).
func parseClaudeUsage(body []byte, _ time.Time) ([]usageWindow, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	out := []usageWindow{}
	for _, k := range []struct{ key, kind string }{{"five_hour", "5h"}, {"seven_day", "7d"}, {"seven_day_opus", "7d-opus"}, {"seven_day_sonnet", "7d-sonnet"}} {
		var w *struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    string   `json:"resets_at"`
		}
		if json.Unmarshal(raw[k.key], &w) != nil || w == nil || w.Utilization == nil {
			continue
		}
		at, _ := time.Parse(time.RFC3339, w.ResetsAt)
		out = append(out, usageWindow{Kind: k.kind, Used: clampPercent(*w.Utilization), ResetsAt: at.UTC()})
	}
	var limits []struct {
		Kind     string          `json:"kind"`
		Percent  *float64        `json:"percent"`
		ResetsAt json.RawMessage `json:"resets_at"`
		Scope    *struct {
			Model *struct {
				Name string `json:"display_name"`
			} `json:"model"`
		} `json:"scope"`
	}
	_ = json.Unmarshal(raw["limits"], &limits)
	seen := map[string]bool{}
	for _, w := range out {
		seen[strings.TrimPrefix(w.Kind, "7d-")] = true
	}
	for _, l := range limits {
		if l.Kind != "weekly_scoped" || l.Percent == nil || l.Scope == nil || l.Scope.Model == nil {
			continue
		}
		name := strings.TrimSpace(l.Scope.Model.Name)
		if name == "" || len(name) > 40 || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		out = append(out, usageWindow{Kind: "7d-model", Model: name, Used: clampPercent(*l.Percent), ResetsAt: resetTime(l.ResetsAt)})
	}
	if len(out) == 0 {
		return nil, errors.New("no usage windows in the answer")
	}
	return out, nil
}

// resetTime reads a reset given as Unix seconds or RFC 3339 (zero: neither).
func resetTime(v json.RawMessage) time.Time {
	var unix int64
	var text string
	if json.Unmarshal(v, &unix) == nil && unix > 0 {
		return time.Unix(unix, 0).UTC()
	}
	if json.Unmarshal(v, &text) == nil {
		at, _ := time.Parse(time.RFC3339, text)
		return at.UTC()
	}
	return time.Time{}
}

// parseCodexUsage reads chatgpt.com/backend-api/wham/usage: rate_limit's
// primary_window and secondary_window, each {used_percent,
// limit_window_seconds, reset_after_seconds or reset_at} (either may be
// null: weekly-only plans).
func parseCodexUsage(body []byte, now time.Time) ([]usageWindow, error) {
	type window struct {
		UsedPercent       *float64        `json:"used_percent"`
		LimitSeconds      int64           `json:"limit_window_seconds"`
		ResetAfterSeconds *int64          `json:"reset_after_seconds"`
		ResetAt           json.RawMessage `json:"reset_at"`
	}
	var v struct {
		RateLimit struct {
			Primary   *window `json:"primary_window"`
			Secondary *window `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, err
	}
	out := []usageWindow{}
	for _, w := range []*window{v.RateLimit.Primary, v.RateLimit.Secondary} {
		if w == nil || w.UsedPercent == nil {
			continue
		}
		u := usageWindow{Kind: windowKind(w.LimitSeconds), Used: clampPercent(*w.UsedPercent)}
		switch {
		case w.ResetAfterSeconds != nil:
			u.ResetsAt = now.Add(time.Duration(*w.ResetAfterSeconds) * time.Second).UTC()
		default:
			u.ResetsAt = resetTime(w.ResetAt)
		}
		out = append(out, u)
	}
	if len(out) == 0 {
		return nil, errors.New("no usage windows in the answer")
	}
	return out, nil
}

// parseGeminiUsage reads agy's usage report (--output-format json):
// command.data.groups[], each with buckets {window, remaining_fraction,
// reset_time}. The Gemini group is the plan's 5-hour and weekly windows;
// another group (Claude and GPT models) shows once used: an unused
// window's reset is 1970.
func parseGeminiUsage(body []byte, _ time.Time) ([]usageWindow, error) {
	type bucket struct {
		ID        string   `json:"id"`
		Window    string   `json:"window"`
		Remaining *float64 `json:"remaining_fraction"`
		ResetTime string   `json:"reset_time"`
		Disabled  bool     `json:"disabled"`
	}
	var v struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Command struct {
			Data struct {
				Groups []struct {
					Name    string   `json:"name"`
					Buckets []bucket `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if i := bytes.IndexByte(body, '{'); i > 0 {
		body = body[i:]
	}
	// Only the first value: agy may print more after it.
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&v); err != nil {
		return nil, err
	}
	if v.Status != "SUCCESS" {
		msg := []rune(v.Error)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("agy's report: %q %q", v.Status, string(msg))
	}
	var out []usageWindow
	planDone, seen := false, map[[2]string]bool{}
	for _, g := range v.Command.Data.Groups {
		lower := strings.ToLower(g.Name)
		// The first Gemini group is the plan's; another is a row of its own.
		isPlan := !planDone && strings.Contains(lower, "gemini")
		planDone = planDone || isPlan
		name := g.Name
		if n := len(" models"); len(name) > n && strings.EqualFold(name[len(name)-n:], " models") {
			name = name[:len(name)-n]
		}
		name = strings.TrimSpace(name)
		if strings.Contains(lower, "claude") {
			name = "Claude" // Claude and GPT models: the sidebar's column is narrow
		}
		if !isPlan && (name == "" || len(name) > 40) {
			continue
		}
		var group []usageWindow
		for _, b := range g.Buckets {
			kind := ""
			switch w, id := strings.ToLower(b.Window), strings.ToLower(b.ID); {
			case w == "5h" || strings.Contains(id, "5h"):
				kind = "5h"
			case w == "weekly" || strings.Contains(id, "weekly"):
				kind = "7d"
			}
			if b.Disabled || kind == "" {
				continue
			}
			w := usageWindow{Kind: kind}
			if at, err := time.Parse(time.RFC3339, b.ResetTime); err == nil && at.Year() > 2000 {
				w.ResetsAt = at.UTC()
			}
			switch {
			case b.Remaining != nil:
				w.Used = clampPercent((1 - *b.Remaining) * 100)
			case w.ResetsAt.IsZero():
				continue
			default:
				w.Used = 100 // a used-up window's zero fraction may be left out
			}
			if !isPlan {
				if w.Used == 0 && w.ResetsAt.IsZero() {
					continue
				}
				w.Kind, w.Model = kind+"-model", name
			}
			if !seen[[2]string{w.Kind, w.Model}] {
				seen[[2]string{w.Kind, w.Model}] = true
				group = append(group, w)
			}
		}
		// 5 hours before the week, as Claude's and Codex's; the plan first.
		slices.SortStableFunc(group, func(a, b usageWindow) int { return strings.Compare(a.Kind, b.Kind) })
		if isPlan {
			out = append(group, out...)
		} else {
			out = append(out, group...)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no usage windows in the answer")
	}
	return out, nil
}

func windowKind(seconds int64) string {
	switch seconds {
	case 5 * 3600:
		return "5h"
	case 7 * 24 * 3600:
		return "7d"
	}
	return strconv.FormatInt(seconds/3600, 10) + "h"
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return math.Max(0, math.Min(100, v))
}

// handleUsage: GET the readings (the page asks every minute; reading is
// the loop's).
func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	if !s.require(w, r, false) {
		return
	}
	jsonResponse(w, 200, map[string]any{"services": s.usage.list()})
}

// usageSummary is the readings in a line per service, for the tray's
// tooltip: "Claude 5h 62% · 7d 24%".
func (s *Server) usageSummary() string {
	var lines []string
	for _, r := range s.usage.list() {
		if len(r.Windows) == 0 {
			continue
		}
		parts := []string{}
		for _, w := range r.Windows {
			if w.Kind == "5h" || w.Kind == "7d" {
				parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Kind, w.Used))
			}
		}
		if len(parts) == 0 {
			continue
		}
		name := map[string]string{"claude": "Claude", "codex": "Codex", "gemini": "Gemini"}[r.Service]
		lines = append(lines, name+" "+strings.Join(parts, " · "))
	}
	return strings.Join(lines, "\n")
}
