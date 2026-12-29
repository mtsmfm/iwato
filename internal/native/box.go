package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"iwato/internal/netproto"
	"iwato/internal/runtimeinstall"
	"iwato/internal/sandboxinit"
)

// Box is a sandbox's container. What it is created with stays until it is
// created again.
type Box struct {
	Name  string
	Image string
	UID   int // its user's and group's, of no other sandbox
	Home  string
	// Volumes are the persisted paths', which must exist, by the path.
	Volumes []Volume
	Env     map[string]string
	GPU     bool
}

type Volume struct{ Name, Path string }

type BoxState struct {
	ID       string // "": there is none
	Running  bool
	ExitCode int
	ImageID  string
}

func (r *Runtime) boxName(name string) string { return r.Prefix + "-box-" + name }

const (
	shmSize  = "1g"
	boxStop  = 20 // seconds for the terminals' programs to end
	boxReady = time.Minute
)

func (r *Runtime) CreateBox(ctx context.Context, b Box) error {
	args := []string{"--label", nameLabel + "=" + b.Name, "--network", "none", "--cap-add", "NET_ADMIN", "--cap-add", "SYS_ADMIN", "--cap-add", "SETPCAP", "--shm-size", shmSize, "--stop-timeout", strconv.Itoa(boxStop),
		"--mount", mount(r.runtimeVolume(), true, sandboxinit.RuntimeDir), "--mount", mount(r.channelVolume(), true, netproto.Dir)}
	if r.Docker {
		// iwato-init has limits of its own, which need what these forbid.
		args = append(args, "--cgroupns", "private", "--security-opt", "seccomp=unconfined", "--security-opt", "apparmor=unconfined")
	}
	if b.GPU {
		if r.Docker {
			args = append(args, "--device", "nvidia.com/gpu=all")
		} else {
			args = append(args, "--gpus", "all")
		}
	}
	for k, v := range b.Env {
		args = append(args, "--env", k+"="+v)
	}
	boot := []string{"boot", "-uid", strconv.Itoa(b.UID), "-gid", strconv.Itoa(b.UID), "-home", b.Home}
	for _, v := range b.Volumes {
		args = append(args, "--mount", mount(v.Name, false, v.Path))
		if v.Path != b.Home {
			boot = append(boot, "-writable", v.Path)
		}
	}
	args = append(args, "--entrypoint", sandboxinit.RuntimeDir+"/current/iwato-init", b.Image)
	_, err := r.create(ctx, r.boxName(b.Name), roleBox, append(args, boot...)...)
	return err
}

// StartBox starts the sandbox with the newest iwato-init, and returns once its
// daemon answers.
func (r *Runtime) StartBox(ctx context.Context, name string, c sandboxinit.Config) error {
	s, err := r.Box(ctx, name)
	if err != nil {
		return err
	}
	if s.ID == "" {
		return errors.New("the sandbox has no container")
	}
	if !s.Running {
		if err := runtimeinstall.PutConfig(ctx, r.Run, s.ID, c); err != nil {
			return err
		}
		if _, err = r.Run.Run(ctx, nil, "container", "start", s.ID); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, boxReady)
	defer cancel()
	for {
		_, err := r.Terminals(ctx, name)
		if err == nil {
			return nil
		}
		stopped := false
		if errors.Is(err, ErrStopped) { // or it was asked before the start
			now, ierr := r.Box(ctx, name)
			stopped = ierr == nil && !now.Running
		}
		if ctx.Err() != nil || stopped {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			logs, _ := r.Run.Run(ctx, nil, "container", "logs", "--tail", "20", s.ID)
			return fmt.Errorf("the sandbox does not start: %w: %s", err, strings.TrimSpace(string(logs)))
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// LimitsResult is what SetLimits could do now.
type LimitsResult struct {
	Running bool // else StartBox gives the limits
	// MemoryInUse is the memory in use, in bytes, when the limit is below it: the
	// memory limit stays as it was.
	MemoryInUse uint64
}

// SetLimits changes a running sandbox's limits; 0 is none.
func (r *Runtime) SetLimits(ctx context.Context, name string, cpus, memoryGiB int) (LimitsResult, error) {
	s, err := r.Box(ctx, name)
	if err != nil || !s.Running {
		return LimitsResult{}, err
	}
	out, err := r.Run.Run(ctx, nil, "container", "exec", "--user", asUser(sandboxinit.BridgeID), s.ID, sandboxinit.InitPath, "limits", strconv.Itoa(cpus), strconv.Itoa(memoryGiB))
	if err != nil {
		return LimitsResult{}, err
	}
	var a sandboxinit.LimitsAnswer
	if err := json.Unmarshal(out, &a); err != nil {
		return LimitsResult{}, errAnswer
	}
	return LimitsResult{Running: true, MemoryInUse: a.InUse}, nil
}

func (r *Runtime) StopBox(ctx context.Context, name string) error {
	s, err := r.Box(ctx, name)
	if err != nil || !s.Running {
		return err
	}
	_, err = r.Run.Run(ctx, nil, "container", "stop", "--time", strconv.Itoa(boxStop), s.ID)
	r.closeBridges(name)
	return err
}

// RemoveBox leaves the volumes.
func (r *Runtime) RemoveBox(ctx context.Context, name string) error {
	s, err := r.Box(ctx, name)
	if err != nil || s.ID == "" {
		return err
	}
	defer r.closeBridges(name)
	return r.remove(ctx, s.ID)
}

func (r *Runtime) Box(ctx context.Context, name string) (BoxState, error) {
	var c container
	ok, err := r.inspect(ctx, "container", r.boxName(name), &c)
	if err != nil || !ok {
		return BoxState{}, err
	}
	if c.label(ownerLabel) != r.Owner || c.label(nameLabel) != name {
		return BoxState{}, fmt.Errorf("the container %s is not this Iwato's", r.boxName(name))
	}
	return BoxState{ID: c.ID, Running: c.State.Running, ExitCode: c.State.ExitCode, ImageID: c.Image}, nil
}
