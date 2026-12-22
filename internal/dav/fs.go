package dav

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"

	"github.com/pkg/sftp"
	"golang.org/x/net/webdav"
)

// sftpFS is a webdav.FileSystem on one sandbox's SFTP root (the home, or
// the workspace with OpenShell's SFTP server).
// One is made per request: it remembers the file infos the request has
// already read, so a listing (PROPFIND, Depth 1) costs one stat and one
// readdir instead of a few round trips per entry.
type sftpFS struct {
	pool *Pool
	name string
	// Options.Area, Limited, Root and CheckRoot.
	area     string
	limited  bool
	root     string
	check    bool
	realArea string // area with its links followed, once read

	mu    sync.Mutex
	infos map[string]os.FileInfo
}

func newFS(p *Pool, name string) *sftpFS {
	return &sftpFS{pool: p, name: name, infos: map[string]os.FileInfo{}}
}

// rel turns webdav's slash-rooted name into a path relative to the SFTP
// root. OpenShell reads an absolute path that starts with its root
// ("/sandbox/…") as that root's, so relative paths are the unambiguous form.
func rel(name string) string {
	name = path.Clean("/" + name)
	if name == "/" {
		return "."
	}
	return name[1:]
}

// tempPattern matches the names of the files Iwato writes while a PUT is in
// progress; listings leave them out.
var tempPattern = regexp.MustCompile(`^\..+\.iwato-(?:old-)?[0-9a-f]{12}$`)

// IsTemp tells whether name is one of those files.
func IsTemp(name string) bool { return tempPattern.MatchString(name) }

func tempName(p string, old bool) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	kind := ""
	if old {
		kind = "old-"
	}
	return path.Join(path.Dir(p), "."+path.Base(p)+".iwato-"+kind+hex.EncodeToString(b))
}

// lease is a channel, of a transport whose root is f.root when f.check.
func (f *sftpFS) lease(ctx context.Context, what string) (*lease, error) {
	if f.check {
		return f.pool.acquireAt(ctx, f.name, f.root, what)
	}
	return f.pool.acquire(ctx, f.name, what)
}

// writes tells whether a request may change p: anything but the root, or
// when limited only what lies below the area, with the links on the way
// followed (a link in the home to /tmp leads out of it).
func (f *sftpFS) writes(c *sftp.Client, p string) bool {
	return f.writesTo(c, p, false)
}

// writesTo is writes for a change that follows a link at p itself (last:
// setting its time).
func (f *sftpFS) writesTo(c *sftp.Client, p string, last bool) bool {
	if p == "." {
		return !f.limited
	}
	if !f.limited {
		return true
	}
	f.mu.Lock()
	area := f.realArea
	f.mu.Unlock()
	if area == "" {
		var ok bool
		if area, ok = realDir(c, f.area, f.root); !ok {
			return false
		}
		f.mu.Lock()
		f.realArea = area
		f.mu.Unlock()
	}
	return inArea(c, p, area, f.root, last)
}

// InArea tells whether p (relative to the SFTP root, whose absolute path
// is root) lies below area, both with their links followed (last: p's own
// too, for a change made through it); not when a link cannot be followed
// or leads out of the root.
func InArea(c *sftp.Client, p, area, root string, last bool) bool {
	a, ok := realDir(c, area, root)
	return ok && inArea(c, p, a, root, last)
}

// inArea is InArea with the area's links followed already.
func inArea(c *sftp.Client, p, area, root string, last bool) bool {
	real, ok := realDir(c, path.Dir(p), root)
	if !ok {
		return false
	}
	real = path.Join(real, path.Base(p))
	if last {
		if real, ok = realDir(c, real, root); !ok {
			return false
		}
	}
	return strings.HasPrefix(real, area+"/")
}

// allowed tells whether a request may change what it names: the path of
// a PUT, MKCOL, DELETE or PROPPATCH, a COPY's destination, a MOVE's
// source and destination (a LOCK changes nothing but Iwato's memory; one
// that creates a file is refused by create). err: no channel to tell.
func (f *sftpFS) allowed(r *http.Request, prefix string) (bool, error) {
	var paths []string
	switch r.Method {
	case "PUT", "MKCOL", "DELETE", "PROPPATCH":
		paths = []string{r.URL.Path}
	case "COPY", "MOVE":
		if r.Method == "MOVE" {
			paths = []string{r.URL.Path}
		}
		// A destination not under the prefix ServeSandbox refused.
		if u, err := url.Parse(r.Header.Get("Destination")); err == nil && (u.Path == prefix || strings.HasPrefix(u.Path, prefix+"/")) {
			paths = append(paths, u.Path)
		}
	}
	if len(paths) == 0 && r.Method != "LOCK" && !f.check {
		return true, nil
	}
	l, err := f.lease(r.Context(), "check "+r.Method+" "+r.URL.Path)
	if err != nil {
		return false, err
	}
	defer l.release()
	if r.Method == "LOCK" && f.limited {
		// A LOCK of a name not there creates a file (webdav answers 500
		// when it may not); one of a file says it may be written (a
		// folder's, as of the top one a Finder probes, says nothing).
		if rest, ok := strings.CutPrefix(r.URL.Path, prefix); ok {
			if fi, err := l.c.Lstat(rel(rest)); err != nil || !fi.IsDir() {
				paths = append(paths, r.URL.Path)
			}
		}
	}
	for _, p := range paths {
		rest, ok := strings.CutPrefix(p, prefix)
		// A PROPPATCH sets a time through a last link (patch).
		if !ok || !f.writesTo(l.c, rel(rest), r.Method == "PROPPATCH") {
			return false, nil
		}
	}
	return true, nil
}

// realDir is dir with its links followed, relative to the root ("." for
// it; root is its absolute path in the sandbox, which an absolute target
// starts with); false when a link cannot be read, leads out of the root
// or they loop.
func realDir(c *sftp.Client, dir, root string) (string, bool) {
	parts := strings.Split(dir, "/")
	cur := ""
	for hops := 0; len(parts) > 0; {
		part := parts[0]
		parts = parts[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if cur = path.Dir(cur); cur == "." {
				cur = ""
			}
			continue
		}
		next := path.Join(cur, part)
		fi, err := c.Lstat(next)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return dir, false
		}
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			cur = next
			continue
		}
		target, err := c.ReadLink(next)
		if hops++; err != nil || hops > 40 {
			return dir, false
		}
		if strings.HasPrefix(target, "/") {
			r := strings.TrimSuffix(path.Clean(root), "/")
			t := path.Clean(target)
			if root == "" || (t != r && r != "" && !strings.HasPrefix(t, r+"/")) {
				return dir, false
			}
			target, cur = strings.TrimPrefix(t, r), ""
		}
		parts = append(strings.Split(target, "/"), parts...)
	}
	if cur == "" {
		return ".", true
	}
	return cur, true
}

func (f *sftpFS) cached(p string) (os.FileInfo, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fi, ok := f.infos[p]
	return fi, ok
}

func (f *sftpFS) remember(p string, fi os.FileInfo) {
	f.mu.Lock()
	f.infos[p] = fi
	f.mu.Unlock()
}

// changed forgets what the request read: it changed the tree.
func (f *sftpFS) changed() {
	f.mu.Lock()
	f.infos = map[string]os.FileInfo{}
	f.mu.Unlock()
}

func (f *sftpFS) stat(ctx context.Context, p string) (os.FileInfo, error) {
	if fi, ok := f.cached(p); ok {
		return fi, nil
	}
	l, err := f.lease(ctx, "stat "+p)
	if err != nil {
		return nil, err
	}
	defer l.release()
	fi, err := l.c.Stat(p)
	if err != nil {
		return nil, err
	}
	info := wrapInfo(fi, p)
	f.remember(p, info)
	return info, nil
}

func (f *sftpFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	return f.stat(ctx, rel(name))
}

func (f *sftpFS) Mkdir(ctx context.Context, name string, perm os.FileMode) error {
	p := rel(name)
	if p == "." {
		return os.ErrExist
	}
	l, err := f.lease(ctx, "mkdir "+p)
	if err != nil {
		return err
	}
	defer l.release()
	if !f.writes(l.c, p) {
		return os.ErrPermission
	}
	f.changed()
	if err := l.c.Mkdir(p); err != nil {
		// SFTP v3 has no "exists" status; say so when it does.
		if _, serr := l.c.Lstat(p); serr == nil {
			return os.ErrExist
		}
		return err
	}
	return nil
}

func (f *sftpFS) RemoveAll(ctx context.Context, name string) error {
	p := rel(name)
	if p == "." {
		return os.ErrPermission
	}
	l, err := f.lease(ctx, "delete "+p)
	if err != nil {
		return err
	}
	defer l.release()
	if !f.writes(l.c, p) {
		return os.ErrPermission
	}
	f.changed()
	return RemoveAll(l.c, p)
}

// RemoveAll removes p and what is under it. Unlike sftp.Client.RemoveAll it
// does not follow a symbolic link to a directory: it removes the link.
func RemoveAll(c *sftp.Client, p string) error {
	fi, err := c.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !fi.IsDir() {
		return c.Remove(p)
	}
	entries, err := c.ReadDir(p)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := RemoveAll(c, path.Join(p, e.Name())); err != nil {
			return err
		}
	}
	return c.RemoveDirectory(p)
}

func (f *sftpFS) Rename(ctx context.Context, oldName, newName string) error {
	from, to := rel(oldName), rel(newName)
	if from == "." || to == "." {
		return os.ErrPermission
	}
	l, err := f.lease(ctx, "rename "+from+" -> "+to)
	if err != nil {
		return err
	}
	defer l.release()
	if !f.writes(l.c, from) || !f.writes(l.c, to) {
		return os.ErrPermission
	}
	f.changed()
	// webdav removes an existing destination first (Overwrite: T), so a
	// rename that does not replace (OpenShell's) is enough.
	return l.c.Rename(from, to)
}

func (f *sftpFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	p := rel(name)
	if flag&(os.O_CREATE|os.O_TRUNC) != 0 && flag&(os.O_WRONLY|os.O_RDWR) != 0 {
		return f.create(ctx, p, flag)
	}
	fi, err := f.stat(ctx, p)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return &dirFile{fs: f, p: p, info: fi}, nil
	}
	return &readFile{fs: f, ctx: context.WithoutCancel(ctx), p: p, info: fi}, nil
}

// create starts a PUT (or a COPY's destination): the content goes to a
// temporary name next to the file and replaces it only once complete, so
// an interrupted upload leaves the old file as it was.
func (f *sftpFS) create(ctx context.Context, p string, flag int) (webdav.File, error) {
	if p == "." {
		return nil, os.ErrPermission
	}
	old, err := f.stat(ctx, p)
	switch {
	case err == nil && old.IsDir():
		return nil, &fs.PathError{Op: "open", Path: p, Err: errors.New("is a directory")}
	case err == nil && flag&os.O_EXCL != 0:
		return nil, os.ErrExist
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return nil, err
	case err != nil:
		old = nil
	}
	l, err := f.lease(ctx, "put "+p)
	if err != nil {
		return nil, err
	}
	if !f.writes(l.c, p) {
		l.release()
		return nil, os.ErrPermission
	}
	f.changed()
	tmp := tempName(p, false)
	file, err := l.c.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		l.release()
		return nil, err
	}
	return &putFile{fs: f, l: l, p: p, tmp: tmp, file: file, old: old}, nil
}

// putFile is a file being written under a temporary name.
type putFile struct {
	fs     *sftpFS
	l      *lease
	p, tmp string
	file   *sftp.File
	old    os.FileInfo
	err    error
	done   bool
}

func (w *putFile) Write(b []byte) (int, error) {
	n, err := w.file.Write(b)
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

// ReadFrom takes the request body (webdav copies it with io.Copy): a body
// that ends early (the client went away) is seen here, and the upload is
// then dropped instead of replacing the file.
func (w *putFile) ReadFrom(r io.Reader) (int64, error) {
	n, err := w.file.ReadFrom(unsized{r})
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

// unsized tells pkg/sftp that the length is unknown: it then keeps up to 64
// writes in flight. For a reader it cannot measure (a request body) it
// waits for each 32 KiB write's answer, which caps an upload at 32 KiB per
// round trip.
type unsized struct{ io.Reader }

func (unsized) Size() int64 { return -1 }

// Read keeps a source whose own SFTP channel was lost from passing for one
// that ended: pkg/sftp's error for it wraps io.EOF, which its concurrent
// writes take for the end of the file.
func (u unsized) Read(b []byte) (int, error) {
	n, err := u.Reader.Read(b)
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) {
		err = sftp.ErrSSHFxConnectionLost
	}
	return n, err
}

func (w *putFile) Read([]byte) (int, error)                         { return 0, os.ErrPermission }
func (w *putFile) Seek(int64, int) (int64, error)                   { return 0, os.ErrPermission }
func (w *putFile) Readdir(int) ([]fs.FileInfo, error)               { return nil, os.ErrInvalid }
func (w *putFile) DeadProps() (map[xml.Name]webdav.Property, error) { return nil, nil }
func (w *putFile) Patch(patches []webdav.Proppatch) ([]webdav.Propstat, error) {
	// A COPY carries the source's properties over.
	return w.fs.pool.props.patch(w.fs.name, w.p, patches), nil
}

func (w *putFile) Stat() (fs.FileInfo, error) {
	fi, err := w.file.Stat()
	if err != nil {
		return nil, err
	}
	return wrapInfo(renamed{fi, path.Base(w.p)}, w.p), nil
}

func (w *putFile) Close() error {
	if w.done {
		return nil
	}
	w.done = true
	defer w.l.release()
	c := w.l.c
	cerr := w.file.Close()
	if w.err == nil {
		w.err = cerr
	}
	if w.err != nil {
		_ = c.Remove(w.tmp)
		return w.err
	}
	return replace(c, w.tmp, w.p, w.old)
}

// replace puts the complete temporary file tmp in p's place, with the mode
// of the file it replaces (old; nil when p is new). The temporary file is
// gone afterwards, either way.
func replace(c *sftp.Client, tmp, p string, old os.FileInfo) error {
	if old != nil {
		_ = c.Chmod(tmp, old.Mode().Perm())
	}
	if err := c.Rename(tmp, p); err == nil {
		return nil
	} else if old == nil {
		if _, serr := c.Lstat(p); serr != nil {
			_ = c.Remove(tmp)
			return err
		}
	}
	// OpenShell's rename does not replace a file: move the old one aside,
	// put the new one in its place, then remove the old one (or put it
	// back when that fails).
	aside := tempName(p, true)
	if err := c.Rename(p, aside); err != nil {
		_ = c.Remove(tmp)
		return err
	}
	if err := c.Rename(tmp, p); err != nil {
		_ = c.Rename(aside, p)
		_ = c.Remove(tmp)
		return err
	}
	_ = c.Remove(aside)
	return nil
}

// WriteFile replaces the file p (relative to the SFTP root) with data the
// way a PUT does: the data goes to a temporary name next to it, which takes
// p's place (and its mode) only once complete. old is p's current info
// (nil when p is new).
func WriteFile(c *sftp.Client, p string, data []byte, old os.FileInfo) error {
	return WriteFrom(c, p, bytes.NewReader(data), old)
}

// WriteFrom is WriteFile with the content read from r to its end. When r
// fails (an upload cut off), p stays as it was.
func WriteFrom(c *sftp.Client, p string, r io.Reader, old os.FileInfo) error {
	tmp := tempName(p, false)
	f, err := c.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	_, err = f.ReadFrom(unsized{r})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = c.Remove(tmp)
		return err
	}
	return replace(c, tmp, p, old)
}

// renamed is a file info under another name (the temporary file's).
type renamed struct {
	fs.FileInfo
	name string
}

func (r renamed) Name() string { return r.name }

// OpenRead opens a file (relative to the SFTP root, links followed) to
// read as a GET does. ctx bounds only the stat: the channel is leased from
// the first read until Close.
func (p *Pool) OpenRead(ctx context.Context, name, file string) (io.ReadSeekCloser, fs.FileInfo, error) {
	return p.openRead(ctx, newFS(p, name), file)
}

// OpenReadAt is OpenRead on a transport whose root is root, exactly.
func (p *Pool) OpenReadAt(ctx context.Context, name, root, file string) (io.ReadSeekCloser, fs.FileInfo, error) {
	f := newFS(p, name)
	f.root, f.check = root, true
	return p.openRead(ctx, f, file)
}

func (p *Pool) openRead(ctx context.Context, f *sftpFS, file string) (io.ReadSeekCloser, fs.FileInfo, error) {
	fi, err := f.stat(ctx, file)
	if err != nil {
		return nil, nil, err
	}
	return &readFile{fs: f, ctx: context.WithoutCancel(ctx), p: file, info: fi}, fi, nil
}

// readFile opens the SFTP file only when read: a listing opens every entry
// (webdav reads their properties through OpenFile) without reading it.
// Reads go through a large buffer, which pkg/sftp fills with several
// requests in flight instead of one round trip per 32 KiB.
type readFile struct {
	fs   *sftpFS
	ctx  context.Context
	p    string
	info os.FileInfo
	l    *lease
	file *sftp.File
	br   *bufio.Reader
	off  int64
	// retried: a read after a premature end gave nothing.
	retried bool
}

const readBuffer = 1 << 20

// Reader opens the file p (fi its info) to read as a GET does, on a
// channel the caller holds already.
func Reader(c *sftp.Client, p string, fi os.FileInfo) (io.ReadCloser, error) {
	file, err := c.Open(p)
	if err != nil {
		return nil, err
	}
	return &readFile{p: p, info: fi, file: file, br: bufio.NewReaderSize(file, readBuffer)}, nil
}

func (r *readFile) open() error {
	if r.file != nil {
		return nil
	}
	l, err := r.fs.lease(r.ctx, "get "+r.p)
	if err != nil {
		return err
	}
	file, err := l.c.Open(r.p)
	if err != nil {
		l.release()
		return err
	}
	if r.off != 0 {
		if _, err := file.Seek(r.off, io.SeekStart); err != nil {
			file.Close()
			l.release()
			return err
		}
	}
	r.l, r.file = l, file
	r.br = bufio.NewReaderSize(file, readBuffer)
	return nil
}

func (r *readFile) Read(b []byte) (int, error) {
	if err := r.open(); err != nil {
		return 0, err
	}
	// pkg/sftp's concurrent reads take a server's short answer for the end
	// of the file: read on while the file is longer, as long as reads give
	// bytes (a file that shrank ends).
	for {
		n, err := r.br.Read(b)
		r.off += int64(n)
		if n > 0 {
			r.retried = false
		}
		if err != io.EOF || r.off >= r.info.Size() {
			return n, err
		}
		if _, err := r.file.Seek(r.off, io.SeekStart); err != nil {
			return n, err
		}
		r.br.Reset(r.file)
		if n > 0 {
			return n, nil
		}
		if r.retried {
			return 0, io.EOF
		}
		r.retried = true
	}
}

// Seek moves without opening the file (http.ServeContent seeks to the end
// for the size first).
func (r *readFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += r.off
	case io.SeekEnd:
		offset += r.info.Size()
	default:
		return 0, os.ErrInvalid
	}
	if offset < 0 {
		return 0, os.ErrInvalid
	}
	if r.file != nil && offset != r.off {
		if _, err := r.file.Seek(offset, io.SeekStart); err != nil {
			return 0, err
		}
		r.br.Reset(r.file)
	}
	r.off = offset
	return offset, nil
}

func (r *readFile) Write([]byte) (int, error)          { return 0, os.ErrPermission }
func (r *readFile) Readdir(int) ([]fs.FileInfo, error) { return nil, os.ErrInvalid }
func (r *readFile) Stat() (fs.FileInfo, error)         { return r.info, nil }
func (r *readFile) DeadProps() (map[xml.Name]webdav.Property, error) {
	return r.fs.pool.props.get(r.fs.name, r.p), nil
}
func (r *readFile) Patch(patches []webdav.Proppatch) ([]webdav.Propstat, error) {
	return r.fs.patch(r.ctx, r.p, patches)
}

func (r *readFile) Close() error {
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	if r.l != nil {
		r.l.release()
	}
	return err
}

// dirFile is a directory: Readdir lists it.
type dirFile struct {
	fs      *sftpFS
	p       string
	info    os.FileInfo
	entries []fs.FileInfo
	read    bool
}

func (d *dirFile) Readdir(count int) ([]fs.FileInfo, error) {
	if !d.read {
		d.read = true
		l, err := d.fs.lease(context.Background(), "list "+d.p)
		if err != nil {
			return nil, err
		}
		list, err := l.c.ReadDir(d.p)
		if err != nil {
			l.release()
			return nil, err
		}
		for _, fi := range list {
			if tempPattern.MatchString(fi.Name()) {
				continue
			}
			p := path.Join(d.p, fi.Name())
			// ReadDir does not follow links: show what a link points to.
			if fi.Mode()&fs.ModeSymlink != 0 {
				if target, err := l.c.Stat(p); err == nil {
					fi = renamed{target, fi.Name()}
				}
			}
			info := wrapInfo(fi, p)
			d.fs.remember(p, info)
			d.entries = append(d.entries, info)
		}
		l.release()
	}
	if count <= 0 {
		rest := d.entries
		d.entries = nil
		return rest, nil
	}
	if len(d.entries) == 0 {
		return nil, io.EOF
	}
	n := min(count, len(d.entries))
	part := d.entries[:n]
	d.entries = d.entries[n:]
	return part, nil
}

func (d *dirFile) Read([]byte) (int, error)       { return 0, os.ErrInvalid }
func (d *dirFile) Write([]byte) (int, error)      { return 0, os.ErrInvalid }
func (d *dirFile) Seek(int64, int) (int64, error) { return 0, nil }
func (d *dirFile) Stat() (fs.FileInfo, error)     { return d.info, nil }
func (d *dirFile) Close() error                   { return nil }
func (d *dirFile) DeadProps() (map[xml.Name]webdav.Property, error) {
	return d.fs.pool.props.get(d.fs.name, d.p), nil
}
func (d *dirFile) Patch(patches []webdav.Proppatch) ([]webdav.Propstat, error) {
	return d.fs.patch(context.Background(), d.p, patches)
}

// info is a file info that gives its content type from its name, so a
// listing does not open every file to sniff it.
type info struct {
	fs.FileInfo
	name string
}

func wrapInfo(fi fs.FileInfo, p string) fs.FileInfo {
	name := fi.Name()
	if p == "." {
		name = ""
	}
	return info{fi, name}
}

func (i info) Name() string { return i.name }

func (i info) ContentType(context.Context) (string, error) {
	return contentType(i.name), nil
}

func contentType(name string) string {
	if t := mime.TypeByExtension(strings.ToLower(path.Ext(name))); t != "" {
		return t
	}
	return "application/octet-stream"
}

// win32Modified is the property Windows sets on a file it copied (its
// modification time); it goes to the file's mtime as well.
var win32Modified = xml.Name{Space: "urn:schemas-microsoft-com:", Local: "Win32LastModifiedTime"}

// patch keeps dead properties in memory (Windows and macOS set some and
// count a refusal as a failed copy). Win32LastModifiedTime also sets the
// file's modification time.
func (f *sftpFS) patch(ctx context.Context, p string, patches []webdav.Proppatch) ([]webdav.Propstat, error) {
	for _, pp := range patches {
		if pp.Remove {
			continue
		}
		for _, prop := range pp.Props {
			if prop.XMLName != win32Modified {
				continue
			}
			t, err := http.ParseTime(strings.TrimSpace(string(prop.InnerXML)))
			if err != nil {
				continue
			}
			if l, err := f.lease(ctx, "set the time of "+p); err == nil {
				if f.writesTo(l.c, p, true) && l.c.Chtimes(p, t, t) == nil {
					f.changed()
				}
				l.release()
			}
		}
	}
	return f.pool.props.patch(f.name, p, patches), nil
}

// propStore holds dead properties in memory (lost when Iwato restarts),
// bounded in size.
type propStore struct {
	mu    sync.Mutex
	props map[string]map[xml.Name]webdav.Property
}

const maxPropEntries = 10000

func newPropStore() *propStore {
	return &propStore{props: map[string]map[xml.Name]webdav.Property{}}
}

func (s *propStore) get(sandbox, p string) map[xml.Name]webdav.Property {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.props[sandbox+"\x00"+p]
	if m == nil {
		return nil
	}
	out := make(map[xml.Name]webdav.Property, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (s *propStore) patch(sandbox, p string, patches []webdav.Proppatch) []webdav.Propstat {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sandbox + "\x00" + p
	m := s.props[key]
	if m == nil {
		if len(s.props) >= maxPropEntries {
			for k := range s.props {
				delete(s.props, k)
				if len(s.props) < maxPropEntries*9/10 {
					break
				}
			}
		}
		m = map[xml.Name]webdav.Property{}
		s.props[key] = m
	}
	st := webdav.Propstat{Status: http.StatusOK}
	for _, pp := range patches {
		for _, prop := range pp.Props {
			st.Props = append(st.Props, webdav.Property{XMLName: prop.XMLName})
			if pp.Remove {
				delete(m, prop.XMLName)
			} else if len(m) < 64 && len(prop.InnerXML) <= 4096 {
				m[prop.XMLName] = prop
			}
		}
	}
	if len(m) == 0 {
		delete(s.props, key)
	}
	return []webdav.Propstat{st}
}

// forget drops a sandbox's properties.
func (s *propStore) forget(sandbox string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.props {
		if strings.HasPrefix(k, sandbox+"\x00") {
			delete(s.props, k)
		}
	}
}
