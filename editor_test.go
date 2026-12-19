package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"iwato/internal/dav"
	"iwato/internal/rootsftp"
)

func TestFilesRootPath(t *testing.T) {
	home, whole := FilesRoot{Path: homeDir}, FilesRoot{Path: "/"}
	for _, p := range []string{"work/x", "..", "/home/dev/../x", "/home/dev/a/..", "~/x", "/a\x00b", ""} {
		if _, err := whole.sftpPath(p, false); !errors.Is(err, errEditorPath) {
			t.Errorf("sftpPath(%q): %v", p, err)
		}
	}
	for _, c := range []struct {
		root      FilesRoot
		p, want   string
		dir       bool
		wantError error
	}{
		{whole, "/home/dev/work//x.go", "home/dev/work/x.go", false, nil},
		{whole, "/tmp/", "tmp", true, nil},
		{whole, "/", ".", true, nil},
		{whole, "/", "", false, errEditorNotFile},
		{home, "/home/dev/work/x.go", "work/x.go", false, nil},
		{home, "/home/dev", ".", true, nil},
		{home, "/home/devx/a", "", false, errEditorOutside},
		{home, "/tmp/a", "", false, errEditorOutside},
	} {
		got, err := c.root.sftpPath(c.p, c.dir)
		if got != c.want || !errors.Is(err, c.wantError) {
			t.Errorf("%s: sftpPath(%q) = %q, %v", c.root.Path, c.p, got, err)
		}
	}
	if got := home.abs("."); got != homeDir {
		t.Errorf("abs: %q", got)
	}
}

// A save names the version it was edited from: it is refused once the file
// changed (or went away), unless forced, and a binary file is not opened.
func TestEditorSaveConflict(t *testing.T) {
	m := dav.NewMemServer()
	if err := m.WriteFile("a.txt", []byte("one\n")); err != nil {
		t.Fatal(err)
	}
	_ = m.WriteFile("bin", []byte("x\x00y"))
	c, err := dav.NewClient(m.Transport())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	data, err := readEditorFile(c, "a.txt")
	if err != nil || string(data) != "one\n" {
		t.Fatalf("read: %q, %v", data, err)
	}
	base := editorVersion(data)
	v, err := saveEditorFile(c, "a.txt", []byte("two\n"), base, false)
	if err != nil || v != editorVersion([]byte("two\n")) {
		t.Fatalf("save: %q, %v", v, err)
	}
	// Saving again from the first version: someone else's save came between.
	if _, err := saveEditorFile(c, "a.txt", []byte("three\n"), base, false); !errors.Is(err, errEditorChanged) {
		t.Fatalf("a stale save: %v", err)
	}
	if _, err := saveEditorFile(c, "a.txt", []byte("three\n"), base, true); err != nil {
		t.Fatalf("an overwrite: %v", err)
	}
	if data, _ := readEditorFile(c, "a.txt"); string(data) != "three\n" {
		t.Fatalf("after the overwrite: %q", data)
	}
	if _, err := saveEditorFile(c, "gone.txt", []byte("x"), base, false); !errors.Is(err, errEditorChanged) {
		t.Fatalf("a removed file: %v", err)
	}
	if _, err := readEditorFile(c, "bin"); !errors.Is(err, errEditorBinary) {
		t.Fatalf("a binary file: %v", err)
	}
	// No temporary file is left next to it.
	entries, _ := c.ReadDir(".")
	if len(entries) != 2 {
		t.Fatalf("entries after the saves: %d", len(entries))
	}
}

func TestParseIndex(t *testing.T) {
	out := []byte("dd/w\x00ff/w/a b.txt\x00lf/w/link\x00ld/w/dlink\x00lN/w/broken\x00ss/w/sock\x00ff/w/\nnl\x00ffcut")
	got, truncated, _ := parseIndex(out, true, maxIndexEntries)
	want := []indexEntry{{"/w", 'd'}, {"/w/a b.txt", 'f'}, {"/w/link", 'f'}, {"/w/dlink", 'd'}, {"/w/\nnl", 'f'}}
	if !slices.Equal(got, want) || !truncated {
		t.Fatalf("got %q %v", got, truncated)
	}
}

func TestHiddenUnasked(t *testing.T) {
	for _, c := range []struct {
		path   string
		dotted []string
		want   bool
	}{
		{"web/app.js", nil, false},
		{".vscode/app.js", nil, true},
		{".vscode/app.js", []string{".js"}, true},
		{"a/.env", []string{".env"}, false},
		{".git/config", []string{".git"}, false},
	} {
		if got := hiddenUnasked(c.path, c.dotted); got != c.want {
			t.Errorf("%s %q: %v", c.path, c.dotted, got)
		}
	}
}

// The index is read when there is none and when refresh asks (the search
// opens); meanwhile the previous one answers, and only wait waits. A failed
// read leaves the previous index in use and its error to those that
// waited.
func TestFileIndexes(t *testing.T) {
	var f fileIndexes
	ctx := context.Background()
	first := newFileIndex([]indexEntry{{"/a", 'f'}}, false, "find")
	if x, err := f.get(ctx, "dev", false, false, func(context.Context) (*fileIndex, error) { return first, nil }); x != first || err != nil {
		t.Fatal("the first read is waited for:", x, err)
	}
	release := make(chan struct{})
	second := newFileIndex([]indexEntry{{"/b", 'f'}}, false, "find")
	slow := func(context.Context) (*fileIndex, error) { <-release; return second, nil }
	if x, err := f.get(ctx, "dev", true, false, slow); x != first || err != nil {
		t.Fatal("refresh: the previous answers meanwhile:", x, err)
	}
	if x, err := f.get(ctx, "dev", false, false, slow); x != first || err != nil {
		t.Fatal("typing during the read:", x, err)
	}
	close(release)
	if x, err := f.get(ctx, "dev", false, true, slow); x != second || err != nil {
		t.Fatal("wait: the new one:", x, err)
	}
	fail := func(context.Context) (*fileIndex, error) { return nil, errors.New("relay") }
	if _, err := f.get(ctx, "dev", true, true, fail); err == nil {
		t.Fatal("a failed read is told to those that waited")
	}
	if x, err := f.get(ctx, "dev", false, false, fail); x != second || err != nil {
		t.Fatal("after a failure, the previous answers:", x, err)
	}
	f.drop("dev")
	if _, err := f.get(ctx, "dev", false, false, fail); err == nil {
		t.Fatal("dropped, with no index: the read's error")
	}
}

// rg lists files only: the folders on their way under the root are added
// once, within the cap.
func TestFilesAndFolders(t *testing.T) {
	out := []byte("/r/a/b.txt\x00/r/a/c.txt\x00/r/d.txt\x00")
	got, cut := filesAndFolders("/r", out, 10)
	want := []indexEntry{{"/r/a", 'd'}, {"/r/a/b.txt", 'f'}, {"/r/a/c.txt", 'f'}, {"/r/d.txt", 'f'}}
	if !slices.Equal(got, want) || cut {
		t.Fatalf("got %q %v", got, cut)
	}
	if got, cut := filesAndFolders("/r", out, 3); len(got) != 3 || !cut {
		t.Fatalf("capped: %q %v", got, cut)
	}
}

// At most maxIndexes sandboxes' indexes are kept: the least recently used
// goes.
func TestFileIndexesKeepFew(t *testing.T) {
	var f fileIndexes
	ctx := context.Background()
	read := func(context.Context) (*fileIndex, error) { return newFileIndex(nil, false, "find"), nil }
	for i := range maxIndexes + 1 {
		if _, err := f.get(ctx, fmt.Sprint("sb", i), false, false, read); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.m) != maxIndexes || f.m["sb0"] != nil {
		t.Fatalf("kept %d, sb0 there: %v", len(f.m), f.m["sb0"] != nil)
	}
}

// A refresh during a read has one more read follow, and waiting for it
// (Refresh the list) gets that one.
func TestFileIndexesRefreshDuringARead(t *testing.T) {
	var f fileIndexes
	ctx := context.Background()
	release := make(chan struct{})
	reads := 0
	read := func(context.Context) (*fileIndex, error) {
		reads++
		if reads == 1 {
			<-release
		}
		return newFileIndex([]indexEntry{{fmt.Sprint("/r", reads), 'f'}}, false, "find"), nil
	}
	go func() { time.Sleep(50 * time.Millisecond); close(release) }()
	if _, err := f.get(ctx, "dev", true, false, read); err != nil { // the first, waited for (no index)
		t.Fatal(err)
	}
	release2 := make(chan struct{})
	read2 := func(c context.Context) (*fileIndex, error) {
		if reads == 1 {
			<-release2
		}
		return read(c)
	}
	_, _ = f.get(ctx, "dev", true, false, read2) // starts read 2 (slow), answers read 1's
	go func() { time.Sleep(50 * time.Millisecond); close(release2) }()
	x, err := f.get(ctx, "dev", true, true, read2) // during read 2: read 3 follows, waited for
	if err != nil || x.entries[0].Path != "/r3" {
		t.Fatalf("got %v %v (reads %d)", x, err, reads)
	}
}

// A folder copied into itself through a link, on the sandbox's SFTP
// server (rootsftp), which follows links: the tree is listed before the
// copy, so it is copied once and the copy ends.
func TestCopyTreeIntoItselfThroughALink(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "sub", "a.txt"), []byte("a"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src/sub", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	toServer, fromClient := io.Pipe()
	toClient, fromServer := io.Pipe()
	go func() { _ = rootsftp.Serve(dir, nil, toServer, fromServer) }()
	c, err := sftp.NewClientPipe(toClient, fromClient)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fi, err := c.Lstat("/src")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- copyTree(c, "/src", "/link/src", fi) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the copy did not end")
	}
	for p, want := range map[string]bool{"src/sub/src/sub/a.txt": true, "src/sub/src/sub/src": false} {
		if _, err := os.Lstat(filepath.Join(dir, p)); (err == nil) != want {
			t.Errorf("%s: %v", p, err)
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "src/sub/src/sub/a.txt")); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("the copy's permissions: %v %v", fi, err)
	}
}
