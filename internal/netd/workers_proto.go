package netd

import (
	"encoding/hex"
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
	// Most are the bytes that may be carried in all, 0: any; Carried those Iwato
	// knows to have been.
	Most    int64 `json:"most,omitempty"`
	Carried int64 `json:"carried,omitempty"`
}

// CarriedKey is a rental's own, unlike its worker's name.
func CarriedKey(o worker.Owner) string { return hex.EncodeToString(o.Worker) }

// WorkerView is what the sandbox's agents see of its workers.
type WorkerView struct {
	Guide      string        `json:"guide,omitempty"` // for an image that does not name it; only in the answer: an older netd refuses a state with it
	Left       string        `json:"budget_left"`     // in text: an older netd takes no other type
	MostAtOnce int           `json:"most_workers"`
	MostHours  float64       `json:"most_hours"`
	Images     []WorkerImage `json:"images"`
	Workers    []WorkerShown `json:"workers"`
	Ended      []WorkerEnded `json:"ended,omitempty"`
}

// WorkerEnded is one that ended lately without being returned.
type WorkerEnded struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	Why  string    `json:"why"`
	WorkerOffer
}

// WorkerOffer is a machine to choose. What a source does not tell is left out.
type WorkerOffer struct {
	Offer         string `json:"offer,omitempty"` // to rent it by
	Source        string `json:"source"`
	Kind          string `json:"kind"`
	Country       string `json:"country,omitempty"`
	HourlyCost    string `json:"hourly_cost"`
	Traffic       string `json:"traffic_cost_per_gb"`
	Expected      string `json:"expected_cost,omitempty"` // for the hours and the traffic asked for
	CPUs          int    `json:"cpus,omitempty"`
	MemoryGiB     int    `json:"memory_gib,omitempty"`
	DiskGiB       int    `json:"disk_gib,omitempty"`
	GPUs          int    `json:"gpus,omitempty"`
	GPUModel      string `json:"gpu_model,omitempty"`
	GPUMemory     int    `json:"gpu_memory_gib,omitempty"`
	Interruptible bool   `json:"interruptible,omitempty"`
	rent.Known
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
	Source        string    `json:"source"`
	Country       string    `json:"country,omitempty"`
	Tier          string    `json:"tier,omitempty"`
	// Of the traffic, when it is counted.
	TrafficGB float64 `json:"traffic_gb,omitempty"`
	CarriedGB float64 `json:"traffic_used_gb,omitempty"`
	// Measured once, when it was reached first.
	RoundTrip int     `json:"round_trip_ms,omitempty"`
	Upload    float64 `json:"upload_mb_per_s,omitempty"`
	// Connections that broke since Iwato's network part started.
	Breaks    int          `json:"breaks,omitempty"`
	LastBreak *WorkerBreak `json:"last_break,omitempty"`
}

type WorkerBreak struct {
	At  time.Time `json:"at"`
	Why string    `json:"why"`
}

const (
	AskOffers = "offers"
	AskRent   = "rent"
	AskExtend = "extend"
	AskReturn = "return"
)

// WorkerWish is what an agent asks to rent.
type WorkerWish struct {
	rent.Need
	Offer  string  `json:"offer,omitempty"` // one that was listed, instead of a need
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
	Sandbox string        `json:"sandbox"`
	ID      string        `json:"id"`
	Code    string        `json:"code,omitempty"` // of a refusal
	Detail  string        `json:"detail,omitempty"`
	Worker  *WorkerShown  `json:"worker,omitempty"`
	Offers  []WorkerOffer `json:"offers,omitempty"`
}
