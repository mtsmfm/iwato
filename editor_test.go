package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"iwato/internal/dav"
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

// An old index answers while the next read runs; a failed read leaves it in
// use, and only a fresh read reports the failure.
func TestFileIndexesKeepTheOld(t *testing.T) {
	var f fileIndexes
	ctx := context.Background()
	old := newFileIndex([]indexEntry{{"a", 'f'}}, false, "find")
	if x, err := f.get(ctx, "dev", false, func(context.Context) (*fileIndex, error) { return old, nil }); x != old || err != nil {
		t.Fatal(x, err)
	}
	old.at = time.Now().Add(-time.Hour)
	release := make(chan struct{})
	slow := func(context.Context) (*fileIndex, error) { <-release; return nil, errors.New("relay") }
	if x, err := f.get(ctx, "dev", false, slow); x != old || err != nil {
		t.Fatalf("stale: %v %v", x, err)
	}
	close(release)
	if _, err := f.get(ctx, "dev", true, func(context.Context) (*fileIndex, error) { return nil, errors.New("relay") }); err == nil {
		t.Fatal("a failed fresh read is reported")
	}
	if x, err := f.get(ctx, "dev", false, func(context.Context) (*fileIndex, error) { return nil, errors.New("relay") }); x != old || err != nil {
		t.Fatalf("after a failure: %v %v", x, err)
	}
	f.drop("dev")
}

// A search right after a failed first read (no index, tried just now)
// answers that read's error, without reading again or panicking.
func TestFileIndexesAfterAFailedFirstRead(t *testing.T) {
	var f fileIndexes
	ctx := context.Background()
	fail := func(context.Context) (*fileIndex, error) { return nil, errors.New("relay") }
	if _, err := f.get(ctx, "dev", false, fail); err == nil {
		t.Fatal("the failed read")
	}
	read := 0
	count := func(context.Context) (*fileIndex, error) { read++; return nil, errors.New("again") }
	if _, err := f.get(ctx, "dev", false, count); err == nil || read != 0 {
		t.Fatalf("right after: %v, read %d times", err, read)
	}
	f.drop("dev") // the lock is free
}
