package main

import (
	"bytes"
	"cmp"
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

// The subscriptions' usage (docs/adr/0050): Claude's, Codex's and Gemini's
// windows (5 hours, the week), as each service's own CLI reports them, run
// in a sandbox where it is installed and signed in. Iwato holds no token and
// calls no usage endpoint itself.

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
	// usage_no_cli, usage_failed.
	Code   string         `json:"code,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// usageService reads one subscription: script runs its CLI and prints the
// report, or usageNoCLI where the CLI is missing.
type usageService struct {
	id      string
	script  string
	timeout time.Duration
	// parse returns errSignedOut when the CLI has no subscription to report.
	parse func(body []byte, now time.Time) ([]usageWindow, error)
}

const usageNoCLI = "iwato-no-cli"

var errSignedOut = errors.New("the CLI is not signed in to a subscription")

var usageServices = []usageService{
	{id: "claude", parse: parseClaudeUsage, script: claudeUsageScript, timeout: 45 * time.Second},
	{id: "codex", parse: parseCodexUsage, script: codexUsageScript, timeout: 45 * time.Second},
	{id: "gemini", parse: parseGeminiUsage, script: geminiUsageScript, timeout: 2 * time.Minute},
}

// usageScriptHead finds the CLI and enters a temporary folder.
func usageScriptHead(cli string) string {
	return `cd "$HOME" 2>/dev/null || exit 0
PATH="$HOME/.local/bin:$PATH"
a=$(mise which ` + cli + ` 2>/dev/null) || a=$(command -v ` + cli + `) || { echo ` + usageNoCLI + `; exit 0; }
d=$(mktemp -d) || exit 0
trap 'rm -rf "$d"' EXIT
cd "$d" || exit 0
`
}

// usageAskScript writes the request lines to the CLI's stdin and prints the
// first line of its answer that match finds. Stdin stays open until then:
// codex drops a request in progress at its end. The terminals' environment
// (term_env.go) has Claude's scopes and Codex's sign-in.
func usageAskScript(cli, command, match string, requests ...string) string {
	return usageScriptHead(cli) + `[ -r "$HOME/` + termEnvPath + `" ] && . "$HOME/` + termEnvPath + `" 2>/dev/null
mkfifo i o || exit 0
DISABLE_AUTOUPDATER=1 timeout 30 "$a" ` + command + ` <i >o 2>/dev/null &
exec 3>i 4<o
printf '%s\n' ` + shellQuoteAll(requests) + ` >&3
grep -m1 ` + shellQuote(match) + ` <&4
exec 3>&- 4<&-
wait`
}

func shellQuoteAll(list []string) string {
	quoted := make([]string, len(list))
	for i, s := range list {
		quoted[i] = shellQuote(s)
	}
	return strings.Join(quoted, " ")
}

// claudeUsageScript asks Claude Code for the data behind /usage (the Agent
// SDK's get_usage request; no model call). Safe mode keeps the owner's
// hooks, plugins and MCP servers from starting.
var claudeUsageScript = usageAskScript("claude",
	`-p --input-format stream-json --output-format stream-json --verbose --safe-mode --no-session-persistence --tools ""`,
	`"type":"control_response"`,
	`{"type":"control_request","request_id":"iwato","request":{"subtype":"get_usage","skip_behaviors":true}}`)

// codexUsageScript asks Codex's app server for the account's rate limits. The
// auth.json Iwato wrote outlives a detached provider: not signed in.
var codexUsageScript = `if [ -z "${` + codexOAuthCredentialKey + `-}" ] && grep -qsF ` + codexAuthMarker + ` "${CODEX_HOME:-$HOME/.codex}/auth.json"; then echo ` + usageNoCLI + `; exit 0; fi
` + usageAskScript("codex", "app-server", `"id":"iwato"`,
	`{"id":"init","method":"initialize","params":{"clientInfo":{"name":"iwato","version":"1"}}}`,
	`{"method":"initialized"}`,
	`{"id":"iwato","method":"account/rateLimits/read"}`)

// geminiUsageScript runs agy's usage report (`agy -p /usage`, which Google
// allows: docs/adr/0033) with a browser that fails: a sign-in that needs
// the owner must not open a page every 5 minutes (CodexBar #4441), and a
// background run must not download updates (CodexBar #4739).
var geminiUsageScript = usageScriptHead("agy") + `printf '#!/bin/sh\nexit 1\n' >"$d/open" && chmod 700 "$d/open" && ln -s open "$d/xdg-open" || exit 0
PATH="$d:$PATH" BROWSER="$d/open" AGY_CLI_DISABLE_AUTO_UPDATE=true timeout 100 "$a" -p /usage --output-format json --print-timeout 90s </dev/null 2>/dev/null`

// scriptRunner runs a shell script in a running sandbox as its user and
// returns what it printed (OpenShell, Fake).
type scriptRunner interface {
	RunScript(ctx context.Context, w Sandbox, script string) ([]byte, error)
}

// Readings are refreshed this often while a page is in use, else rarely
// (the tray's tooltip): the services limit how often they are asked.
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

// usageLoop reads each service every usageEvery while a page is in use and
// every usageIdleEvery otherwise.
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
	run, ok := s.rt.(scriptRunner)
	if !ok {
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
	for _, svc := range due {
		m.mu.Lock()
		m.tried[svc.id] = time.Now()
		last := m.reports[svc.id].Sandbox
		m.mu.Unlock()
		r := s.readService(ctx, run, svc, last)
		// Without an answer the last reading stays only while its sandbox is
		// stopped: deleted or signed out, its account is gone.
		sb, exists := s.lookupSandbox(last)
		keep := exists && !s.usageRunning(ctx, sb)
		m.mu.Lock()
		old, seen := m.reports[svc.id]
		if r.Code == "usage_no_cli" && !(seen && keep) {
			delete(m.reports, svc.id)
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

// readService reads where the program last answered while that sandbox
// runs and has it: another sandbox's may be signed in to another account.
// Otherwise it tries the running sandboxes until one answers, within one
// overall limit (the other services' readings wait for this one).
func (s *Server) readService(ctx context.Context, run scriptRunner, svc usageService, last string) usageReport {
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
			// The CLI ran there (an exec that failed elsewhere shows nothing).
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
	var windows []usageWindow
	if err == nil {
		if string(bytes.TrimSpace(out)) == usageNoCLI {
			return usageReport{Service: svc.id, Code: "usage_no_cli"}
		}
		windows, err = svc.parse(out, time.Now())
	}
	if errors.Is(err, errSignedOut) {
		return usageReport{Service: svc.id, Code: "usage_no_cli"}
	}
	if err != nil {
		log.Printf("usage %s in %s: %v", svc.id, sandbox, english(err))
		return usageReport{Service: svc.id, Code: "usage_failed", Params: map[string]any{"sandbox": sandbox}}
	}
	return usageReport{Service: svc.id, Windows: windows, At: time.Now().UTC(), Sandbox: sandbox}
}

// parseClaudeUsage reads Claude Code's answer to get_usage: rate_limits has
// five_hour, seven_day and per-model weekly windows, each {utilization,
// resets_at} (a window may be null), and model_scoped[], the other models'
// weeks ({display_name, utilization, resets_at}).
func parseClaudeUsage(body []byte, _ time.Time) ([]usageWindow, error) {
	type window struct {
		Name        string   `json:"display_name"`
		Utilization *float64 `json:"utilization"`
		ResetsAt    string   `json:"resets_at"`
	}
	var v struct {
		Response struct {
			Error    string `json:"error"`
			Response struct {
				Available *bool `json:"rate_limits_available"`
				Limits    struct {
					FiveHour *window  `json:"five_hour"`
					Week     *window  `json:"seven_day"`
					Opus     *window  `json:"seven_day_opus"`
					Sonnet   *window  `json:"seven_day_sonnet"`
					Models   []window `json:"model_scoped"`
				} `json:"rate_limits"`
			} `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, err
	}
	if v.Response.Error != "" {
		return nil, fmt.Errorf("claude's answer: %q", cutText(v.Response.Error))
	}
	r := v.Response.Response
	if r.Available != nil && !*r.Available {
		return nil, errSignedOut
	}
	out, seen := []usageWindow{}, map[string]bool{}
	add := func(kind, model string, w *window) {
		if w == nil || w.Utilization == nil {
			return
		}
		at, _ := time.Parse(time.RFC3339, w.ResetsAt)
		out = append(out, usageWindow{Kind: kind, Model: model, Used: clampPercent(*w.Utilization), ResetsAt: at.UTC()})
		seen[strings.ToLower(cmp.Or(model, strings.TrimPrefix(kind, "7d-")))] = true
	}
	add("5h", "", r.Limits.FiveHour)
	add("7d", "", r.Limits.Week)
	add("7d-opus", "", r.Limits.Opus)
	add("7d-sonnet", "", r.Limits.Sonnet)
	for _, w := range r.Limits.Models {
		name := strings.TrimSpace(w.Name)
		if name != "" && len(name) <= 40 && !seen[strings.ToLower(name)] {
			add("7d-model", name, &w)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no usage windows in the answer")
	}
	return out, nil
}

// parseCodexUsage reads Codex's answer to account/rateLimits/read:
// rateLimits' primary and secondary, each {usedPercent, windowDurationMins,
// resetsAt} (either may be null: weekly-only plans).
func parseCodexUsage(body []byte, _ time.Time) ([]usageWindow, error) {
	type window struct {
		UsedPercent *float64 `json:"usedPercent"`
		Minutes     int64    `json:"windowDurationMins"`
		ResetsAt    int64    `json:"resetsAt"`
	}
	var v struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Result struct {
			RateLimits struct {
				Primary   *window `json:"primary"`
				Secondary *window `json:"secondary"`
			} `json:"rateLimits"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, err
	}
	if msg := v.Error.Message; strings.Contains(msg, "authentication required") {
		return nil, errSignedOut
	} else if msg != "" {
		return nil, fmt.Errorf("codex's answer: %q", cutText(msg))
	}
	out := []usageWindow{}
	for _, w := range []*window{v.Result.RateLimits.Primary, v.Result.RateLimits.Secondary} {
		if w == nil || w.UsedPercent == nil {
			continue
		}
		u := usageWindow{Kind: windowKind(w.Minutes * 60), Used: clampPercent(*w.UsedPercent)}
		if w.ResetsAt > 0 {
			u.ResetsAt = time.Unix(w.ResetsAt, 0).UTC()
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
		return nil, fmt.Errorf("agy's report: %q %q", v.Status, cutText(v.Error))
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

// cutText keeps a CLI's error short for the log.
func cutText(s string) string {
	if r := []rune(s); len(r) > 200 {
		return string(r[:200])
	}
	return s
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
