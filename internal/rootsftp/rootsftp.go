// Package rootsftp is an SFTP server of one directory: `iwato-entrypoint
// sftp` serves it on its stdin and stdout, in a TTY-less exec that Iwato
// starts as the sandbox user, for the files tab (WebDAV), the editor and
// image paste. The client's "/" is the directory.
//
// A directory other than / is a confinement: every path is resolved
// through an os.Root, so that neither `..` nor a symbolic link (absolute or
// relative, at any component) reaches outside it, and such a request fails.
// A link is listed and read (Readlink) as it is; only following it out of
// the directory is refused.
//
// / is the whole filesystem, as far as the sandbox user may go: Landlock
// keeps / itself and folders such as /home from being listed (os.OpenRoot
// of / fails), so a folder that cannot be listed lists the next components
// of the shown paths under it (Serve's show: the policy's paths, the home
// among them), and / does not list /proc, /sys and /dev, whose endless or
// sizeless files make WebDAV clients that read everything hang.
//
// Semantics follow OpenShell's SFTP server where Iwato depends on them:
// Rename refuses an existing destination (SFTP v3), posix-rename@openssh.com
// replaces it.
package rootsftp

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/sftp"
)

// Serve serves SFTP for dir on r and w until the client closes r. show
// matters only for /: absolute paths whose folders on the way are listed
// even when they cannot be read.
func Serve(dir string, show []string, r io.Reader, w io.WriteCloser) error {
	h := &handler{}
	if path.Clean(dir) == "/" {
		h.root, h.show = wholeFS{}, show
	} else {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		h.root = root
	}
	s := sftp.NewRequestServer(pipe{r, w}, sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}, sftp.WithRSMaxTxPacket(64<<10))
	defer s.Close()
	if err := s.Serve(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

type pipe struct {
	io.Reader
	io.WriteCloser
}

// fsys is what the handler does with the files: an *os.Root, or wholeFS.
type fsys interface {
	Open(name string) (*os.File, error)
	OpenFile(name string, flag int, perm os.FileMode) (*os.File, error)
	Stat(name string) (os.FileInfo, error)
	Lstat(name string) (os.FileInfo, error)
	Readlink(name string) (string, error)
	Rename(oldname, newname string) error
	Remove(name string) error
	Mkdir(name string, perm os.FileMode) error
	Link(oldname, newname string) error
	Symlink(oldname, newname string) error
	Chmod(name string, mode os.FileMode) error
	Chtimes(name string, atime, mtime time.Time) error
	Chown(name string, uid, gid int) error
}

// wholeFS is / (names relative to it, as rel gives them).
type wholeFS struct{}

func abs(name string) string {
	if name == "." {
		return "/"
	}
	return "/" + name
}

func (wholeFS) Open(name string) (*os.File, error) { return os.Open(abs(name)) }
func (wholeFS) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(abs(name), flag, perm)
}
func (wholeFS) Stat(name string) (os.FileInfo, error)  { return os.Stat(abs(name)) }
func (wholeFS) Lstat(name string) (os.FileInfo, error) { return os.Lstat(abs(name)) }
func (wholeFS) Readlink(name string) (string, error)   { return os.Readlink(abs(name)) }
func (wholeFS) Rename(o, n string) error               { return moveAcross(abs(o), abs(n)) }
func (wholeFS) Remove(name string) error               { return os.Remove(abs(name)) }
func (wholeFS) Mkdir(name string, perm os.FileMode) error {
	return os.Mkdir(abs(name), perm)
}
func (wholeFS) Link(o, n string) error { return os.Link(abs(o), abs(n)) }

// Symlink's target is written as the client sent it.
func (wholeFS) Symlink(target, n string) error            { return os.Symlink(target, abs(n)) }
func (wholeFS) Chmod(name string, mode os.FileMode) error { return os.Chmod(abs(name), mode) }
func (wholeFS) Chtimes(name string, a, m time.Time) error { return os.Chtimes(abs(name), a, m) }
func (wholeFS) Chown(name string, uid, gid int) error     { return os.Chown(abs(name), uid, gid) }

// moveAcross renames, and copies then removes a file a rename cannot move:
// with / served, /tmp, the workspace and the home are different
// filesystems (EXDEV). Only to a destination that is not there, and not a
// folder (which may hold a mount or folders it cannot write), a file of
// another user or one over maxMoveCopy: those stay refused. A source that cannot be removed takes the
// copy back.
func moveAcross(from, to string) error {
	err := os.Rename(from, to)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	fi, lerr := os.Lstat(from)
	if lerr != nil || !fi.Mode().IsRegular() || fi.Size() > maxMoveCopy {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return err // the copy would be the server user's
	}
	if _, lerr := os.Lstat(to); !errors.Is(lerr, os.ErrNotExist) {
		return err
	}
	// The copy goes to a hidden name next to to (WebDAV lists no such
	// name) and takes to's place only once whole: a copy cut short (the
	// server ended) is never to.
	tmp := tempNext(to)
	if err := copyFile(from, tmp, fi); err != nil {
		os.Remove(tmp)
		return err
	}
	// A hard link takes to only when nothing is there (made meanwhile by
	// another: EEXIST). Where links are refused, a rename after looking.
	err = os.Link(tmp, to)
	if err != nil && !errors.Is(err, os.ErrExist) {
		if _, lerr := os.Lstat(to); errors.Is(lerr, os.ErrNotExist) {
			err = os.Rename(tmp, to)
		}
	}
	os.Remove(tmp)
	if err != nil {
		return err
	}
	if err := os.Remove(from); err != nil {
		os.Remove(to)
		return err
	}
	return nil
}

// maxMoveCopy is the largest file moveAcross copies: the copy runs within
// one SFTP request, which Iwato's pool gives up on after a minute without
// an answer (dav.Pool.Stall), even on a slow volume.
const maxMoveCopy = 128 << 20

// tempNext is a hidden name next to p, as internal/dav names its
// temporary files (and leaves out of listings).
func tempNext(p string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return path.Join(path.Dir(p), "."+path.Base(p)+".iwato-"+hex.EncodeToString(b))
}

// copyFile copies a regular file with its permissions and modification
// time.
func copyFile(from, to string, fi os.FileInfo) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Chmod(fi.Mode().Perm())
	}
	if err == nil {
		err = dst.Sync() // before the source goes
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Chtimes(to, fi.ModTime(), fi.ModTime())
}

type handler struct {
	root fsys
	show []string // with wholeFS: paths whose folders on the way are listed
}

// hidden are what / does not list (wholeFS).
var hidden = map[string]bool{"proc": true, "sys": true, "dev": true}

// rel is a request's path (absolute, already cleaned by pkg/sftp) relative
// to the root.
func rel(p string) string {
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if p == "" {
		return "."
	}
	return p
}

func (h *handler) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	if err := h.openable(rel(r.Filepath)); err != nil {
		return nil, err
	}
	return h.root.OpenFile(rel(r.Filepath), os.O_RDONLY, 0)
}

// openable refuses to open what is neither a file nor a folder (a named
// pipe or a device would block the request, or never end): with / served,
// /tmp has such files. A name not there may be created.
func (h *handler) openable(p string) error {
	fi, err := h.root.Stat(p)
	if err != nil || fi.Mode().IsRegular() || fi.IsDir() {
		return nil
	}
	return os.ErrPermission
}

func (h *handler) Filewrite(r *sftp.Request) (io.WriterAt, error) { return h.open(r) }

func (h *handler) OpenFile(r *sftp.Request) (sftp.WriterAtReaderAt, error) { return h.open(r) }

func (h *handler) open(r *sftp.Request) (sftp.WriterAtReaderAt, error) {
	pf := r.Pflags()
	var flag int
	switch {
	case pf.Read && pf.Write:
		flag = os.O_RDWR
	case pf.Write:
		flag = os.O_WRONLY
	default:
		flag = os.O_RDONLY
	}
	if pf.Creat {
		flag |= os.O_CREATE
	}
	if pf.Trunc {
		flag |= os.O_TRUNC
	}
	if pf.Excl {
		flag |= os.O_EXCL
	}
	perm := os.FileMode(0o644)
	if r.AttrFlags().Permissions {
		perm = r.Attributes().FileMode().Perm()
	}
	if err := h.openable(rel(r.Filepath)); err != nil {
		return nil, err
	}
	// Not O_APPEND: WriteAt refuses such a file; appendFile writes at the
	// end instead.
	f, err := h.root.OpenFile(rel(r.Filepath), flag, perm)
	if err != nil {
		return nil, err
	}
	if pf.Append {
		return &appendFile{File: f}, nil
	}
	return f, nil
}

// appendFile writes at the end whatever the offset (O_APPEND's meaning).
type appendFile struct {
	*os.File
	mu sync.Mutex
}

func (a *appendFile) WriteAt(b []byte, _ int64) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, err := a.Seek(0, io.SeekEnd); err != nil {
		return 0, err
	}
	return a.Write(b)
}

func (h *handler) Filecmd(r *sftp.Request) error {
	p := rel(r.Filepath)
	switch r.Method {
	case "Setstat":
		return h.setstat(r, p)
	case "Rename":
		// SFTP v3 (and OpenShell's server): an existing destination is an
		// error.
		if _, err := h.root.Lstat(rel(r.Target)); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return h.root.Rename(p, rel(r.Target))
	case "Rmdir":
		fi, err := h.root.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return syscall.ENOTDIR
		}
		return h.root.Remove(p)
	case "Remove":
		// unlink: a directory is Rmdir's (the client tries that next).
		fi, err := h.root.Lstat(p)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			return syscall.EISDIR
		}
		return h.root.Remove(p)
	case "Mkdir":
		perm := os.FileMode(0o755)
		if r.AttrFlags().Permissions {
			perm = r.Attributes().FileMode().Perm()
		}
		return h.root.Mkdir(p, perm)
	case "Link":
		return h.root.Link(p, rel(r.Target))
	case "Symlink":
		// r.Filepath is the link's target as the client wrote it, r.Target
		// the link.
		return h.root.Symlink(r.Filepath, rel(r.Target))
	}
	return sftp.ErrSSHFxOpUnsupported
}

func (h *handler) PosixRename(r *sftp.Request) error {
	return h.root.Rename(rel(r.Filepath), rel(r.Target))
}

func (h *handler) setstat(r *sftp.Request, p string) error {
	flags, attrs := r.AttrFlags(), r.Attributes()
	if flags.Size {
		f, err := h.root.OpenFile(p, os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		err = f.Truncate(int64(attrs.Size))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	if flags.Permissions {
		if err := h.root.Chmod(p, attrs.FileMode().Perm()); err != nil {
			return err
		}
	}
	if flags.Acmodtime {
		if err := h.root.Chtimes(p, attrs.AccessTime(), attrs.ModTime()); err != nil {
			return err
		}
	}
	if flags.UidGid {
		if err := h.root.Chown(p, int(attrs.UID), int(attrs.GID)); err != nil {
			return err
		}
	}
	return nil
}

func (h *handler) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	p := rel(r.Filepath)
	switch r.Method {
	case "List":
		list, err := h.list(p)
		if err != nil {
			return nil, err
		}
		return lister(list), nil
	case "Stat":
		fi, err := h.root.Stat(p)
		if err != nil {
			return nil, err
		}
		return lister{fi}, nil
	case "Readlink":
		target, err := h.Readlink(r.Filepath)
		if err != nil {
			return nil, err
		}
		return lister{linkInfo(target)}, nil
	}
	return nil, sftp.ErrSSHFxOpUnsupported
}

// list reads folder p; with wholeFS, a folder it may not read lists the
// next components of h.show under it, and / leaves out hidden.
func (h *handler) list(p string) ([]os.FileInfo, error) {
	d, err := h.root.Open(p)
	var list []os.FileInfo
	if err == nil {
		list, err = d.Readdir(-1)
		d.Close()
	}
	if _, whole := h.root.(wholeFS); !whole {
		return list, err
	}
	if err != nil {
		if !errors.Is(err, os.ErrPermission) {
			return nil, err
		}
		if list = h.shown(p); list == nil {
			return nil, err
		}
	}
	if real, _ := filepath.EvalSymlinks(abs(p)); p == "." || real == "/" {
		list = slices.DeleteFunc(list, func(fi os.FileInfo) bool { return hidden[fi.Name()] })
	}
	return list, nil
}

// shown lists the next components of h.show under folder p (nil when
// none), as they are (Lstat).
func (h *handler) shown(p string) []os.FileInfo {
	dir := abs(p)
	prefix := strings.TrimSuffix(dir, "/") + "/"
	var list []os.FileInfo
	seen := map[string]bool{}
	for _, s := range h.show {
		rest, ok := strings.CutPrefix(path.Clean(s), prefix)
		if !ok || rest == "" {
			continue
		}
		name, _, _ := strings.Cut(rest, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		if fi, err := os.Lstat(prefix + name); err == nil {
			list = append(list, fi)
		}
	}
	return list
}

func (h *handler) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	fi, err := h.root.Lstat(rel(r.Filepath))
	if err != nil {
		return nil, err
	}
	return lister{fi}, nil
}

// Readlink answers a link's target as it is written.
func (h *handler) Readlink(p string) (string, error) { return h.root.Readlink(rel(p)) }

type lister []os.FileInfo

func (l lister) ListAt(out []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(out, l[off:])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

// linkInfo carries a Readlink's answer (only its name is sent).
type linkInfo string

func (l linkInfo) Name() string     { return string(l) }
func (linkInfo) Size() int64        { return 0 }
func (linkInfo) Mode() os.FileMode  { return os.ModeSymlink }
func (linkInfo) ModTime() time.Time { return time.Time{} }
func (linkInfo) IsDir() bool        { return false }
func (linkInfo) Sys() any           { return nil }
