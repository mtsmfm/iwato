//go:build linux

package sandboxinit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// The runtime volume (RuntimeDir) holds versions/<build id>/iwato-init and
// current, a relative link to the version sandboxes start with.
const (
	RuntimeDir = "/.iwato"
	binaryName = "iwato-init"
	tmpPrefix  = ".tmp-"
)

var buildIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// lockRuntime keeps an install and a collection from running at once.
func lockRuntime(dir string) (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err = unix.Flock(int(f.Fd()), unix.LOCK_EX); err != unix.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// Install puts binary in the volume as version id and makes it current. An
// installed version is never changed: a running sandbox may use it.
func Install(dir, id string, binary []byte) error {
	if !buildIDPattern.MatchString(id) {
		return fmt.Errorf("invalid build id %q", id)
	}
	unlock, err := lockRuntime(dir)
	if err != nil {
		return err
	}
	defer unlock()
	versions := filepath.Join(dir, "versions")
	if err := os.MkdirAll(versions, 0o755); err != nil {
		return err
	}
	version := filepath.Join(versions, id)
	old, err := os.ReadFile(filepath.Join(version, binaryName))
	switch {
	case err == nil && !bytes.Equal(old, binary):
		return fmt.Errorf("version %s is installed with another content", id)
	case errors.Is(err, fs.ErrNotExist):
		tmp := filepath.Join(versions, tmpPrefix+id)
		if err := os.RemoveAll(tmp); err != nil {
			return err
		}
		if err := os.Mkdir(tmp, 0o755); err != nil {
			return err
		}
		if err := writeSynced(filepath.Join(tmp, binaryName), binary, 0o755); err != nil {
			return err
		}
		if err := syncDir(tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, version); err != nil {
			return err
		}
		if err := syncDir(versions); err != nil {
			return err
		}
	case err != nil:
		return err
	}
	link := filepath.Join(dir, tmpPrefix+"current")
	_ = os.Remove(link)
	if err := os.Symlink(filepath.Join("versions", id), link); err != nil {
		return err
	}
	if err := os.Rename(link, filepath.Join(dir, "current")); err != nil {
		return err
	}
	return syncDir(dir)
}

// Collect removes every version but the current one and those in use, and
// returns the removed ones. The caller must know what every sandbox uses, the
// stopped ones aside: they start with the current one.
func Collect(dir string, used []string) ([]string, error) {
	unlock, err := lockRuntime(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	current, err := os.Readlink(filepath.Join(dir, "current"))
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "versions"))
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		id := e.Name()
		if id == filepath.Base(current) || slices.Contains(used, id) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, "versions", id)); err != nil {
			return removed, err
		}
		if !strings.HasPrefix(id, tmpPrefix) {
			removed = append(removed, id)
		}
	}
	return removed, nil
}

func writeSynced(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(perm) // whatever the umask
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
