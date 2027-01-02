// Package native runs the containers of the native runtime (ADR 0052) with the
// engine's CLI: iwato-netd, which carries every sandbox's network, and the
// sandboxes.
package native

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"iwato/internal/runtimeinstall"
)

// RoleLabel tells the runtime's containers and volumes from an Iwato's others.
const RoleLabel = "iwato.role"

// ownerLabel marks what one Iwato made (its config's Instance).
const (
	ownerLabel = "iwato.owner"
	roleNetd   = "netd"
	roleBox    = "sandbox"
	roleAdopt  = "adopt"
	nameLabel  = "iwato.sandbox"
)

type Options struct {
	Run runtimeinstall.Runner
	// Command is a command of the engine's CLI, to be started: what stays open.
	Command func(args ...string) *exec.Cmd
	Docker  bool // not WSLc
	Prefix  string
	Owner   string
	// Image is one Iwato publishes, present in the engine: netd's container and
	// the installer's are of it, and run nothing it has.
	Image string
	Dir   string // on the host, for the key of netd's files
	// The binaries for Linux (internal/termbin).
	InitBinary, NetdBinary []byte
}

type Runtime struct {
	Options

	changing sync.Mutex // one change of netd's containers or state at a time
	retired  bool       // the other netds were told to stop; under changing

	mu      sync.Mutex
	netd    string   // the container new connections go to
	old     []string // those that finish theirs
	bridges map[bridgeKey]*bridge
	lines   map[string][]*line // unused ones, by netd

	dial func(id string) (io.ReadWriteCloser, error) // exec
}

func New(o Options) *Runtime {
	r := &Runtime{Options: o, bridges: map[bridgeKey]*bridge{}, lines: map[string][]*line{}}
	r.dial = r.exec
	return r
}

func (r *Runtime) runtimeVolume() string { return r.Prefix + "-runtime" }
func (r *Runtime) channelVolume() string { return r.Prefix + "-channel" }
func (r *Runtime) stateVolume() string   { return r.Prefix + "-netd" }

// Install readies the volumes, and iwato-init for the next start of each
// sandbox.
func (r *Runtime) Install(ctx context.Context) error {
	if len(r.InitBinary) == 0 || len(r.NetdBinary) == 0 {
		return errors.New("this build of Iwato has no iwato-init and iwato-netd (scripts/build-exe.sh)")
	}
	for _, v := range []string{r.runtimeVolume(), r.channelVolume(), r.stateVolume()} {
		if err := r.ensureVolume(ctx, v); err != nil {
			return err
		}
	}
	// One that an Iwato left when it ended holds a home.
	left, err := r.containers(ctx, roleAdopt)
	if err != nil {
		return err
	}
	for _, c := range left {
		if err := r.remove(ctx, c.ID); err != nil {
			return err
		}
	}
	return r.runtime().Install(ctx, r.Run)
}

func (r *Runtime) runtime() runtimeinstall.Runtime {
	return runtimeinstall.Runtime{Volume: r.runtimeVolume(), Image: r.Image, Binary: r.InitBinary}
}

// Adopt gives the user uid what the owner of a volume has in it, before a sandbox
// of that user starts with it.
func (r *Runtime) Adopt(ctx context.Context, volume string, uid int) error {
	return r.runtime().Adopt(ctx, r.Run, volume, uid, "--label", ownerLabel+"="+r.Owner, "--label", RoleLabel+"="+roleAdopt)
}

// ensureVolume makes a volume of ours, or checks that it is.
func (r *Runtime) ensureVolume(ctx context.Context, name string) error {
	var found struct{ Labels map[string]string }
	ok, err := r.inspect(ctx, "volume", name, &found)
	if err != nil {
		return err
	}
	if !ok {
		_, err := r.Run.Run(ctx, nil, "volume", "create", "--label", ownerLabel+"="+r.Owner, "--label", RoleLabel+"=runtime", name)
		return err
	}
	if found.Labels[ownerLabel] != r.Owner {
		return fmt.Errorf("the volume %s is not this Iwato's", name)
	}
	return nil
}

// inspect fills v, unless there is none of that name.
func (r *Runtime) inspect(ctx context.Context, kind, name string, v any) (ok bool, err error) {
	out, err := r.Run.Run(ctx, nil, kind, "inspect", "--format", "json", name)
	missing := ""
	if err != nil {
		missing = strings.ToLower(err.Error())
	}
	if strings.Contains(missing, "no such "+kind) { // WSLc's too, when removed since it was listed
		return false, nil
	}
	var list []json.RawMessage
	if jerr := json.Unmarshal(out, &list); jerr != nil {
		if err != nil {
			return false, err
		}
		return false, fmt.Errorf("inspecting %s %s: %w", kind, name, jerr)
	}
	// None is [] and status 1. Docker prints that also when it does not reach
	// its engine.
	var ee *exec.ExitError
	if len(list) == 0 && errors.As(err, &ee) && ee.ExitCode() == 1 && (!r.Docker || strings.Contains(missing, "not found")) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(list) != 1 {
		return false, fmt.Errorf("inspecting %s %s: %d answers", kind, name, len(list))
	}
	return true, json.Unmarshal(list[0], v)
}

type container struct {
	ID     string `json:"Id"`
	Name   string
	Image  string // its ID
	Config struct{ Labels map[string]string }
	Labels map[string]string // WSLc's
	State  struct {
		Running  bool
		ExitCode int
	}
}

func (c container) label(k string) string {
	if v, ok := c.Labels[k]; ok {
		return v
	}
	return c.Config.Labels[k]
}

// containers are ours with a role, whatever their state.
func (r *Runtime) containers(ctx context.Context, role string) ([]container, error) {
	out, err := r.Run.Run(ctx, nil, "container", "list", "--all", "--quiet", "--no-trunc", "--filter", "label="+ownerLabel+"="+r.Owner, "--filter", "label="+RoleLabel+"="+role)
	if err != nil {
		return nil, err
	}
	var cs []container
	for _, id := range strings.Fields(string(out)) {
		var c container
		ok, err := r.inspect(ctx, "container", id, &c)
		if err != nil {
			return nil, err
		}
		if ok && c.label(ownerLabel) == r.Owner && c.label(RoleLabel) == role {
			cs = append(cs, c)
		}
	}
	return cs, nil
}

// create makes a container and returns its ID.
func (r *Runtime) create(ctx context.Context, name, role string, args ...string) (string, error) {
	out, err := r.Run.Run(ctx, nil, append([]string{"container", "create", "--name", name, "--label", ownerLabel + "=" + r.Owner, "--label", RoleLabel + "=" + role,
		"--user", "0:0", "--workdir", "/", "--no-healthcheck", "--stop-signal", "SIGTERM"}, args...)...)
	if err != nil {
		return "", err
	}
	lines := strings.Fields(string(out))
	if len(lines) == 0 {
		return "", errors.New("container create printed no ID")
	}
	return lines[len(lines)-1], nil
}

func (r *Runtime) remove(ctx context.Context, id string) error {
	_, err := r.Run.Run(ctx, nil, "container", "remove", "--force", id)
	return err
}

// asUser is an exec's user.
func asUser(id int) string { return fmt.Sprintf("%d:%d", id, id) }

func mount(volume string, readonly bool, target string) string {
	m := "type=volume,source=" + volume + ",target=" + target
	if readonly {
		m += ",readonly"
	}
	return m
}

// program is an archive with one binary for the container's root folder.
func program(name string, b []byte) ([]byte, error) {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
		return nil, err
	}
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	err := w.Close()
	return out.Bytes(), err
}
