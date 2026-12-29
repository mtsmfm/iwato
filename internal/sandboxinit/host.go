package sandboxinit

// The runtime's own users, in every container (ADR 0052).
const (
	NetdID   = 64640
	RelayID  = 64641
	BridgeID = 64642
)

// RuntimeDir is where a sandbox has the runtime volume, read-only.
const RuntimeDir = "/.iwato"

// InitPath is iwato-init as the running sandbox started it.
const InitPath = "/run/iwato/init"

// ConfigPath is what Iwato puts in the container before each start, for root
// alone (0400). Without it the sandbox has no network.
const ConfigPath = "/etc/iwato-init.json"

// Config is the sandbox's side of its connection to netd.
type Config struct {
	Sandbox string `json:"sandbox"` // its id
	Secret  string `json:"secret"`  // tells netd that it is this sandbox
	CA      string `json:"ca"`      // the certificate netd's TLS inspection signs with, in PEM
	// The limits of the sandbox's programs together; 0 is none.
	CPUs      int `json:"cpus,omitempty"`
	MemoryGiB int `json:"memory_gib,omitempty"`
}

// BoxGroup is the cgroup of the sandbox's programs, in its container.
const BoxGroup = "/sys/fs/cgroup/box"

// LimitsAnswer is what iwato-init limits prints.
type LimitsAnswer struct {
	// InUse is the memory in use, in bytes, when the limit is below it: the
	// memory limit stays as it was.
	InUse uint64 `json:"in_use,omitempty"`
}
