//go:build linux

package sandboxinit

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// adopt gives the user what the owner of the folder dir has in it: a home from
// before the sandbox had a user of its own. The folder itself is last, so that
// one that did not end is done again. No program may run in it meanwhile.
func adopt(dir string, uid int) error {
	top, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !top.IsDir() {
		return fmt.Errorf("%s is no folder", dir)
	}
	old := top.Sys().(*syscall.Stat_t)
	if old.Uid == 0 || int(old.Uid) == uid {
		return nil
	}
	give := func(path string, fi fs.FileInfo) error {
		st := fi.Sys().(*syscall.Stat_t)
		if st.Dev != old.Dev {
			return nil
		}
		u, g := -1, -1
		if st.Uid == old.Uid {
			u = uid
		}
		if st.Gid == old.Gid {
			g = uid
		}
		if u < 0 && g < 0 {
			return nil
		}
		return os.Lchown(path, u, g)
	}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if err := give(path, fi); err != nil {
			return err
		}
		if d.IsDir() && fi.Sys().(*syscall.Stat_t).Dev != old.Dev {
			return fs.SkipDir
		}
		return nil
	}); err != nil {
		return err
	}
	return give(dir, top)
}
