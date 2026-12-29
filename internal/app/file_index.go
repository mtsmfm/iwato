package app

import (
	"context"
	"errors"
	"io/fs"
	"log"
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
// file and folder under the home and /tmp (indexRoots),
// with absolute paths, kept in Iwato and searched here, so the page sends
// only the query. Like VS Code's quick open it is read when the search (or
// the editor) opens, rg --files following .gitignore, and dropped when the
// sandbox starts or stops.
//
// The heavy folders (editorSkipDirs, go/pkg) are not entered (rg leaves
// them out, find lists them themselves): the whole home is ten to thirty
// times more entries, almost all caches.
// The rest of / (the system) is left to the tree.

const (
	maxIndexEntries  = 200000
	maxIndexBytes    = 32 << 20
	maxSearchResults = 200
)

// errNoFind: the sandbox has neither rg nor a find with -printf (BusyBox's
// has none): no search there.
var errNoFind = errCode("editor_no_list", nil, "ファイルの一覧を作れません (サンドボックスに rg も GNU の find もありません)")

// indexEntry is one absolute path, with its kind: 'f' (a file) or
// 'd' (a folder); a link has its target's.
type indexEntry struct {
	Path string
	Kind byte
}

// fileIndexRuntime lists at most limit entries under root (absolute) in
// the sandbox, as the sandbox user: errNoFind when it cannot, errNotIndexed
// when root cannot be read.
type fileIndexRuntime interface {
	IndexFiles(ctx context.Context, w Sandbox, root string, limit int) (entries []indexEntry, truncated bool, err error)
}

var errNotIndexed = errors.New("the folder cannot be read")

// indexRoot is a folder the search covers, with its share of the cap.
type indexRoot struct {
	path  string
	limit int
}

// indexRoots are the folders the search covers, each with its own cap so
// that none crowds another out: the home, /tmp (where agents leave files) and
// what an old sandbox keeps outside the home.
func indexRoots(root FilesRoot, sb Sandbox) []indexRoot {
	if root.Path != "/" {
		return []indexRoot{{root.Path, maxIndexEntries}}
	}
	roots := []indexRoot{{homeDir, maxIndexEntries * 8 / 10}, {"/tmp", maxIndexEntries / 10}}
	for _, p := range sb.LegacyPersist {
		roots = append(roots, indexRoot{p, maxIndexEntries / 10 / len(sb.LegacyPersist)})
	}
	return roots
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
		if e.Kind == 'd' { // as the page shows a folder: dir/ finds it
			x.low[i] += "/"
		}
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
	for i, w := range words { // a path pasted from a terminal
		words[i] = asciiLower(tildePath(w))
	}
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
		base := strings.TrimSuffix(low, "/")
		base = base[strings.LastIndexByte(base, '/')+1:]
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
	hits := []searchHit{} // not sized by limit, which comes from the request
	for _, m := range found[:min(limit, maxSearchResults, len(found))] {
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
			if strings.HasPrefix(c, w) {
				return false
			}
		}
	}
	return hidden
}

type fileIndexSlot struct {
	idx   *fileIndex
	build chan struct{} // open while a read runs
	again bool          // a refresh came while it ran: another read follows
	err   error         // the last read's
	used  time.Time
}

// maxIndexes is how many sandboxes' indexes are kept (the least recently
// used goes).
const maxIndexes = 4

type fileIndexes struct {
	mu sync.Mutex
	m  map[string]*fileIndexSlot
}

// get returns name's index, read as VS Code's quick open does: when the
// search opens (refresh), not on a timer. A read answers every caller
// waiting for it; meanwhile the previous index answers, and only a search
// without one (or one that asks to wait: the page's Refresh) waits for the
// read. A failed read leaves the previous index in use; its error goes to
// those that waited.
func (f *fileIndexes) get(ctx context.Context, name string, refresh, wait bool, read func(context.Context) (*fileIndex, error)) (*fileIndex, error) {
	f.mu.Lock()
	if f.m == nil {
		f.m = map[string]*fileIndexSlot{}
	}
	s := f.m[name]
	if s == nil {
		f.evict()
		s = &fileIndexSlot{}
		f.m[name] = s
	}
	s.used = time.Now()
	if refresh && s.build != nil {
		s.again = true // the running read may have passed what changed
	}
	// A sandbox without rg and find stays so until the page asks to read.
	if s.build == nil && (refresh || s.idx == nil && !errors.Is(s.err, errNoFind)) {
		f.start(s, read)
	}
	waits := s.build != nil && (wait || s.idx == nil)
	for waits && s.build != nil {
		build := s.build
		f.mu.Unlock()
		select {
		case <-build:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		f.mu.Lock()
		if !wait { // the first read that ends will do
			break
		}
	}
	defer f.mu.Unlock()
	if waits && s.err != nil || s.idx == nil {
		if s.err == nil {
			return nil, errors.New("no file index")
		}
		return nil, s.err
	}
	return s.idx, nil
}

// start reads s's index in the background, again when a refresh came
// meanwhile (s.again), with f.mu held.
func (f *fileIndexes) start(s *fileIndexSlot, read func(context.Context) (*fileIndex, error)) {
	done := make(chan struct{})
	s.build, s.again = done, false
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
		if s.again {
			f.start(s, read)
		}
		f.mu.Unlock()
		close(done)
	}()
}

// evict makes room for one more index (the least recently used goes).
func (f *fileIndexes) evict() {
	for len(f.m) >= maxIndexes {
		oldest := ""
		for k, s := range f.m {
			if oldest == "" || s.used.Before(f.m[oldest].used) {
				oldest = k
			}
		}
		delete(f.m, oldest)
	}
}

// drop forgets name's index (the sandbox started, stopped or went away).
// A read running finishes for those waiting on it, and is not kept.
func (f *fileIndexes) drop(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, name)
}

// editorSearch answers GET .../editor/search?q=Q[&refresh=1|wait]: the
// best matches and how many there are. refresh reads the index again (the
// page asks when the search or the editor opens), refresh=wait waits for
// that read.
func (s *Server) editorSearch(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	q := r.URL.Query().Get("q")
	limit := 100
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, maxSearchResults)
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	refresh := r.URL.Query().Get("refresh")
	x, err := s.fileIndexes.get(ctx, sb.Name, refresh != "", refresh == "wait", func(ctx context.Context) (*fileIndex, error) {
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

// readFileIndex reads every root in the sandbox (rg, else find): a root
// that cannot be read is left out, not failed. A runtime
// without find (the fake) walks SFTP instead.
func (s *Server) readFileIndex(ctx context.Context, sb Sandbox, root FilesRoot) (*fileIndex, error) {
	var entries []indexEntry
	truncated := false
	rt, ok := s.rt.(fileIndexRuntime)
	if !ok {
		err := s.files.DoAt(ctx, sb.Name, root.Path, "editor index", func(c *sftp.Client) error {
			var e error
			entries, truncated, e = walkIndex(ctx, c, root, indexRoots(root, sb))
			return e
		})
		if err != nil {
			return nil, err
		}
		return newFileIndex(entries, truncated, "sftp"), nil
	}
	for i, r := range indexRoots(root, sb) {
		list, cut, err := rt.IndexFiles(ctx, sb, r.path, r.limit)
		if errors.Is(err, errNotIndexed) { // left out, not too many
			continue
		}
		if err != nil && (i == 0 || errors.Is(err, errNoFind) || ctx.Err() != nil) {
			return nil, err
		}
		if err != nil { // another root than the first (the home): left out
			log.Printf("files: %s: search: %s: %v", sb.Name, r.path, english(err))
			continue
		}
		entries = append(entries, list...)
		truncated = truncated || cut
	}
	return newFileIndex(entries, truncated, "find"), nil
}

// heavyDir tells a folder the index lists but does not enter.
func heavyDir(p string) bool {
	return editorSkipDirs[path.Base(p)] || strings.HasSuffix(p, "/go/pkg")
}

// walkIndex lists roots over SFTP, as IndexFiles does with find, without
// following links, each within its cap. It reads at most maxEditorDirs
// folders.
func walkIndex(ctx context.Context, c *sftp.Client, root FilesRoot, roots []indexRoot) ([]indexEntry, bool, error) {
	var all []indexEntry
	cut := false
	read := 0
	for _, r := range roots {
		rel, err := root.sftpPath(r.path, true)
		if err != nil {
			continue
		}
		entries, rootCut := walkRoot(ctx, c, root, rel, r.limit, &read)
		all = append(all, entries...)
		cut = cut || rootCut
	}
	return all, cut, nil
}

func walkRoot(ctx context.Context, c *sftp.Client, root FilesRoot, top string, limit int, read *int) ([]indexEntry, bool) {
	var entries []indexEntry
	queue := []string{top} // SFTP's paths
	for ; len(queue) > 0; *read++ {
		if *read >= maxEditorDirs || ctx.Err() != nil {
			return entries, true
		}
		dir := queue[0]
		queue = queue[1:]
		list, err := c.ReadDir(dir)
		if err != nil {
			continue // a root not there, a folder not readable
		}
		for _, e := range list {
			if len(entries) >= limit {
				return entries, true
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
	return entries, false
}
