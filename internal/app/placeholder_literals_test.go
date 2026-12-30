package app

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// placeholderPrefix is how OpenShell's credential placeholders start. It is
// assembled so that no file in the repository contains it verbatim: once the
// sequence reaches an agent's conversation, the API refuses every later request.
const placeholderPrefix = "openshell:" + "resolve:env"

// TestNoPlaceholderLiterals keeps the placeholder's form out of the repository,
// and fake Tailscale keys whole: GitHub's secret scanning reports them, so
// tests assemble them ("tskey" + "-auth-…").
func TestNoPlaceholderLiterals(t *testing.T) {
	needle := []byte(placeholderPrefix)
	tskey := regexp.MustCompile(`tskey-(auth|client|api)-[A-Za-z0-9]`)
	tailnet := regexp.MustCompile(`tail[0-9a-f]{4,}\.ts\.net`)
	root := repoRoot()
	var files []string
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	if out, err := cmd.Output(); err == nil {
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" {
				files = append(files, f)
			}
		}
	} else {
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			if d.IsDir() {
				switch filepath.ToSlash(rel) {
				case ".git", "dist", "web/vendor/fonts":
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type().IsRegular() {
				files = append(files, rel)
			}
			return nil
		})
	}
	if len(files) == 0 {
		t.Fatal("no files to check")
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			continue // deleted in the working tree, or a symlink to a directory
		}
		if tskey.Match(b) {
			t.Errorf("%s contains a Tailscale key's form verbatim; assemble it (\"tskey\" + \"-auth-…\")", f)
		}
		for _, name := range tailnet.FindAllString(string(b), -1) {
			if !strings.HasPrefix(name, "tail0000") && !strings.HasPrefix(name, "tail1234") {
				t.Errorf("%s contains what looks like a real tailnet's name, %s; use tail0000.ts.net", f, name)
			}
		}
		if bytes.Contains(b, needle) {
			t.Errorf("%s contains an OpenShell placeholder's prefix verbatim; assemble it (e.g. placeholderPrefix, or \"openshell:\"\"resolve:env\" in shell)", f)
		}
	}
}
