package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUsageForecast(t *testing.T) {
	reset := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	start := reset.Add(-168 * time.Hour)
	at := start.Add(84 * time.Hour) // half the week
	pt := func(h float64, used float64) usagePoint {
		return usagePoint{At: start.Add(time.Duration(h * float64(time.Hour))), Used: used}
	}
	cases := []struct {
		name    string
		used    float64
		pts     []usagePoint
		atReset float64
		full    bool
	}{
		{"even pace, nothing recent: the average", 40, []usagePoint{pt(10, 10), pt(50, 40)}, 80, false},
		{"the last day faster than the average", 40, []usagePoint{pt(10, 10), pt(59, 16)}, 40 + 1*84, true},
		{"before a day has passed: the average", 40, nil, 80, false},
		{"used up", 100, nil, 200, true},
	}
	for _, c := range cases {
		f := forecast(usageWindow{Kind: "7d", Used: c.used, ResetsAt: reset}, at, c.pts)
		if f == nil || f.AtReset != c.atReset || f.FullAt.IsZero() == c.full {
			t.Errorf("%s: %+v, want atReset %v full %v", c.name, f, c.atReset, c.full)
		}
	}
	// 40% in 84 h, then 1%/h over the last day: 100% in 60 h.
	f := forecast(usageWindow{Kind: "7d", Used: 40, ResetsAt: reset}, at, []usagePoint{pt(10, 10), pt(59, 16)})
	if want := at.Add(60 * time.Hour); !f.FullAt.Equal(want) {
		t.Errorf("full at %v, want %v", f.FullAt, want)
	}
	if forecast(usageWindow{Kind: "7d", Used: 40}, at, nil) != nil || forecast(usageWindow{Kind: "weird", Used: 40, ResetsAt: reset}, at, nil) != nil {
		t.Error("a window without a reset or a length has no forecast")
	}
	if got := windowHours("7d-opus") + windowHours("7d-model") + windowHours("12h"); got != 168+168+12 {
		t.Errorf("window hours: %v", got)
	}
}

func TestUsageHistoryFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage-history.jsonl")
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(24 * time.Hour)
	old := `{"at":"` + now.Add(-usageKeep-time.Hour).Format(time.RFC3339) + `","service":"claude","kind":"7d","used":5}` + "\n"
	gone := `{"at":"` + now.Add(-time.Hour).Format(time.RFC3339) + `","service":"gemini","kind":"5h","used":5}` + "\n"
	if err := os.WriteFile(path, []byte(old+"not json\n"+gone), 0600); err != nil {
		t.Fatal(err)
	}
	h := loadUsageHistory(path, now)
	if len(h.points) != 0 {
		t.Fatalf("old, broken and no longer read lines kept: %+v", h.points)
	}
	read := func(at time.Time, used float64) usageReport {
		return usageReport{Service: "claude", At: at, Windows: []usageWindow{{Kind: "7d", Used: used, ResetsAt: reset}}}
	}
	h.add(read(now.Add(-2*time.Hour), 10))
	h.add(read(now.Add(-time.Hour), 10)) // unchanged: not kept
	h.add(read(now, 12.04))
	again := loadUsageHistory(path, now)
	got := again.series("claude", "7d", "", now.Add(-3*time.Hour))
	if len(got) != 2 || got[0].Used != 10 || got[1].Used != 12 {
		t.Fatalf("after reload: %+v", got)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "not json") {
		t.Error("the broken line was not dropped from the file")
	}
	again.clear()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("clear leaves the file")
	}
}
