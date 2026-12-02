package main

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"
)

func TestParseUsage(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	c, err := parseClaudeUsage([]byte(`{"five_hour":{"utilization":42.7,"resets_at":"2026-11-11T13:30:00+00:00"},"seven_day":{"utilization":18,"resets_at":"2026-11-14T00:00:00Z"},"seven_day_opus":null,"extra_usage":{"is_enabled":false}}`), now)
	if err != nil || len(c) != 2 || c[0].Kind != "5h" || c[0].Used != 42.7 || !c[0].ResetsAt.Equal(now.Add(90*time.Minute)) || c[1].Kind != "7d" {
		t.Fatalf("claude: %+v %v", c, err)
	}
	// Other models' weeks are rows of limits[]; one a fixed key has is not repeated.
	c, err = parseClaudeUsage([]byte(`{"five_hour":null,"seven_day":{"utilization":52,"resets_at":"2026-11-13T18:00:00.848550+00:00"},"seven_day_opus":{"utilization":5,"resets_at":null},"limits":[{"kind":"weekly_all","percent":52},{"kind":"weekly_scoped","percent":74,"resets_at":"2026-11-13T17:59:00Z","scope":{"model":{"display_name":"Fable"}}},{"kind":"weekly_scoped","percent":5,"scope":{"model":{"display_name":"Opus"}}},{"kind":"weekly_scoped","percent":1,"scope":{"surface":{"display_name":"x"}}}]}`), now)
	if err != nil || len(c) != 3 || c[0].Kind != "7d" || c[0].ResetsAt.IsZero() || c[1].Kind != "7d-opus" || c[2].Kind != "7d-model" || c[2].Model != "Fable" || c[2].Used != 74 || c[2].ResetsAt.Hour() != 17 {
		t.Fatalf("claude limits: %+v %v", c, err)
	}
	x, err := parseCodexUsage([]byte(`{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":3,"limit_window_seconds":18000,"reset_after_seconds":600},"secondary_window":{"used_percent":88.5,"limit_window_seconds":604800,"reset_at":1794830400}}}`), now)
	if err != nil || len(x) != 2 || x[0].Kind != "5h" || !x[0].ResetsAt.Equal(now.Add(10*time.Minute)) || x[1].Kind != "7d" || x[1].Used != 88.5 || x[1].ResetsAt.Unix() != 1794830400 {
		t.Fatalf("codex: %+v %v", x, err)
	}
	// A weekly-only plan has no primary window.
	if x, err := parseCodexUsage([]byte(`{"rate_limit":{"primary_window":null,"secondary_window":{"used_percent":10,"limit_window_seconds":604800}}}`), now); err != nil || len(x) != 1 || x[0].Kind != "7d" {
		t.Fatalf("weekly only: %+v %v", x, err)
	}
	// Gemini: agy's report. An unused group (reset 1970) is left out; a used
	// one is a row of its own.
	g, err := parseGeminiUsage([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.87,"reset_time":"2026-12-08T08:59:00Z"},{"id":"gemini-5h","window":"5h","remaining_fraction":0.84,"reset_time":"2026-12-02T04:32:00Z"}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},{"id":"3p-5h","window":"5h","remaining_fraction":0.75,"reset_time":"2026-12-02T05:00:00Z"}]}]}}}`), now)
	if err != nil || len(g) != 3 || g[0].Kind != "5h" || g[1].Kind != "7d" || math.Round(g[1].Used) != 13 || g[1].ResetsAt.Day() != 8 || g[2].Kind != "5h-model" || g[2].Model != "Claude" || g[2].Used != 25 {
		t.Fatalf("gemini: %+v %v", g, err)
	}
	// A second Gemini group is a row of its own; a name whose lower case is
	// longer in bytes does not panic.
	g, err = parseGeminiUsage([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.6,"reset_time":"2026-12-02T04:00:00Z"}]},{"name":"Gemini Flash Models","buckets":[{"window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-02T04:00:00Z"}]},{"name":"İ","buckets":[{"window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`), now)
	if err != nil || len(g) != 2 || g[0].Kind != "5h" || g[1].Kind != "5h-model" || g[1].Model != "Gemini Flash" {
		t.Fatalf("gemini groups: %+v %v", g, err)
	}
	// Text after the answer is ignored; a used-up window may have no fraction.
	g, err = parseGeminiUsage([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","reset_time":"2026-12-02T04:00:00Z"},{"window":"weekly"}]}]}}}`+"\nUpdate available\n"), now)
	if err != nil || len(g) != 1 || g[0].Used != 100 {
		t.Fatalf("gemini used up: %+v %v", g, err)
	}
	// The plan's group is the first Gemini one, even without a window.
	g, err = parseGeminiUsage([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","disabled":true}]},{"name":"Gemini Flash Models","buckets":[{"window":"5h","remaining_fraction":0.9,"reset_time":"2026-12-02T04:00:00Z"}]}]}}}`), now)
	if err != nil || len(g) != 1 || g[0].Kind != "5h-model" {
		t.Fatalf("gemini plan: %+v %v", g, err)
	}
	if _, err := parseGeminiUsage([]byte(`{"status":"ERROR","error":"not signed in"}`), now); err == nil {
		t.Fatal("agy's failed report")
	}
	if r := readServiceOutput(usageService{id: "gemini"}, "dev", []byte(usageNoCLI+"\n"), nil); r.Code != "usage_no_cli" {
		t.Fatalf("no agy: %+v", r)
	}
	if _, err := parseClaudeUsage([]byte(`{"error":"x"}`), now); err == nil {
		t.Fatal("an answer without windows")
	}
	for out, want := range map[string]int{"{\"a\":1}\n200": 200, "{}\n401\n": 401, usageNoToken + "\n": 0} {
		if _, status, err := splitUsageOutput([]byte(out)); err != nil || status != want {
			t.Errorf("%q: %d %v", out, status, err)
		}
	}
	if _, _, err := splitUsageOutput([]byte("sh: curl: not found")); err == nil {
		t.Error("an error message is not a status")
	}
}

type usageStub struct {
	Runtime
	stopped string
	out     map[string]string // sandbox → what the script prints
	ran     []string
}

func (u *usageStub) Status(_ context.Context, sb Sandbox) Status {
	if sb.Name == u.stopped {
		return Status{State: "stopped"}
	}
	return Status{State: "running"}
}

func (u *usageStub) RunScript(_ context.Context, sb Sandbox, _ string) ([]byte, error) {
	u.ran = append(u.ran, sb.Name)
	return []byte(u.out[sb.Name]), nil
}

// Gemini stays in the sandbox last read while it runs and has agy (another
// may be signed in to another account), and otherwise moves on.
func TestReadCLIService(t *testing.T) {
	ok := `{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.5}]}]}}}` + "\n200\n"
	bad := `{"status":"ERROR","error":"sign in"}` + "\n200\n"
	svc := usageService{id: "gemini", parse: parseGeminiUsage, timeout: time.Second}
	for _, c := range []struct {
		name, stopped, last, want, code string
		out                             map[string]string
		ran                             []string
	}{
		{name: "last fails: no other account", last: "b", out: map[string]string{"a": ok, "b": bad}, code: "usage_failed", ran: []string{"b"}},
		{name: "last stopped", stopped: "b", last: "b", out: map[string]string{"a": bad, "b": ok, "c": ok}, want: "c", ran: []string{"a", "c"}},
		{name: "last without agy", last: "a", out: map[string]string{"a": usageNoCLI, "b": ok}, want: "b", ran: []string{"a", "b"}},
		{name: "none has agy", out: map[string]string{"a": usageNoCLI, "b": usageNoCLI, "c": usageNoCLI}, code: "usage_no_cli", ran: []string{"a", "b", "c"}},
	} {
		u := &usageStub{stopped: c.stopped, out: c.out}
		s := &Server{rt: u, config: Config{Sandboxes: []Sandbox{{Name: "a"}, {Name: "b"}, {Name: "c"}}}}
		r := s.readCLIService(context.Background(), u, svc, c.last)
		if r.Sandbox != c.want || r.Code != c.code || !slices.Equal(u.ran, c.ran) {
			t.Errorf("%s: %+v, ran %v", c.name, r, u.ran)
		}
	}
}
