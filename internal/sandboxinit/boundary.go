//go:build linux

package sandboxinit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// These change only the calling thread: the caller
// locks it and execs right after, which leaves that thread alone.

// DropTo gives up root for good.
func DropTo(uid, gid int) error {
	if err := unix.Setgroups(nil); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := unix.Setresgid(gid, gid, gid); err != nil {
		return fmt.Errorf("setresgid: %w", err)
	}
	if err := unix.Setresuid(uid, uid, uid); err != nil {
		return fmt.Errorf("setresuid: %w", err)
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var none [2]unix.CapUserData
	if err := unix.Capset(&hdr, &none[0]); err != nil {
		return fmt.Errorf("capset: %w", err)
	}
	return noNewPrivs()
}

// dropBounding takes the capabilities from what this thread execs, root's
// programs included.
func dropBounding(caps ...uintptr) error {
	for _, c := range caps {
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, c, 0, 0, 0); err != nil {
			return fmt.Errorf("capability %d: %w", c, err)
		}
	}
	return nil
}

func dropAllBounding() error {
	var caps []uintptr
	for c := uintptr(0); ; c++ {
		if _, err := unix.PrctlRetInt(unix.PR_CAPBSET_READ, c, 0, 0, 0); err != nil { // past the kernel's last
			return dropBounding(caps...)
		}
		caps = append(caps, c)
	}
}

// dropAdmin gives up CAP_SYS_ADMIN, which only makeGroups needs.
func dropAdmin() error {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	if err := unix.Capget(&hdr, &caps[0]); err != nil {
		return fmt.Errorf("capget: %w", err)
	}
	const admin = 1 << unix.CAP_SYS_ADMIN
	caps[0].Effective &^= admin
	caps[0].Permitted &^= admin
	caps[0].Inheritable &^= admin
	return errors.Join(dropBounding(unix.CAP_SYS_ADMIN), unix.Capset(&hdr, &caps[0]))
}

// checkBounding makes sure that nothing this process execs can have a
// capability.
func checkBounding() error {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	if !strings.Contains(string(b), "\nCapBnd:\t0000000000000000\n") {
		return errors.New("the boundary is not in place: capabilities are left")
	}
	return nil
}

func noNewPrivs() error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	return nil
}

// CheckSelf makes sure of what the exec before should have left: a boundary
// that did not take must not go unnoticed.
func CheckSelf(uid, gid int, filtered bool) error {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	want := map[string]string{
		"Uid": strings.Repeat(fmt.Sprintf("%d ", uid), 4), "Gid": strings.Repeat(fmt.Sprintf("%d ", gid), 4), "Groups": "",
		"CapInh": "0000000000000000", "CapPrm": "0000000000000000", "CapEff": "0000000000000000", "CapAmb": "0000000000000000",
		"NoNewPrivs": "1",
	}
	if filtered {
		want["Seccomp"] = "2"
	}
	for l := range strings.Lines(string(b)) {
		name, value, _ := strings.Cut(l, ":")
		if w, ok := want[name]; ok {
			value = strings.Join(strings.Fields(value), " ")
			if name == "Groups" && value == strconv.Itoa(gid) {
				value = "" // the engine's exec lists the user's own group
			}
			if value != strings.TrimSpace(w) {
				return fmt.Errorf("the boundary is not in place: %s is %q", name, value)
			}
			delete(want, name)
		}
	}
	if len(want) > 0 {
		return errors.New("the boundary cannot be checked")
	}
	return nil
}

// minLandlock is the ABI that controls truncation (Linux 6.2).
const minLandlock = 3

// devices are what programs may open for writing besides their folders: the
// usual ones and the GPU's (WSL's, NVIDIA's on Linux).
func devices() []string {
	nvidia, _ := filepath.Glob("/dev/nvidia*")
	return append([]string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty", "/dev/ptmx", "/dev/dxg"}, nvidia...)
}

// restrictWrites lets this thread, and what it execs, change files only under
// the given paths (those that exist). Reading, running and ioctls stay as
// they are.
func restrictWrites(paths []string) error {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return fmt.Errorf("the engine's kernel has no Landlock: %w", e)
	}
	if abi < minLandlock {
		return fmt.Errorf("the engine's kernel has Landlock ABI %d; %d is needed (Linux 6.2)", abi, minLandlock)
	}
	const (
		file = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE
		dir  = file | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
			unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
			unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
			unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_REFER
	)
	attr := unix.LandlockRulesetAttr{Handled_access_fs: dir}
	// Only the first field: later ones are newer ABIs'.
	rules, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr.Handled_access_fs), 0)
	if e != 0 {
		return fmt.Errorf("landlock: %w", e)
	}
	defer unix.Close(int(rules))
	for _, p := range paths {
		fd, err := unix.Open(p, unix.O_PATH|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return fmt.Errorf("landlock: %s: %w", p, err)
		}
		var st unix.Stat_t
		err = unix.Fstat(fd, &st)
		rule := unix.LandlockPathBeneathAttr{Allowed_access: file, Parent_fd: int32(fd)}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			rule.Allowed_access = dir
		}
		if err == nil {
			if _, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, rules, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0); e != 0 {
				err = e
			}
		}
		unix.Close(fd)
		if err != nil {
			return fmt.Errorf("landlock: %s: %w", p, err)
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, rules, 0, 0); e != 0 {
		return fmt.Errorf("landlock: %w", e)
	}
	return nil
}

// restrictCalls refuses the system calls that reach the engine's kernel past
// the container: the host's sockets, io_uring, BPF, keyrings, and user
// namespaces, which would give capabilities back. The engine may have a filter
// of its own (Docker has; WSLc need not).
func restrictCalls() error {
	arch := map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}[runtime.GOARCH]
	if arch == 0 {
		return errors.New("seccomp: unsupported architecture")
	}
	const (
		nr, archAt, arg0 = 0, 4, 16 // in struct seccomp_data; arg0's low half
		load             = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		eq               = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		ge               = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		set              = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ret              = unix.BPF_RET | unix.BPF_K
		refuse           = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
		absent           = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)
	)
	f := []unix.SockFilter{
		{Code: load, K: archAt},
		{Code: eq, Jt: 1, K: arch},
		{Code: ret, K: refuse}, // 32-bit programs
		{Code: load, K: nr},
	}
	if runtime.GOARCH == "amd64" {
		f = append(f, unix.SockFilter{Code: ge, Jf: 1, K: 0x40000000}, unix.SockFilter{Code: ret, K: refuse}) // x32
	}
	answer := func(call int, with uint32) {
		f = append(f, unix.SockFilter{Code: eq, Jf: 1, K: uint32(call)}, unix.SockFilter{Code: ret, K: with})
	}
	answer(unix.SYS_IO_URING_SETUP, absent)
	answer(unix.SYS_CLONE3, absent) // its flags are in memory: libc falls back to clone
	for _, call := range []int{unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY, unix.SYS_KEYCTL,
		unix.SYS_MOUNT, unix.SYS_SETNS} {
		answer(call, refuse)
	}
	for _, call := range []int{unix.SYS_CLONE, unix.SYS_UNSHARE} {
		f = append(f,
			unix.SockFilter{Code: eq, Jf: 4, K: uint32(call)},
			unix.SockFilter{Code: load, K: arg0},
			unix.SockFilter{Code: set, Jf: 1, K: unix.CLONE_NEWUSER},
			unix.SockFilter{Code: ret, K: refuse},
			unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW})
	}
	f = append(f,
		unix.SockFilter{Code: eq, Jf: 4, K: uint32(unix.SYS_SOCKET)},
		unix.SockFilter{Code: load, K: arg0},
		unix.SockFilter{Code: eq, Jt: 1, K: unix.AF_VSOCK},
		unix.SockFilter{Code: eq, Jf: 1, K: unix.AF_PACKET},
		unix.SockFilter{Code: ret, K: refuse},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW})
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	if _, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&prog))); e != 0 {
		return fmt.Errorf("seccomp: %w", e)
	}
	return nil
}
