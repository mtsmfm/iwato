// Package runtimeinstall puts what a native sandbox starts from (ADR 0052) in
// the engine: iwato-init in the runtime volume, and a sandbox's config in its
// container.
package runtimeinstall

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"iwato/internal/sandboxinit"
)

// Runner runs a command of the engine's CLI, with wslc's arguments.
type Runner interface {
	Run(ctx context.Context, stdin []byte, args ...string) ([]byte, error)
}

// Runtime is iwato-init and the volume it goes to, which must exist.
type Runtime struct {
	Volume string
	// Image is one Iwato publishes, present in the engine. Nothing of it runs,
	// but the engine fills a new volume with what an image has at RuntimeDir.
	Image  string
	Binary []byte // iwato-init for Linux
}

// installWait bounds the installer's run; it writes a few MB.
const installWait = time.Minute

// ID names this binary's version in the volume.
func (r Runtime) ID() string {
	sum := sha256.Sum256(r.Binary)
	return hex.EncodeToString(sum[:8])
}

// Install makes this version the one sandboxes start with. Running ones keep
// theirs.
func (r Runtime) Install(ctx context.Context, run Runner) error {
	return r.runOnce(ctx, run, r.Volume+"-installer", nil, installWait, "install", sandboxinit.RuntimeDir, r.ID())
}

// Collect removes the versions that are neither the current one nor in used,
// the IDs running sandboxes started from.
func (r Runtime) Collect(ctx context.Context, run Runner, used []string) error {
	return r.runOnce(ctx, run, r.Volume+"-installer", nil, installWait, append([]string{"collect", sandboxinit.RuntimeDir}, used...)...)
}

// adoptWait is enough for a home of millions of files.
const adoptWait = time.Hour

// Adopt gives the user uid what the owner of the volume's folder has in it. No
// container may be using it. options are for the container.
func (r Runtime) Adopt(ctx context.Context, run Runner, volume string, uid int, options ...string) error {
	const dir = "/adopt"
	return r.runOnce(ctx, run, volume+"-adopt", append(options, "--mount", "type=volume,source="+volume+",target="+dir), adoptWait, "adopt", dir, strconv.Itoa(uid))
}

// runOnce runs the binary as root in a container of its own, without a
// network.
func (r Runtime) runOnce(ctx context.Context, run Runner, name string, options []string, atMost time.Duration, args ...string) error {
	const path = "iwato-installer"
	archive, err := oneFile(path, 0o755, r.Binary)
	if err != nil {
		return err
	}
	remove := func(container string) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, _ = run.Run(ctx, nil, "container", "remove", "--force", container)
	}
	remove(name) // one an earlier Iwato left when it ended here
	out, err := run.Run(ctx, nil, slices.Concat([]string{"container", "create", "--name", name, "--user", "0:0", "--workdir", "/", "--network", "none", "--no-healthcheck",
		"--mount", "type=volume,source=" + r.Volume + ",target=" + sandboxinit.RuntimeDir}, options, []string{"--entrypoint", "/" + path, r.Image}, args)...)
	if err != nil {
		return err
	}
	// By its ID from here on: another Iwato may have taken the name.
	lines := strings.Fields(string(out))
	if len(lines) == 0 {
		return errors.New("container create printed no ID")
	}
	id := lines[len(lines)-1]
	defer remove(id)
	if _, err := run.Run(ctx, archive, "container", "cp", "-", id+":/"); err != nil {
		return err
	}
	if _, err := run.Run(ctx, nil, "container", "start", id); err != nil {
		return err
	}
	code, err := wait(ctx, run, id, atMost)
	if err != nil || code == 0 {
		return err
	}
	logs, _ := run.Run(ctx, nil, "container", "logs", id)
	return fmt.Errorf("iwato-init %s: exit code %d: %s", args[0], code, strings.TrimSpace(string(logs)))
}

// wait polls until a started container ends.
func wait(ctx context.Context, run Runner, name string, atMost time.Duration) (code int, err error) {
	ctx, cancel := context.WithTimeout(ctx, atMost)
	defer cancel()
	for {
		out, err := run.Run(ctx, nil, "container", "inspect", "--format", "json", name)
		if err != nil {
			return 0, err
		}
		var c []struct {
			State struct {
				Running  bool
				ExitCode int
			}
		}
		if err := json.Unmarshal(out, &c); err != nil {
			return 0, err
		}
		if len(c) != 1 {
			return 0, errors.New("the installer's container is gone")
		}
		if !c[0].State.Running {
			return c[0].State.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// PutConfig gives a stopped sandbox's container its config, by standard input:
// arguments are visible to other programs of the machine.
func PutConfig(ctx context.Context, run Runner, container string, c sandboxinit.Config) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	archive, err := oneFile(strings.TrimPrefix(sandboxinit.ConfigPath, "/"), 0o400, b)
	if err != nil {
		return err
	}
	_, err = run.Run(ctx, archive, "container", "cp", "-", container+":/")
	return err
}

// oneFile is an archive with one file, root's.
func oneFile(name string, mode int64, b []byte) ([]byte, error) {
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
		return nil, err
	}
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	err := w.Close()
	return out.Bytes(), err
}
