package main

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"iwato/internal/dav"
)

// The editor's file search (quick open): one index per sandbox of every
// file and folder under the home, /tmp and the workspace (indexRoots),
// with absolute paths, kept in Iwato and searched here, so the page sends
// only the query. It is read again when older than
// fileIndexTTL (in the background: the search answers from the older one
// meanwhile), and dropped when unused for fileIndexIdle.
//
// The heavy folders (editorSkipDirs, go/pkg) are listed but not entered:
// the whole home is ten to thirty times more entries, almost all caches.
// The rest of / (the system) is left to the tree.

const (
	fileIndexTTL     = 30 * time.Second
	fileIndexIdle    = 10 * time.Minute
	maxIndexEntries  = 200000
	maxIndexBytes    = 32 << 20
	maxSearchResults = 200
)

// errNoFind: the sandbox has no find with -printf; the index walks SFTP.
var errNoFind = errors.New("no find with -printf in the sandbox")

// indexEntry is one absolute path, with its kind: 'f' (a file) or
// 'd' (a folder); a link has its target's.
type indexEntry struct {
	Path string
	Kind byte
}

// fileIndexRuntime lists every entry under roots (absolute) in the
// sandbox, as the sandbox user: errNoFind when it cannot.
type fileIndexRuntime interface {
	IndexFiles(ctx context.Context, w Sandbox, roots []string) (entries []indexEntry, truncated bool, err error)
}

// indexRoots are the folders the search covers: with the files from /,
// /tmp (where agents leave files), the workspace and the home, the large
// one last so that the cap (maxIndexEntries) never leaves the others out;
// otherwise the files' root (an older daemon's home).
func indexRoots(root FilesRoot) []string {
	if root.Path == "/" {
		return []string{"/tmp", conventionWorkspace, homeDir}
	}
	return []string{root.Path}
}

type fileIndex struct {
	entries   []indexEntry
	low       []string // entries' paths as the page shows them (~ for the home), ASCII lowercased
	truncated bool
	via       string // "find" or "sftp"
	at        time.Time
}

func newFileIndex(entries []indexEntry, truncated bool, via string) *fileIndex {
	x := &fileIndex{entries: entries, low: make([]string, len(entries)), truncated: truncated, via: via, at: time.Now()}
	for i, e := range entries {
		x.low[i] = asciiLower(tildePath(e.Path))
	}
	return x
}

// tildePath is p as the page shows it, the home as ~: the words match
// that (dev in /home/dev narrows nothing; ~/work is a word).
func tildePath(p string) string {
	if p == homeDir || strings.HasPrefix(p, homeDir+"/") {
		return "~" + p[len(homeDir):]
	}
	return p
}

// asciiLower lowercases A-Z only, so that offsets stay the page's (which
// marks the matches) and the index keeps one copy per case.
func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if 'A' <= s[i] && s[i] <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if 'A' <= b[j] && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

type searchHit struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir,omitempty"`
}

// search finds the entries whose path contains every word of q (any case):
// a name that is a word (or the word and an extension) first, then names
// that start with one, then names that hold one, then the home's, then
// shorter paths. Hidden paths (a component starting with a dot) come after
// the rest unless a word starts with a dot. total counts every match.
func (x *fileIndex) search(q string, limit int) ([]searchHit, int) {
	words := strings.Fields(asciiLower(q))
	if len(words) == 0 {
		return []searchHit{}, 0
	}
	// A dot starting a word or a part of one asks for hidden names (.env,
	// work/.git).
	var dotted []string
	for _, w := range words {
		for _, part := range strings.Split(w, "/") {
			if part != "" && part[0] == '.' {
				dotted = append(dotted, part)
			}
		}
	}
	type match struct {
		i     int
		score int
	}
	var found []match
	for i, low := range x.low {
		ok := true
		for _, w := range words {
			if !strings.Contains(low, w) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		base := low[strings.LastIndexByte(low, '/')+1:]
		score := 0
		for _, w := range words {
			switch {
			case base == w:
				score += 30
			case strings.HasPrefix(base, w+"."):
				score += 25
			case strings.HasPrefix(base, w):
				score += 20
			case strings.Contains(base, w):
				score += 10
			}
		}
		if hiddenUnasked(low, dotted) {
			score -= 100
		}
		found = append(found, match{i, score})
	}
	slices.SortFunc(found, func(a, b match) int {
		if a.score != b.score {
			return b.score - a.score
		}
		pa, pb := x.entries[a.i].Path, x.entries[b.i].Path
		if ha, hb := strings.HasPrefix(pa, homeDir+"/"), strings.HasPrefix(pb, homeDir+"/"); ha != hb {
			if ha {
				return -1
			}
			return 1
		}
		if len(pa) != len(pb) {
			return len(pa) - len(pb)
		}
		return strings.Compare(pa, pb)
	})
	hits := make([]searchHit, 0, min(limit, len(found)))
	for _, m := range found[:min(limit, len(found))] {
		e := x.entries[m.i]
		hits = append(hits, searchHit{Path: e.Path, Dir: e.Kind == 'd'})
	}
	return hits, len(found)
}

// hiddenUnasked tells a path with a hidden component (one starting with a
// dot) that none of the dotted words starts: `.env` asks for a/.env, an
// extension like `.js` asks for no hidden path.
func hiddenUnasked(low string, dotted []string) bool {
	if low[0] != '.' && !strings.Contains(low, "/.") {
		return false
	}
	hidden := false
	for _, c := range strings.Split(low, "/") {
		if c == "" || c[0] != '.' {
			continue
		}
		hidden = true
		for _, w := range dotted {
			// The word may run on into the next components (.git/c).
			if strings.HasPrefix(c, w) || strings.HasPrefix(w, c+"/") {
				return false
			}
		}
	}
	return hidden
}

type fileIndexSlot struct {
	idx   *fileIndex
	build chan struct{} // open while a read runs
	err   error         // the last read's
	idle  *time.Timer   // drops the slot fileIndexIdle after its last use
}

type fileIndexes struct {
	mu sync.Mutex
	m  map[string]*fileIndexSlot
}

// get returns name's index. Without one, or when fresh asks, it waits for
// a read (one for every caller waiting); an index older than fileIndexTTL
// is answered while a read runs for the next search. A failed read leaves
// the previous index in use: its error is returned only to a fresh read
// and when there is no index.
func (f *fileIndexes) get(ctx context.Context, name string, fresh bool, read func(context.Context) (*fileIndex, error)) (*fileIndex, error) {
	f.mu.Lock()
	if f.m == nil {
		f.m = map[string]*fileIndexSlot{}
	}
	s := f.m[name]
	if s == nil {
		s = &fileIndexSlot{}
		f.m[name] = s
		var drop func()
		drop = func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.m[name] != s {
				return
			}
			if s.build != nil {
				s.idle.Reset(fileIndexIdle)
				return
			}
			delete(f.m, name)
		}
		s.idle = time.AfterFunc(fileIndexIdle, func() { drop() })
	} else {
		s.idle.Reset(fileIndexIdle)
	}
	if s.build == nil && (fresh || s.idx == nil || time.Since(s.idx.at) > fileIndexTTL) {
		done := make(chan struct{})
		s.build = done
		go func() {
			// Not the request's context: a closed page must not leave the
			// others waiting on a cancelled read.
			rctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			idx, err := read(rctx)
			cancel()
			f.mu.Lock()
			if err == nil {
				s.idx = idx
			}
			s.err, s.build = err, nil
			f.mu.Unlock()
			close(done)
		}()
	}
	build := s.build
	wait := build != nil && (fresh || s.idx == nil)
	f.mu.Unlock()
	if wait {
		select {
		case <-build:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if s.idx != nil && (!fresh || s.err == nil) {
		return s.idx, nil
	}
	if s.err != nil {
		return nil, s.err
	}
	return nil, errors.New("no file index")
}

// drop forgets name's index (the sandbox started, stopped or went away).
// A read running finishes for those waiting on it, and is not kept.
func (f *fileIndexes) drop(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s := f.m[name]; s != nil {
		s.idle.Stop()
		delete(f.m, name)
	}
}

// editorSearch answers GET .../editor/search?q=Q[&refresh=1]: the best
// matches and how many there are. An empty q only reads the index (the
// page asks when the search opens, so typing finds it ready).
func (s *Server) editorSearch(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	q := r.URL.Query().Get("q")
	limit := 100
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, maxSearchResults)
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	x, err := s.fileIndexes.get(ctx, sb.Name, r.URL.Query().Get("refresh") != "", func(ctx context.Context) (*fileIndex, error) {
		if s.rt.Status(ctx, sb).State != "running" {
			return nil, dav.ErrStopped
		}
		return s.readFileIndex(ctx, sb, root)
	})
	if err != nil {
		if r.Context().Err() != nil { // the page went away
			return
		}
		editorFail(w, sb.Name, "search", err)
		return
	}
	hits, total := x.search(q, limit)
	jsonResponse(w, 200, map[string]any{"results": hits, "total": total, "entries": len(x.entries), "truncated": x.truncated, "via": x.via})
}

func (s *Server) readFileIndex(ctx context.Context, sb Sandbox, root FilesRoot) (*fileIndex, error) {
	roots := indexRoots(root)
	if rt, ok := s.rt.(fileIndexRuntime); ok {
		entries, truncated, err := rt.IndexFiles(ctx, sb, roots)
		if err == nil {
			return newFileIndex(entries, truncated, "find"), nil
		}
		if !errors.Is(err, errNoFind) {
			return nil, err
		}
	}
	var entries []indexEntry
	truncated := false
	err := s.files.DoAt(ctx, sb.Name, root.Path, "editor index", func(c *sftp.Client) error {
		var e error
		entries, truncated, e = walkIndex(ctx, c, root, roots)
		return e
	})
	if err != nil {
		return nil, err
	}
	return newFileIndex(entries, truncated, "sftp"), nil
}

// heavyDir tells a folder the index lists but does not enter.
func heavyDir(p string) bool {
	return editorSkipDirs[path.Base(p)] || strings.HasSuffix(p, "/go/pkg")
}

// walkIndex lists roots over SFTP, as IndexFiles does with find, without
// following links. It reads at most maxEditorDirs folders.
func walkIndex(ctx context.Context, c *sftp.Client, root FilesRoot, roots []string) ([]indexEntry, bool, error) {
	var entries []indexEntry
	var queue []string // SFTP's paths
	for _, r := range roots {
		if rel, err := root.sftpPath(r, true); err == nil {
			queue = append(queue, rel)
		}
	}
	for read := 0; len(queue) > 0; read++ {
		if read >= maxEditorDirs || ctx.Err() != nil {
			return entries, true, nil
		}
		dir := queue[0]
		queue = queue[1:]
		list, err := c.ReadDir(dir)
		if err != nil {
			continue // a root not there, a folder not readable
		}
		for _, e := range list {
			if len(entries) >= maxIndexEntries {
				return entries, true, nil
			}
			name := path.Join(dir, e.Name())
			full := root.abs(name)
			switch {
			case e.IsDir():
				entries = append(entries, indexEntry{full, 'd'})
				if !heavyDir(full) {
					queue = append(queue, name)
				}
			case e.Mode().IsRegular():
				entries = append(entries, indexEntry{full, 'f'})
			case e.Mode()&fs.ModeSymlink != 0:
				if fi, err := c.Stat(name); err == nil && fi.IsDir() {
					entries = append(entries, indexEntry{full, 'd'})
				} else if err == nil && fi.Mode().IsRegular() {
					entries = append(entries, indexEntry{full, 'f'})
				}
			}
		}
	}
	return entries, false, nil
}
