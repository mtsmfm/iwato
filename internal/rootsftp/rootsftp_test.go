package rootsftp

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// client serves dir (show: Serve's) and returns a client of it.
func client(t *testing.T, dir string, show ...string) *sftp.Client {
	t.Helper()
	toServer, fromClient := io.Pipe()
	toClient, fromServer := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- Serve(dir, show, toServer, fromServer) }()
	c, err := sftp.NewClientPipe(toClient, fromClient)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Close()
		if err := <-done; err != nil {
			t.Error("serve:", err)
		}
	})
	return c
}

// Nothing outside the root is reached: not through `..`, not through a
// link (absolute or relative, as the last component or a folder on the
// way), not by renaming or linking there. What is inside works, links
// included.
func TestConfinedToTheRoot(t *testing.T) {
	base := t.TempDir()
	home, outside := filepath.Join(base, "home"), filepath.Join(base, "outside")
	for _, d := range []string{home, outside, filepath.Join(home, "work")} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("no"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "work", "a.txt"), []byte("yes"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"abs": outside, "rel": "../outside", "secret": filepath.Join(outside, "secret"),
		"inside": "work/a.txt", "workdir": "work",
	} {
		if err := os.Symlink(target, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	c := client(t, home)

	read := func(p string) (string, error) {
		f, err := c.Open(p)
		if err != nil {
			return "", err
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		return string(b), err
	}
	for _, p := range []string{"/work/a.txt", "work/a.txt", "/inside", "/workdir/a.txt", "/work/../work/a.txt"} {
		if got, err := read(p); err != nil || got != "yes" {
			t.Errorf("read %s: %q %v", p, got, err)
		}
	}
	if fi, err := c.Stat("/"); err != nil || !fi.IsDir() {
		t.Errorf("stat /: %v %v", fi, err)
	}
	for _, p := range []string{"/../outside/secret", "../outside/secret", "/secret", "/abs/secret", "/rel/secret"} {
		if got, err := read(p); err == nil {
			t.Errorf("read %s outside the root: %q", p, got)
		}
		if _, err := c.Stat(p); err == nil {
			t.Errorf("stat %s outside the root succeeded", p)
		}
	}
	if _, err := c.ReadDir("/abs"); err == nil {
		t.Error("listed a folder outside the root")
	}
	for _, p := range []string{"/abs/new", "/rel/new", "/../outside/new"} {
		if f, err := c.Create(p); err == nil {
			f.Close()
			t.Errorf("created %s", p)
		}
		if err := c.Mkdir(p + "dir"); err == nil {
			t.Errorf("made the folder %sdir", p)
		}
	}
	if err := c.Rename("/work/a.txt", "/abs/moved"); err == nil {
		t.Error("renamed into a folder outside the root")
	}
	if err := c.Link("/abs/secret", "/hard"); err == nil {
		t.Error("hard-linked a file outside the root")
	}
	if err := c.Remove("/abs/secret"); err == nil {
		t.Error("removed a file outside the root")
	}
	if err := c.Chmod("/secret", 0o600); err == nil {
		t.Error("changed the mode through a link outside the root")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the outside folder changed: %v %v", entries, err)
	}
	if fi, _ := os.Stat(filepath.Join(outside, "secret")); fi.Mode().Perm() != 0o644 {
		t.Error("the outside file's mode changed")
	}

	// The links themselves are seen as links.
	if fi, err := c.Lstat("/abs"); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("lstat /abs: %v %v", fi, err)
	}
	if got, err := c.ReadLink("/rel"); err != nil || got != "../outside" {
		t.Errorf("readlink /rel: %q %v", got, err)
	}
	// Writing, replacing and removing inside.
	f, err := c.OpenFile("/work/b.txt", os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := c.Rename("/work/b.txt", "/work/a.txt"); err == nil {
		t.Error("rename replaced an existing file (SFTP v3 refuses)")
	}
	if err := c.PosixRename("/work/b.txt", "/work/a.txt"); err != nil {
		t.Fatal(err)
	}
	if got, _ := read("/work/a.txt"); got != "new" {
		t.Errorf("after posix-rename: %q", got)
	}
	if err := c.Remove("/work"); err == nil {
		t.Error("removed a folder that is not empty")
	}
	if err := c.Remove("/work/a.txt"); err != nil {
		t.Fatal(err)
	}
	if err := c.Remove("/work"); err != nil {
		t.Fatal("remove an empty folder:", err)
	}
}

// / serves absolute paths; a folder that cannot be read lists the shown
// paths' next components under it, and / leaves out /proc, /sys and /dev.
func TestWholeFilesystem(t *testing.T) {
	// It serves Linux sandboxes: the test expects /proc, and a temporary
	// folder reached without links (macOS's /var is one).
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	base := t.TempDir()
	locked := filepath.Join(base, "locked")
	for _, d := range []string{filepath.Join(locked, "dev", "work"), filepath.Join(locked, "other")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, ".hidden"), []byte("yes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o311); err != nil { // no read: not listed
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	c := client(t, "/", filepath.Join(locked, "dev"), filepath.Join(locked, "gone", "x"))

	if b, err := c.Open(filepath.Join(base, ".hidden")); err != nil {
		t.Fatal("open by its absolute path:", err)
	} else {
		got, _ := io.ReadAll(b)
		b.Close()
		if string(got) != "yes" {
			t.Errorf("read %q", got)
		}
	}
	entries, err := c.ReadDir(locked)
	if err != nil {
		t.Fatal("list a folder that cannot be read:", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	// Run as root, the folder is read whole.
	if os.Geteuid() != 0 && (len(names) != 1 || names[0] != "dev" || !entries[0].IsDir()) {
		t.Errorf("listed %q, want only dev (shown; gone does not exist)", names)
	}
	if _, err := c.ReadDir(filepath.Join(locked, "dev")); err != nil {
		t.Error("a shown folder lists:", err)
	}
	link := filepath.Join(base, "ln")
	if err := os.Symlink(locked, link); err != nil {
		t.Fatal(err)
	}
	if entries, err := c.ReadDir(link); err != nil || (os.Geteuid() != 0 && len(entries) != 1) {
		t.Errorf("through a link: %v %v", entries, err)
	}
	// A shown path written through a link (/home/dev with /home a link)
	// shows when the link is listed.
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(locked, alias); err != nil {
		t.Fatal(err)
	}
	c2 := client(t, "/", filepath.Join(alias, "dev"))
	if entries, err := c2.ReadDir(alias); err != nil || (os.Geteuid() != 0 && len(entries) != 1) {
		t.Errorf("a shown path written through the link: %v %v", entries, err)
	}
	root, err := c.ReadDir("/")
	if err != nil {
		t.Fatal("list /:", err)
	}
	for _, e := range root {
		if e.Name() == "proc" || e.Name() == "sys" || e.Name() == "dev" {
			t.Errorf("/ lists %s", e.Name())
		}
	}
	if _, err := c.Stat("/proc/self"); err != nil {
		t.Error("/proc is left out of the list only:", err)
	}
}

// A rename between filesystems (here /dev/shm and the test's folder) is
// refused, and both stay as they were.
func TestMoveAcrossFilesystemsRefused(t *testing.T) {
	shm, err := os.MkdirTemp("/dev/shm", "iwato-move-")
	if err != nil {
		t.Skip("no /dev/shm to write:", err)
	}
	defer os.RemoveAll(shm)
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(shm, "a.txt"), []byte("one"), 0o640); err != nil {
		t.Fatal(err)
	}
	c := client(t, "/")
	if err := c.Rename(filepath.Join(shm, "a.txt"), filepath.Join(dst, "a.txt")); err == nil {
		t.Fatal("moved across filesystems")
	}
	if b, _ := os.ReadFile(filepath.Join(shm, "a.txt")); string(b) != "one" {
		t.Errorf("the source: %q", b)
	}
	if entries, _ := os.ReadDir(dst); len(entries) != 0 {
		t.Errorf("left in the destination: %v", entries)
	}
}

// A named pipe is not opened (it would block the request).
func TestNamedPipeRefused(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
		t.Skip("mkfifo:", err)
	}
	c := client(t, dir)
	done := make(chan error, 1)
	go func() {
		f, err := c.Open("/pipe")
		if err == nil {
			f.Close()
		}
		if _, lerr := c.ReadDir("/pipe"); lerr == nil {
			err = nil // listed: as wrong as opened
		} else if err == nil {
			err = lerr
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("opened a named pipe")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening a named pipe blocked")
	}
}
