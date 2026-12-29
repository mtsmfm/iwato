//go:build linux

package sandboxinit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	cgroupRoot = "/sys/fs/cgroup"
	initGroup  = cgroupRoot + "/init"
	maxCPUs    = 1 << 12
	maxGiB     = 1 << 20
)

// makeGroups divides the container's cgroup, which the engine mounts read-only:
// this process and the engine's execs go to one, the workload to BoxGroup, whose
// limits BridgeID may change (SetLimits).
func makeGroups() error {
	if b, err := os.ReadFile("/proc/self/cgroup"); err != nil {
		return err
	} else if strings.TrimSpace(string(b)) != "0::/" { // else these could be the engine's own groups
		return errors.New("the limits need cgroup v2 with a namespace of the container's own")
	}
	if err := unix.Mount("", cgroupRoot, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		if errors.Is(err, unix.EPERM) {
			return errors.New("this sandbox was made by an earlier Iwato, without CAP_SYS_ADMIN for its start: recreate it")
		}
		return fmt.Errorf("%s: %w", cgroupRoot, err)
	}
	for _, d := range []string{initGroup, BoxGroup} {
		if err := os.Mkdir(d, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	if err := divide(); err != nil {
		return err
	}
	for _, f := range []string{"cpu.max", "memory.max", "memory.swap.max"} {
		if err := os.Chown(BoxGroup+"/"+f, BridgeID, BridgeID); err != nil && !(f == "memory.swap.max" && errors.Is(err, fs.ErrNotExist)) {
			return err
		}
	}
	return nil
}

// divide turns the groups' limits on, which the kernel refuses while a process
// is in the container's own group: Iwato's execs can come there already.
func divide() error {
	for try := 0; ; try++ {
		b, err := os.ReadFile(cgroupRoot + "/cgroup.procs")
		if err != nil {
			return err
		}
		for _, pid := range strings.Fields(string(b)) {
			_ = writeGroup(initGroup+"/cgroup.procs", pid) // it can have ended
		}
		err = writeGroup(cgroupRoot+"/cgroup.subtree_control", "+cpu +memory")
		if !errors.Is(err, unix.EBUSY) || try == 100 {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// writeGroup, unlike os.WriteFile, never creates the file.
func writeGroup(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(value)
	return errors.Join(err, f.Close())
}

// setLimits caps BoxGroup; 0 is no limit. Swap is capped as Docker does, at as
// much again, so that a full sandbox does not take the engine's instead.
func setLimits(cpus, memoryGiB int) error {
	if cpus < 0 || cpus > maxCPUs || memoryGiB < 0 || memoryGiB > maxGiB {
		return errors.New("invalid limits")
	}
	cpu, memory := "max", "max"
	if cpus > 0 {
		cpu = strconv.Itoa(cpus * 100000)
	}
	if memoryGiB > 0 {
		memory = strconv.Itoa(memoryGiB << 30)
	}
	if err := writeGroup(BoxGroup+"/memory.swap.max", memory); err != nil && !errors.Is(err, fs.ErrNotExist) { // a kernel without swap accounting
		return err
	}
	return errors.Join(writeGroup(BoxGroup+"/cpu.max", cpu+" 100000"), writeGroup(BoxGroup+"/memory.max", memory))
}

// limits is an exec of Iwato's, as BridgeID: limits CPUS GIB. It refuses less
// memory than the sandbox uses, which would end programs in it.
func limits(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: iwato-init limits CPUS GIB")
	}
	cpus, err := strconv.Atoi(args[0])
	if err != nil {
		return err
	}
	gib, err := strconv.Atoi(args[1])
	if err != nil {
		return err
	}
	var a LimitsAnswer
	if gib > 0 {
		used, err := memoryUsed()
		if err != nil {
			return err
		}
		if used > uint64(gib)<<30 {
			a.InUse = used
		}
	}
	if a.InUse == 0 {
		if err := setLimits(cpus, gib); err != nil {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(a)
}

// memoryUsed is BoxGroup's without the file cache the kernel drops first, as
// the page shows it.
func memoryUsed() (uint64, error) {
	b, err := os.ReadFile(BoxGroup + "/memory.current")
	if err != nil {
		return 0, err
	}
	used, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, err
	}
	stat, err := os.ReadFile(BoxGroup + "/memory.stat")
	if err != nil {
		return 0, err
	}
	for l := range strings.Lines(string(stat)) {
		if v, ok := strings.CutPrefix(l, "inactive_file "); ok {
			cache, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return 0, err
			}
			used -= min(cache, used)
		}
	}
	return used, nil
}
