//go:build linux

package sandboxinit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// The runtime's own users, in every container (ADR 0052).
const (
	NetdID   = 64640
	RelayID  = 64641
	BridgeID = 64642
)

// Identity is the user a sandbox's programs run as, fixed when it is created.
type Identity struct {
	User     string
	UID, GID int
	Home     string
}

var userPattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func (id Identity) check() error {
	for _, n := range []int{id.UID, id.GID} {
		if n < 1 || n > 1<<31-2 || n >= NetdID && n <= BridgeID {
			return fmt.Errorf("the id %d is not for a sandbox's user", n)
		}
	}
	if !userPattern.MatchString(id.User) || id.User == "root" {
		return fmt.Errorf("invalid user name %q", id.User)
	}
	if !filepath.IsAbs(id.Home) || filepath.Clean(id.Home) != id.Home || id.Home == "/" || strings.ContainsAny(id.Home, ":\n") {
		return fmt.Errorf("invalid home %q", id.Home)
	}
	return nil
}

// register names the user in etc's passwd and group, whatever the image's
// entry of that name says but its shell, which it returns.
func (id Identity) register(etc string, exists func(string) bool) (shell string, err error) {
	passwd := filepath.Join(etc, "passwd")
	lines, err := readTable(passwd)
	if err != nil {
		return "", err
	}
	for _, l := range lines {
		if f := strings.Split(l, ":"); len(f) == 7 && f[0] == id.User && filepath.IsAbs(f[6]) && exists(f[6]) &&
			!slices.Contains([]string{"nologin", "false"}, filepath.Base(f[6])) {
			shell = f[6]
		}
	}
	for _, s := range []string{"/bin/bash", "/bin/sh"} {
		if shell == "" && exists(s) {
			shell = s
		}
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	uid, gid := strconv.Itoa(id.UID), strconv.Itoa(id.GID)
	if err := writeTable(passwd, setEntry(lines, id.User, uid, strings.Join([]string{id.User, "x", uid, gid, "", id.Home, shell}, ":"))); err != nil {
		return "", err
	}
	group := filepath.Join(etc, "group")
	if lines, err = readTable(group); err != nil {
		return "", err
	}
	return shell, writeTable(group, setEntry(lines, id.User, gid, strings.Join([]string{id.User, "x", gid, ""}, ":")))
}

// setEntry replaces name's entries by one, put before any other entry of the
// same id: looking the id up finds the first.
func setEntry(lines []string, name, id, entry string) []string {
	at := -1
	var out []string
	for _, l := range lines {
		f := strings.Split(l, ":")
		if at < 0 && (f[0] == name || len(f) > 2 && f[2] == id) {
			at = len(out)
			out = append(out, entry)
		}
		if f[0] != name {
			out = append(out, l)
		}
	}
	if at < 0 {
		out = append(out, entry)
	}
	return out
}

func readTable(path string) ([]string, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return nil, fmt.Errorf("%s is not a small regular file", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(strings.Split(string(b), "\n"), func(l string) bool { return l == "" }), nil
}

func writeTable(path string, lines []string) error {
	tmp := path + ".iwato"
	_ = os.Remove(tmp)
	if err := writeSynced(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ensureHome makes the home the user's own. Only the folder itself: a new
// volume takes the owner of the image's folder.
func (id Identity) ensureHome() error {
	if err := os.MkdirAll(id.Home, 0o755); err != nil {
		return err
	}
	return withFolder(id.Home, func(fd int, st *unix.Stat_t) error {
		if int(st.Uid) == id.UID && int(st.Gid) == id.GID {
			return nil
		}
		return errors.Join(unix.Fchown(fd, id.UID, id.GID), unix.Fchmod(fd, 0o700))
	})
}

// own gives the user a folder that is root's, as a new volume is.
func (id Identity) own(path string) error {
	err := withFolder(path, func(fd int, st *unix.Stat_t) error {
		if st.Uid != 0 {
			return nil
		}
		return unix.Fchown(fd, id.UID, id.GID)
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func withFolder(path string, f func(int, *unix.Stat_t) error) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err == nil {
		err = f(fd, &st)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
