//go:build uitest

package app

import (
	"fmt"
	"strings"
	"testing"
)

// The limits change (absent: kept; 0: none) without a recreate, up to the
// engine's CPUs and memory, and not below the memory in use.
func TestLimitsFake(t *testing.T) {
	s, _ := newTestServer(t)
	s.resources.host.cpus, s.resources.host.memory = fakeHostCPUs, fakeHostMemory
	cookie, csrf := login(t, s)
	set := func(body string, want int, code string, cpus, memory int) {
		t.Helper()
		if res, b := request(t, s, "/api/sandboxes/dev/limits", "POST", body, cookie, csrf); res.StatusCode != want || !strings.Contains(string(b), code) {
			t.Fatalf("%s: %d %s", body, res.StatusCode, b)
		}
		if sb, _ := s.lookupSandbox("dev"); sb.CPUs != cpus || sb.MemoryGiB != memory {
			t.Fatalf("%s: cpus %d, memory %d", body, sb.CPUs, sb.MemoryGiB)
		}
	}
	set(`{"memoryGiB":1}`, 200, "", 0, 1) // stopped: for the next start
	set(`{"memoryGiB":0}`, 200, "", 0, 0)
	if res, b := request(t, s, "/api/sandboxes/dev/start", "POST", `{}`, cookie, csrf); res.StatusCode != 200 {
		t.Fatalf("start: %d %s", res.StatusCode, b)
	}
	set(`{"cpus":4}`, 200, "", 4, 0)
	set(`{"memoryGiB":24}`, 200, "", 4, 24)
	set(`{"cpus":2,"memoryGiB":1}`, 409, "memory_in_use", 4, 24)
	set(`{"cpus":-1}`, 400, "cpus_invalid", 4, 24)
	set(fmt.Sprintf(`{"cpus":%d}`, fakeHostCPUs+1), 400, "cpus_invalid", 4, 24)
	set(fmt.Sprintf(`{"memoryGiB":%d}`, fakeHostMemory>>30+1), 400, "memory_invalid", 4, 24)
	set(`{"cpus":0,"memoryGiB":0}`, 200, "", 0, 0)
	op, _, _ := s.beginOp("dev", "stop")
	set(`{"cpus":3}`, 409, "busy_stop", 0, 0)
	s.endOp("dev", op, nil)
}
