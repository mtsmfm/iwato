//go:build uitest

package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"iwato/internal/native"
)

// The fake's resources: statsScript's and duScript's output, made up and
// moving with the clock, so the page parses what a real sandbox gives.
const (
	fakeHostCPUs   = 16
	fakeHostMemory = 32 << 30
	fakeGPUMemory  = 16 << 30
)

func (d *Fake) running(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.started[name]
}

func fakeMemory(sb Sandbox) uint64 {
	t := float64(time.Now().UnixMilli()) / 1000
	return uint64(2.5*(1<<30) + 1.2*(1<<30)*(1+math.Sin(t/40+float64(len(sb.Name)))))
}

// setMemoryLimit is called under mu.
func (d *Fake) setMemoryLimit(sb Sandbox) {
	if d.memoryLimit == nil {
		d.memoryLimit = map[string]int{}
	}
	d.memoryLimit[sb.Name] = sb.MemoryGiB
}

func (d *Fake) ApplyLimits(_ context.Context, sb Sandbox) (native.LimitsResult, error) {
	done := native.LimitsResult{Running: d.running(sb.Name)}
	if used := fakeMemory(sb); done.Running && sb.MemoryGiB > 0 && used > uint64(sb.MemoryGiB)<<30 {
		done.MemoryInUse = used
	} else {
		d.mu.Lock()
		d.setMemoryLimit(sb)
		d.mu.Unlock()
	}
	return done, nil
}

func (d *Fake) ResourceStats(_ context.Context, sb Sandbox) (string, error) {
	if !d.running(sb.Name) {
		return "", errors.New("not running")
	}
	t := float64(time.Now().UnixMilli()) / 1000
	seed := float64(len(sb.Name))
	// CPU around 40% of the limit, 8 cores without one (the usage is the
	// integral of that load).
	cores := 8
	if sb.CPUs > 0 {
		cores = sb.CPUs
	}
	load := (3.2*t + 1.6*math.Sin(t/7+seed)*7) * float64(cores) / 8
	used := fakeMemory(sb)
	var b strings.Builder
	fmt.Fprintf(&b, "== cpu.stat\nusage_usec %d\nuser_usec 1\n== cpu.max\n%d 100000\n", uint64(load*1e6), cores*100000)
	limit := uint64(8 << 30)
	d.mu.Lock()
	gib := d.memoryLimit[sb.Name]
	d.mu.Unlock()
	if gib > 0 {
		limit = uint64(gib) << 30
	}
	fmt.Fprintf(&b, "== memory.current\n%d\n== memory.max\n%d\n", used+(900<<20), limit)
	fmt.Fprintf(&b, "== memory.stat\nanon %d\nfile %d\ninactive_file %d\n", used-(300<<20), uint64(1200<<20), uint64(900<<20))
	fmt.Fprintf(&b, "== meminfo\nMemTotal:       %d kB\n== cpus\n%d\n", fakeHostMemory>>10, fakeHostCPUs)
	if sb.GPU {
		gpu := 9000 + 4000*(1+math.Sin(t/30))/2
		fmt.Fprintf(&b, "== gpu\n%d, %d, %d\n== gpu-apps\n1234, [N/A]\n", int(gpu), fakeGPUMemory>>20, int(50+40*math.Sin(t/9)))
	}
	return b.String(), nil
}

func (d *Fake) HomeUsage(_ context.Context, sb Sandbox) (string, error) {
	if !d.running(sb.Name) {
		return "", errors.New("not running")
	}
	const g = 1 << 20 // KiB per GiB
	lines := []struct {
		kib  int
		path string
	}{
		{24 * g, ""}, {12 * g, "/work"}, {11 * g, "/work/iwato"}, {8 * g, "/.cache"}, {6 * g, "/.cache/go-build"},
		{3 * g, "/.local"}, {3 * g, "/.local/share"}, {3 * g, "/.local/share/mise"}, {g, "/.claude"}, {g / 2, "/.npm"},
	}
	var b strings.Builder
	for _, l := range lines {
		fmt.Fprintf(&b, "%d\t%s%s\n", l.kib, homeDir, l.path)
	}
	return b.String(), nil
}
