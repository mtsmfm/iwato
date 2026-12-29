package netd

import (
	"net/netip"
	"time"

	"iwato/internal/rent"
	"iwato/internal/worker"
)

// WorkerState is a worker of a sandbox.
type WorkerState struct {
	Name    string         `json:"name"`
	Address netip.AddrPort `json:"address"`
	Owner   worker.Owner   `json:"owner"`
	Ends    time.Time      `json:"ends"` // of the rental
}

// WorkerView is what the sandbox's agents see of its workers: nothing of the
// provider.
type WorkerView struct {
	Left       string        `json:"budget_left"`
	MostAtOnce int           `json:"most_workers"`
	MostHours  float64       `json:"most_hours"`
	Images     []WorkerImage `json:"images"`
	Workers    []WorkerShown `json:"workers"`
}

// WorkerImage is what a worker can start with.
type WorkerImage struct {
	Name string `json:"name"`
	Has  string `json:"has"`
}

const (
	WorkerPreparing   = "preparing"
	WorkerReady       = "ready"
	WorkerUnreachable = "unreachable" // for now: it is tried again
	WorkerEnding      = "ending"
)

type WorkerShown struct {
	Name          string    `json:"name"`
	Host          string    `json:"host"` // for ssh
	State         string    `json:"state"`
	Image         string    `json:"image"`
	CPUs          int       `json:"cpus,omitempty"`
	MemoryGiB     int       `json:"memory_gib,omitempty"`
	DiskGiB       int       `json:"disk_gib,omitempty"`
	GPUs          int       `json:"gpus,omitempty"`
	GPUModel      string    `json:"gpu_model,omitempty"`
	GPUMemory     int       `json:"gpu_memory_gib,omitempty"`
	Interruptible bool      `json:"interruptible,omitempty"`
	Ends          time.Time `json:"ends"`
	HourlyCost    string    `json:"hourly_cost"`
}

const (
	AskRent   = "rent"
	AskExtend = "extend"
	AskReturn = "return"
)

// WorkerWish is what an agent asks to rent.
type WorkerWish struct {
	rent.Need
	Image  string  `json:"image,omitempty"` // a WorkerImage's name
	Hours  float64 `json:"hours"`
	Reason string  `json:"reason"`
}

// WorkerAsk is an agent's request, which waits for WorkerDone.
type WorkerAsk struct {
	ID   string     `json:"id"`
	Kind string     `json:"kind"`
	Name string     `json:"name,omitempty"`
	Rent WorkerWish `json:"rent"`
}

type WorkerDone struct {
	Sandbox string       `json:"sandbox"`
	ID      string       `json:"id"`
	Code    string       `json:"code,omitempty"` // of a refusal
	Detail  string       `json:"detail,omitempty"`
	Worker  *WorkerShown `json:"worker,omitempty"`
}
