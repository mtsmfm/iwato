package app

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strconv"
	"time"

	"iwato/internal/native"
)

// limitsRuntime applies the configuration's CPU and memory limits to a running
// sandbox, without a restart (internal/sandboxinit's limits.go).
type limitsRuntime interface {
	ApplyLimits(ctx context.Context, sb Sandbox) (native.LimitsResult, error)
}

// handleLimits: POST /api/sandboxes/NAME/limits {cpus, memoryGiB} (absent: as
// it is; 0: no limit) saves them, then applies them at once. What cannot be is
// for the next start; "later" says why: stopped, memory_in_use (with "used", in
// GB; the CPU limit is applied) or failed.
func (s *Server) handleLimits(w http.ResponseWriter, r *http.Request, parts []string) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	sb, ok := s.sandboxFor(w, parts, 2)
	if !ok || !s.require(w, r, true) {
		return
	}
	var body struct {
		CPUs      *int `json:"cpus"`
		MemoryGiB *int `json:"memoryGiB"`
	}
	if decode(w, r, &body) != nil {
		fail(w, 400, "invalid request")
		return
	}
	rt, ok := s.rt.(limitsRuntime)
	if !ok {
		fail(w, 501, "limits unavailable")
		return
	}
	if body.CPUs != nil && *body.CPUs != sb.CPUs {
		if err := s.checkCPUs(*body.CPUs); err != nil {
			failErr(w, 400, err)
			return
		}
	}
	if body.MemoryGiB != nil && *body.MemoryGiB != sb.MemoryGiB {
		if err := s.checkMemory(*body.MemoryGiB); err != nil {
			failErr(w, 400, err)
			return
		}
	}
	err := s.updateSandboxes(func(list []Sandbox) ([]Sandbox, error) {
		if i := slices.IndexFunc(list, func(x Sandbox) bool { return x.Name == sb.Name }); i >= 0 {
			if body.CPUs != nil {
				list[i].CPUs = *body.CPUs
			}
			if body.MemoryGiB != nil {
				list[i].MemoryGiB = *body.MemoryGiB
			}
			sb = list[i]
		}
		return list, nil
	})
	if err != nil {
		failErr(w, 500, err)
		return
	}
	answer := map[string]any{"ok": true}
	if s.opKind(sb.Name) != "" { // a start can take minutes: do not wait for it
		answer["later"] = "failed"
		jsonResponse(w, 200, answer)
		return
	}
	ctx, cancel := timeout(s.ctx, time.Minute) // also when the page is closed
	defer cancel()
	switch done, err := rt.ApplyLimits(ctx, sb); {
	case err != nil:
		log.Printf("sandbox %s: its limits are for the next start: %v", sb.Name, english(err))
		answer["later"] = "failed"
	case !done.Running:
		answer["later"] = "stopped"
	case done.MemoryInUse > 0:
		answer["later"], answer["used"] = "memory_in_use", strconv.FormatFloat(float64(done.MemoryInUse)/(1<<30), 'f', 1, 64)
	}
	jsonResponse(w, 200, answer)
}
