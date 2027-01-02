//go:build uitest

package app

import (
	"strings"
	"testing"
)

func TestWorkersAPIFake(t *testing.T) {
	s, _ := newTestServer(t)
	cookie, csrf := login(t, s)
	call := func(path, method, body string, want int, has string) string {
		t.Helper()
		res, b := request(t, s, path, method, body, cookie, csrf)
		if res.StatusCode != want || !strings.Contains(string(b), has) {
			t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, b)
		}
		return string(b)
	}
	const workers = "/api/sandboxes/dev/workers"
	call("/api/worker-sources", "POST", `{"source":"runpod","key":"bad"}`, 400, "worker_key_refused")
	call("/api/worker-sources", "POST", `{"source":"runpod","key":"rp-key"}`, 200, "ok")
	if b := call("/api/worker-sources", "GET", "", 200, `{"name":"runpod","set":true}`); strings.Contains(b, "rp-key") {
		t.Error("the key is sent back")
	}
	call(workers+"/budget", "POST", `{"dollars":{"runpod":5},"workers":0,"hours":2}`, 400, "worker_budget_invalid")
	call(workers+"/budget", "POST", `{"dollars":{"ec2":5},"workers":1,"hours":2}`, 400, "worker_budget_invalid")
	call(workers+"/budget", "POST", `{"dollars":{"runpod":5},"workers":2,"hours":2}`, 200, `"left":4.49`) // the fake's agent rents one at once
	call("/api/worker-sources", "POST", `{"source":"runpod","key":""}`, 400, "worker_source_used")
	call(workers+"/return", "POST", `{"name":"worker-1"}`, 200, `"state":"ending"`)
	call(workers+"/budget", "POST", `{"dollars":{"runpod":0},"workers":0,"hours":0}`, 200, `"spent":0`)
}
