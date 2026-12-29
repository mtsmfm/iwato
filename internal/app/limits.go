package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
)

// limitsRuntime changes a running sandbox's CPU and memory limits without a
// restart (internal/sandboxinit's limits.go).
type limitsRuntime interface {
	SetLimits(ctx context.Context, sb Sandbox, cpus, memoryGiB int) error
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
	op, _, busy := s.beginOp(sb.Name, "limits")
	if busy != "" {
		failBusy(w, busy)
		return
	}
	var err error
	defer func() { s.endOp(sb.Name, op, err) }()
	if sb, ok = s.lookupSandbox(sb.Name); !ok {
		fail(w, 404, "unknown sandbox")
		return
	}
	cpus, memoryGiB := sb.CPUs, sb.MemoryGiB
	if body.CPUs != nil && *body.CPUs != cpus {
		cpus = *body.CPUs
		if err = s.checkCPUs(cpus); err != nil {
			failErr(w, 400, err)
			return
		}
	}
	if body.MemoryGiB != nil && *body.MemoryGiB != memoryGiB {
		memoryGiB = *body.MemoryGiB
		if err = s.checkMemory(memoryGiB); err != nil {
			failErr(w, 400, err)
			return
		}
	}
	if err = rt.SetLimits(op.ctx, sb, cpus, memoryGiB); err != nil {
		if ce := (*codedError)(nil); errors.As(err, &ce) {
			failErr(w, 409, err)
		} else {
			fail(w, 502, safeCLIError(err))
		}
		return
	}
	err = s.updateSandboxes(func(list []Sandbox) ([]Sandbox, error) {
		if i := slices.IndexFunc(list, func(x Sandbox) bool { return x.Name == sb.Name }); i >= 0 {
			list[i].CPUs, list[i].MemoryGiB = cpus, memoryGiB
		}
		return list, nil
	})
	if err != nil {
		failErr(w, 500, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"ok": true})
}
