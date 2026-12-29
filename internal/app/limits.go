package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// limitsRuntime changes a running sandbox's CPU and memory limits without a
// restart (internal/sandboxinit's limits.go), and saves them. No start comes
// between the two.
type limitsRuntime interface {
	SetLimits(ctx context.Context, sb Sandbox, cpus, memoryGiB int, save func() error) error
}

func errMemoryInUse(used uint64) error {
	gib := strconv.FormatFloat(float64(used)/(1<<30), 'f', 1, 64)
	return errCode("memory_in_use", map[string]any{"used": gib}, fmt.Sprintf("今 %s GB 使っているので、それより小さい上限にはできません", gib))
}

// handleLimits: POST /api/sandboxes/NAME/limits {cpus, memoryGiB} (absent: as
// it is; 0: no limit) applies them at once, or at the next start.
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
	if kind := s.opKind(sb.Name); kind != "" { // rather than wait for it
		failBusy(w, opBusy[kind])
		return
	}
	cpus, memoryGiB := sb.CPUs, sb.MemoryGiB
	if body.CPUs != nil && *body.CPUs != cpus {
		cpus = *body.CPUs
		if err := s.checkCPUs(cpus); err != nil {
			failErr(w, 400, err)
			return
		}
	}
	if body.MemoryGiB != nil && *body.MemoryGiB != memoryGiB {
		memoryGiB = *body.MemoryGiB
		if err := s.checkMemory(memoryGiB); err != nil {
			failErr(w, 400, err)
			return
		}
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	err := rt.SetLimits(ctx, sb, cpus, memoryGiB, func() error {
		return s.updateSandboxes(func(list []Sandbox) ([]Sandbox, error) {
			if i := slices.IndexFunc(list, func(x Sandbox) bool { return x.Name == sb.Name }); i >= 0 {
				list[i].CPUs, list[i].MemoryGiB = cpus, memoryGiB
			}
			return list, nil
		})
	})
	if ce := (*codedError)(nil); errors.As(err, &ce) {
		failErr(w, 409, err)
		return
	} else if err != nil {
		fail(w, 502, safeCLIError(err))
		return
	}
	jsonResponse(w, 200, map[string]any{"ok": true})
}
