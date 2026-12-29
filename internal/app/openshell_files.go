package app

import (
	"bytes"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
)

// conventionWorkspace is the workspace of the standard image (ADR 0005),
// whose daemon serves /.
const conventionWorkspace = "/sandbox"

// rgFilesScript lists the files under $1 (absolute; nothing when it is not
// there) as VS Code's quick open does: rg --files, hidden files too,
// following .gitignore in git repositories (not the global or parent ones,
// as VS Code's defaults), NUL-separated, not the globs after $1. Not links
// (VS Code follows them; a link in the home to / would list the system).
// Exit 127: no rg; 4: $1 cannot be listed; 2: something not readable (or
// rg refused its arguments).
const rgFilesScript = `[ -d "$1" ] || exit 0
command -v rg >/dev/null 2>&1 || exit 127
if command -v ls >/dev/null 2>&1 && ! ls -- "$1" >/dev/null 2>&1; then exit 4; fi
r=$1
shift
exec rg --files --hidden --no-ignore-global --no-ignore-parent --no-config --no-messages -0 "$@" -- "$r" 2>/dev/null`

// indexFilesScript lists every entry under $1 like rgFilesScript, with
// find where there is no rg: each prefixed with find's %y and %Y (its type
// and, for a link, its target's: f, d, l, N, …), without entering the
// folders that match the arguments after $1 (listed themselves), and
// without .gitignore. Exit 127: no find, or one without -printf (BusyBox);
// 1: something not readable.
const indexFilesScript = `command -v find >/dev/null 2>&1 || exit 127
find / -maxdepth 0 -printf '' >/dev/null 2>&1 || exit 127
[ -d "$1" ] || exit 0
r=$1
shift
exec find -H "$r" -mindepth 1 \( "$@" \) -prune -printf '%y%Y%p\0' -o -printf '%y%Y%p\0' 2>/dev/null`

// rgGlobs and indexPrunes leave out the folders heavyDir names, for rg and
// for find.
func rgGlobs() []string {
	var args []string
	for _, d := range slices.Sorted(maps.Keys(editorSkipDirs)) {
		args = append(args, "-g", "!"+d)
	}
	return append(args, "-g", "!**/go/pkg")
}

func indexPrunes() []string {
	var args []string
	for _, d := range slices.Sorted(maps.Keys(editorSkipDirs)) {
		args = append(args, "-name", d, "-o")
	}
	return append(args, "-path", "*/go/pkg")
}

// indexFiles lists at most limit entries under root (absolute) as the
// sandbox user: rg's files and the folders on their way, else find's
// entries (errNoFind without either). run runs a program there and returns
// at most maxIndexBytes of its output (true: cut there; the status is then 0).
func indexFiles(root string, limit int, run func(argv []string) ([]byte, bool, int, error)) ([]indexEntry, bool, error) {
	out, truncated, code, err := run(append([]string{"/bin/sh", "-c", rgFilesScript, "iwato-rg-files", root}, rgGlobs()...))
	if err != nil {
		return nil, false, err
	}
	if code == 4 {
		return nil, false, errNotIndexed
	}
	// rg refusing its arguments (an older one) says nothing and exits 2:
	// find lists the folder then.
	if code != 127 && !(code == 2 && len(out) == 0) {
		if code != 0 && code != 1 && code != 2 { // 1: no files, 2: some not readable
			return nil, false, fmt.Errorf("rg exited %d", code)
		}
		entries, cut := filesAndFolders(root, out, limit)
		return entries, truncated || cut, nil
	}
	out, truncated, code, err = run(append([]string{"/bin/sh", "-c", indexFilesScript, "iwato-index-files", root}, indexPrunes()...))
	switch {
	case err != nil:
		return nil, false, err
	case code == 127:
		return nil, false, errNoFind
	case code == 1 && len(out) == 0:
		return nil, false, errNotIndexed
	case code != 0 && code != 1: // 1: some folders not readable
		return nil, false, fmt.Errorf("find exited %d", code)
	}
	return parseIndex(out, truncated, limit)
}

// filesAndFolders turns rg's files under root into entries, with the
// folders on their way (rg lists files only), at most limit of them.
func filesAndFolders(root string, out []byte, limit int) ([]indexEntry, bool) {
	var entries []indexEntry
	seen := map[string]bool{}
	for _, f := range strings.Split(string(out), "\x00") {
		if f == "" {
			continue
		}
		var dirs []indexEntry
		for d := path.Dir(f); len(d) > len(root) && strings.HasPrefix(d, root+"/") && !seen[d]; d = path.Dir(d) {
			seen[d] = true
			dirs = append(dirs, indexEntry{d, 'd'})
		}
		if len(entries)+len(dirs)+1 > limit {
			return entries, true
		}
		entries = append(append(entries, dirs...), indexEntry{strings.Clone(f), 'f'}) // not a view of the whole output
	}
	return entries, false
}

// parseIndex reads indexFilesScript's output: files and folders, a link as
// what it leads to; broken links and other kinds (sockets, devices) are
// left out.
func parseIndex(out []byte, truncated bool, limit int) ([]indexEntry, bool, error) {
	var entries []indexEntry
	for len(out) > 0 {
		i := bytes.IndexByte(out, 0)
		if i < 0 {
			break
		}
		rec := out[:i]
		out = out[i+1:]
		if len(rec) < 3 || (rec[0] != 'f' && rec[0] != 'd' && rec[0] != 'l') || (rec[1] != 'f' && rec[1] != 'd') {
			continue
		}
		if len(entries) >= limit {
			return entries, true, nil
		}
		entries = append(entries, indexEntry{Path: string(rec[2:]), Kind: rec[1]})
	}
	return entries, truncated, nil
}
