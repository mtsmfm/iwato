package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pkg/sftp"

	"iwato/internal/dav"
)

// The files tab (ファイル, web/editor.js): the page lists the sandbox's
// files (the SFTP root, FilesRoot), opens a text file, edits it and saves
// it, uploads and downloads files, through the same SFTP pool as the
// network drive's WebDAV. The page's session
// has full access, as with the terminal. Routes:
//
//	GET  /api/sandboxes/NAME/editor/root                        where the files are (FilesRoot) and whether ~/work is there
//	GET  /api/sandboxes/NAME/editor/search?q=Q[&refresh=1]     the files and folders whose path has Q's words (file_index.go)
//	GET  /api/sandboxes/NAME/editor/dir?path=DIR                 one directory's entries (the tree)
//	GET  /api/sandboxes/NAME/editor/file?path=PATH              a file's text and version
//	GET  /api/sandboxes/NAME/editor/raw?path=PATH               an image's bytes (the preview)
//	GET  /api/sandboxes/NAME/editor/stat?path=PATH              a file's size and modification time (the preview follows changes), or a folder's (dir)
//	GET  /api/sandboxes/NAME/editor/media?path=PATH             audio or video, streamed (Range)
//	GET  /api/sandboxes/NAME/editor/resolve?path=P&term=T       a path printed in terminal T, as a file under the root
//	GET  /api/sandboxes/NAME/editor/download?path=PATH          a file to save (attachment, Range), a folder as a zip
//	POST /api/sandboxes/NAME/editor/file                         save {path, content, base, force}
//	POST /api/sandboxes/NAME/editor/upload?path=PATH[&replace=1] write the body to the file (its folders made; empty: a new file)
//	POST /api/sandboxes/NAME/editor/mkdir?path=PATH             make a folder (and the missing ones above it)
//	POST /api/sandboxes/NAME/editor/delete?path=PATH            delete a file, a link (not what it leads to) or a folder with what is in it
//	POST /api/sandboxes/NAME/editor/rename?path=PATH&to=PATH    rename or move a file or folder, never over another
//	POST /api/sandboxes/NAME/editor/copy?path=PATH&to=PATH      copy a file or folder; a name taken gets " (2)" and so on
//
// Paths are absolute (resolve's is as the terminal printed it), under the
// SFTP root (FilesRoot: / with the daemon's SFTP server). A version is the
// content's SHA-256: a save names the version it was edited from (base)
// and is refused (409, "changed") when the file is no longer that, unless
// forced.
//
// The raw route serves only images a browser shows (editorImageType, by
// the content, not the name), under a CSP that sandboxes it and nosniff:
// it never serves the sandbox's HTML or script as this origin's page. The
// media route does the same with the type from the name's extension
// (editorMediaTypes): a name it does not know is refused. The download
// route sends any file, but only as an attachment of no type.

const (
	maxEditorBytes = 5 << 20
	// The search's SFTP walk (without find) reads at most this many
	// directories.
	maxEditorDirs = 20000
	// The tree shows at most this many entries of a directory.
	maxEditorDirEntries = 2000
	// The image preview reads at most this much.
	maxEditorImageBytes = 20 << 20
)

var (
	errEditorPath       = errCode("editor_path", nil, "パスは / で始まる絶対パスで指定してください (.. は使えません)")
	errEditorBinary     = errCode("editor_binary", nil, "テキストではない (バイナリの) ファイルは開けません")
	errEditorLarge      = errCode("editor_too_large", map[string]any{"max": maxEditorBytes >> 20}, fmt.Sprintf("ファイルが大きすぎます (%d MB まで)", maxEditorBytes>>20))
	errEditorChanged    = errCode("editor_changed", nil, "ファイルはほかで変更されています")
	errEditorExists     = errCode("editor_exists", nil, "同じ名前のファイルがあります")
	errEditorNotFile    = errCode("editor_not_file", nil, "ファイルではありません")
	errEditorIntoItself = errCode("editor_into_itself", nil, "フォルダーをその中へは移動もコピーもできません")
	errEditorReadOnly   = errCode("editor_read_only", nil, "ホームの外は読み取り専用です")
	errEditorImage      = errCode("editor_not_image", nil, "テキストでも画像でもない (バイナリの) ファイルは開けません")
	errEditorMedia      = errCode("editor_not_media", nil, "音声・動画として開ける種類のファイルではありません")
	errEditorImageLarge = errCode("editor_image_too_large", map[string]any{"max": maxEditorImageBytes >> 20}, fmt.Sprintf("画像が大きすぎます (%d MB まで)", maxEditorImageBytes>>20))
	// errEditorOutside: a path is not under the root (FilesRoot.sftpPath
	// wraps it with the root).
	errEditorOutside = errors.New("outside the editor's root")
	// errEditorNoDir: the folder to list does not exist.
	errEditorNoDir = errCode("editor_no_dir", nil, "フォルダーがありません")
)

// editorSkipDirs are heavy trees nobody edits by hand: the search does not
// enter them (find lists them, rg leaves them out), the tree does not
// expand them by itself.
var editorSkipDirs = map[string]bool{".git": true, "node_modules": true, ".cache": true, ".rustup": true, ".cargo": true, ".npm": true, "target": true, ".local": true, ".venv": true, "__pycache__": true}

// editorVersion is a content's version: its SHA-256.
func editorVersion(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// editorText checks that data is text the editor takes: UTF-8 without NUL.
func editorText(data []byte) error {
	if slices.Contains(data, 0) || !utf8.Valid(data) {
		return errEditorBinary
	}
	return nil
}

// readEditorFile reads a text file (following a link, as an editor does).
func readEditorFile(c *sftp.Client, p string) ([]byte, error) {
	fi, err := c.Stat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errEditorNotFile
	}
	if fi.Size() > maxEditorBytes {
		return nil, errEditorLarge
	}
	f, err := c.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEditorBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxEditorBytes {
		return nil, errEditorLarge
	}
	return data, editorText(data)
}

// saveEditorFile writes data to p unless the file changed since the page
// read version base (any version when force). A regular file is replaced
// atomically, keeping its mode (dav.WriteFile); a link is written through
// in place, so that it stays a link. The answer is the new version.
func saveEditorFile(c *sftp.Client, p string, data []byte, base string, force bool) (string, error) {
	link, err := c.Lstat(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var fi os.FileInfo
	if err == nil {
		if fi, err = c.Stat(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	if fi != nil && !fi.Mode().IsRegular() {
		return "", errEditorNotFile
	}
	if !force {
		if fi == nil {
			// Removed (or never there) since the page read it.
			return "", errEditorChanged
		}
		cur, err := readEditorFile(c, p)
		if err != nil && !errors.Is(err, errEditorBinary) {
			if errors.Is(err, errEditorLarge) {
				return "", errEditorChanged
			}
			return "", err
		}
		if editorVersion(cur) != base {
			return "", errEditorChanged
		}
	}
	if link != nil && link.Mode()&fs.ModeSymlink != 0 && fi != nil {
		f, err := c.OpenFile(p, os.O_WRONLY|os.O_TRUNC)
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
	} else if err := dav.WriteFile(c, p, data, fi); err != nil {
		return "", err
	}
	return editorVersion(data), nil
}

// editorEntry is a directory's entry in the tree. A link's To is what it
// leads to ("dir", "file", or "" when it leads nowhere or elsewhere): the
// tree does not expand a link, and opens it only as a file.
type editorEntry struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"` // "dir", "file", "symlink" or "other"
	To    string `json:"to,omitempty"`
	Size  int64  `json:"size,omitempty"`
	MTime int64  `json:"mtime,omitempty"` // Unix seconds
	Heavy bool   `json:"heavy,omitempty"` // one of editorSkipDirs: not searched
}

// editorDir is one directory's listing for the editor's file list.
type editorDir struct {
	Path      string        `json:"path"`
	Entries   []editorEntry `json:"entries"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
}

func editorKind(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "dir"
	case m.IsRegular():
		return "file"
	case m&fs.ModeSymlink != 0:
		return "symlink"
	}
	return "other"
}

// readEditorDir lists the directory dir: directories first, then by name
// (ignoring case), at most limit entries, without the temporary files of
// writes in progress (dav.IsTemp). A link is not followed beyond a Stat to
// say what it leads to.
func readEditorDir(c *sftp.Client, dir string, limit int) (*editorDir, error) {
	fi, err := c.Stat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, err
		}
		return nil, errEditorNoDir
	}
	if !fi.IsDir() {
		return nil, errEditorNoDir
	}
	infos, err := c.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]editorEntry, 0, len(infos))
	for _, e := range infos {
		if e.Name() == "." || e.Name() == ".." || e.Name() == "" || strings.Contains(e.Name(), "/") || dav.IsTemp(e.Name()) {
			continue
		}
		v := editorEntry{Name: e.Name(), Kind: editorKind(e.Mode()), MTime: e.ModTime().Unix()}
		switch v.Kind {
		case "dir":
			v.Heavy = editorSkipDirs[v.Name]
		case "file":
			v.Size = e.Size()
		}
		entries = append(entries, v)
	}
	slices.SortFunc(entries, func(a, b editorEntry) int {
		if (a.Kind == "dir") != (b.Kind == "dir") {
			if a.Kind == "dir" {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	out := &editorDir{Path: dir, Total: len(entries)}
	if len(entries) > limit {
		entries, out.Truncated = entries[:limit], true
	}
	for i := range entries {
		if entries[i].Kind != "symlink" {
			continue
		}
		if to, err := c.Stat(path.Join(dir, entries[i].Name)); err == nil {
			if k := editorKind(to.Mode()); k == "dir" || k == "file" {
				entries[i].To = k
				entries[i].MTime = to.ModTime().Unix()
				if k == "file" {
					entries[i].Size = to.Size()
				}
			}
		}
	}
	out.Entries = entries
	return out, nil
}

// editorImageTypes and ICO, AVIF and SVG (editorImageType) are the images
// the preview serves. Anything else is refused: the route must not hand
// the browser HTML, script or a type it might render as a page.
var editorImageTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/bmp": true}

// editorImageType tells an image's type from its content ("" when it is
// not one the preview serves). The name is not trusted.
func editorImageType(data []byte) string {
	if t := http.DetectContentType(data); editorImageTypes[t] {
		return t
	}
	switch {
	case len(data) >= 6 && string(data[:4]) == "\x00\x00\x01\x00" && (data[4] != 0 || data[5] != 0):
		return "image/x-icon"
	case isAVIF(data):
		return "image/avif"
	case isSVG(data):
		return "image/svg+xml"
	}
	return ""
}

// isAVIF: an ISO BMFF ftyp box naming the avif (or avis) brand.
func isAVIF(data []byte) bool {
	if len(data) < 16 || string(data[4:8]) != "ftyp" {
		return false
	}
	size := int(binary.BigEndian.Uint32(data[:4]))
	if size < 16 || size > len(data) {
		size = min(len(data), 256)
	}
	for i := 8; i+4 <= size; i += 4 {
		if i == 12 {
			continue // the minor version
		}
		if b := string(data[i : i+4]); b == "avif" || b == "avis" {
			return true
		}
	}
	return false
}

// isSVG: an svg root element, after an optional BOM, XML declaration or
// processing instructions, comments and a doctype without an internal
// subset (entities are not taken).
func isSVG(data []byte) bool {
	s := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	for {
		s = bytes.TrimLeft(s, " \t\r\n")
		var stop string
		switch {
		case bytes.HasPrefix(s, []byte("<?")):
			stop = "?>"
		case bytes.HasPrefix(s, []byte("<!--")):
			stop = "-->"
		case bytes.HasPrefix(s, []byte("<!DOCTYPE")):
			stop = ">"
		default:
			return len(s) > 4 && string(s[:4]) == "<svg" && strings.IndexByte(" \t\r\n>/", s[4]) >= 0
		}
		i := bytes.Index(s[2:], []byte(stop))
		if i < 0 {
			return false
		}
		end := 2 + i + len(stop)
		if stop == ">" && bytes.IndexByte(s[:end], '[') >= 0 {
			return false
		}
		s = s[end:]
	}
}

// editorMediaTypes are the audio and video the editor plays, by extension.
var editorMediaTypes = map[string]string{
	".mp3": "audio/mpeg", ".wav": "audio/wav", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg",
	".m4a": "audio/mp4", ".aac": "audio/aac", ".flac": "audio/flac", ".weba": "audio/webm",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg", ".mov": "video/quicktime", ".mkv": "video/x-matroska",
}

// readEditorImage reads an image (following a link) and tells its type.
func readEditorImage(c *sftp.Client, p string) ([]byte, string, error) {
	fi, err := c.Stat(p)
	if err != nil {
		return nil, "", err
	}
	if !fi.Mode().IsRegular() {
		return nil, "", errEditorNotFile
	}
	if fi.Size() > maxEditorImageBytes {
		return nil, "", errEditorImageLarge
	}
	f, err := c.Open(p)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEditorImageBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxEditorImageBytes {
		return nil, "", errEditorImageLarge
	}
	t := editorImageType(data)
	if t == "" {
		return nil, "", errEditorImage
	}
	return data, t, nil
}

// editorFail maps an error to the page's answer.
func editorFail(w http.ResponseWriter, name, what string, err error) {
	switch {
	case errors.Is(err, dav.ErrStopped):
		failCode(w, 409, "editor_stopped", nil, "サンドボックスは停止しています。起動すると開けます")
	case errors.Is(err, errFilesUnavailable), errors.Is(err, errNoFind):
		failErr(w, 501, err)
	case errors.Is(err, errFilesRecreate):
		failErr(w, 422, err) // not 409: the page keeps it as "not openable"
	case errors.Is(err, dav.ErrRootChanged):
		failCode(w, 409, "editor_root_changed", nil, "サンドボックスのファイルの場所が変わりました。開き直してください")
	case errors.Is(err, errEditorChanged):
		jsonResponse(w, 409, map[string]any{"error": err.Error(), "code": "editor_changed", "changed": true})
	case errors.Is(err, errEditorExists):
		failErr(w, 409, err)
	case errors.Is(err, errEditorPath), errors.Is(err, errEditorNotFile), errors.Is(err, errEditorNoDir), errors.Is(err, errEditorIntoItself):
		failErr(w, 400, err)
	case errors.Is(err, errEditorReadOnly):
		failErr(w, 403, err)
	case errors.Is(err, errEditorBinary), errors.Is(err, errEditorImage), errors.Is(err, errEditorMedia):
		failErr(w, 415, err)
	case errors.Is(err, errEditorLarge), errors.Is(err, errEditorImageLarge):
		failErr(w, 413, err)
	case errors.Is(err, fs.ErrNotExist):
		failCode(w, 404, "editor_missing", nil, "ファイルがありません")
	case errors.Is(err, fs.ErrPermission):
		failCode(w, 403, "editor_denied", nil, "権限がありません")
	default:
		log.Printf("editor %s: %s: %v", name, what, english(err))
		failCode(w, 502, "editor_failed", map[string]any{"detail": safeCLIError(err)}, "サンドボックスのファイルを扱えませんでした: "+safeCLIError(err))
	}
}

// handleEditor serves the editor's routes (parts: NAME, "editor", what).
func (s *Server) handleEditor(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 3 || !slices.Contains([]string{"search", "file", "dir", "raw", "stat", "media", "root", "resolve", "download", "upload", "mkdir", "delete", "rename", "copy"}, parts[2]) {
		fail(w, 404, "unknown sandbox route")
		return
	}
	change := slices.Contains([]string{"upload", "mkdir", "delete", "rename", "copy"}, parts[2]) // POST only
	write := r.Method == http.MethodPost && (parts[2] == "file" || change)
	if !write && (r.Method != http.MethodGet || change) {
		fail(w, 405, "method not allowed")
		return
	}
	sb, ok := s.sandboxFor(w, parts, 3)
	if !ok || !s.require(w, r, write) {
		return
	}
	if s.files == nil {
		failErr(w, 501, errFilesUnavailable)
		return
	}
	if write {
		// An upload takes as long as it takes (the server's ReadTimeout
		// would pass while the root is looked up).
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	}
	if parts[2] == "raw" || parts[2] == "media" || parts[2] == "download" {
		// Errors too: the sandbox's bytes never make this origin's page.
		editorRawHeaders(w)
	}
	rctx, rcancel := timeout(r.Context(), time.Minute)
	root, err := s.filesRoot(rctx, sb)
	rcancel()
	if err != nil {
		editorFail(w, sb.Name, parts[2], err)
		return
	}
	switch {
	case parts[2] == "root":
		s.editorRoot(w, r, sb, root)
	case parts[2] == "resolve":
		s.editorResolve(w, r, sb, root)
	case parts[2] == "search":
		s.editorSearch(w, r, sb, root)
	case parts[2] == "dir":
		s.editorDir(w, r, sb, root)
	case parts[2] == "raw":
		s.editorRaw(w, r, sb, root)
	case parts[2] == "stat":
		s.editorStat(w, r, sb, root)
	case parts[2] == "media":
		s.editorMedia(w, r, sb, root)
	case parts[2] == "download":
		s.editorDownload(w, r, sb, root)
	case parts[2] == "upload":
		s.editorUpload(w, r, sb, root)
	case change:
		s.editorChange(w, r, sb, root, parts[2])
	case write:
		s.editorSave(w, r, sb, root)
	default:
		s.editorRead(w, r, sb, root)
	}
}

// editorRoot answers the sandbox's FilesRoot, the home's path, and work:
// whether ~/work is there (the editor's folder when the page has none
// saved). The page says what a root other than / leaves out (recreating
// the sandbox gives /); the files tab asks too.
func (s *Server) editorRoot(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	if s.rt.Status(ctx, sb).State != "running" { // the root is kept while it runs
		editorFail(w, sb.Name, "root", dav.ErrStopped)
		return
	}
	v := struct {
		FilesRoot
		HomeDir string `json:"homeDir"`
		Work    bool   `json:"work"`
	}{FilesRoot: root, HomeDir: homeDir}
	work, err := root.sftpPath(homeDir+"/"+workDir, true)
	if err == nil {
		err = s.files.DoAt(ctx, sb.Name, root.Path, "editor root", func(c *sftp.Client) error {
			fi, err := c.Stat(work)
			v.Work = err == nil && fi.IsDir()
			return nil
		})
	}
	if err != nil && !errors.Is(err, errEditorOutside) {
		editorFail(w, sb.Name, "root", err)
		return
	}
	jsonResponse(w, 200, v)
}

// editorRawHeaders are the raw and media routes' headers: no sniffing, a
// CSP that sandboxes what they serve, no caching.
func editorRawHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "no-store")
}

// termDirRuntime tells a terminal's working directory ("" when unknown).
type termDirRuntime interface {
	TermDir(ctx context.Context, w Sandbox, term string) string
}

// terminalPath turns a path printed in a terminal into an absolute one: ~/
// is the home, and a relative path is taken from dir (the terminal's
// working directory, else where terminals start).
func terminalPath(p, dir string) string {
	switch {
	case p == "~" || strings.HasPrefix(p, "~/"):
		p = homeDir + p[1:]
	case !strings.HasPrefix(p, "/"):
		if !strings.HasPrefix(dir, "/") {
			dir = homeDir + "/" + workDir
		}
		p = dir + "/" + p
	}
	return path.Clean(p)
}

// editorResolve answers {path} for a path printed in a terminal when it is
// a file under the root, and {path, dir: true} for a folder there.
func (s *Server) editorResolve(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	q := r.URL.Query()
	p := q.Get("path")
	if p == "" || len(p) > 4096 || strings.ContainsRune(p, 0) {
		failErr(w, 400, errEditorPath)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	if s.rt.Status(ctx, sb).State != "running" { // the pool may still hold its connection
		editorFail(w, sb.Name, "resolve", dav.ErrStopped)
		return
	}
	dir := ""
	if td, ok := s.rt.(termDirRuntime); ok && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") && validTermName(q.Get("term")) {
		dctx, dcancel := context.WithTimeout(ctx, 2*time.Second)
		dir = td.TermDir(dctx, sb, q.Get("term"))
		dcancel()
	}
	full := terminalPath(p, dir)
	rel, err := root.sftpPath(full, true)
	if errors.Is(err, errEditorOutside) {
		failErr(w, 400, err)
		return
	}
	isDir := false
	if err == nil {
		err = s.files.DoAt(ctx, sb.Name, root.Path, "editor resolve "+rel, func(c *sftp.Client) error {
			fi, err := c.Stat(rel)
			isDir = err == nil && fi.IsDir()
			return err
		})
	}
	if err != nil {
		editorFail(w, sb.Name, "resolve "+rel, err)
		return
	}
	if isDir {
		jsonResponse(w, 200, map[string]any{"path": full, "dir": true})
		return
	}
	jsonResponse(w, 200, map[string]any{"path": full})
}

func (s *Server) editorDir(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	dir, err := root.sftpPath(r.URL.Query().Get("path"), true)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	var v *editorDir
	err = s.files.DoAt(ctx, sb.Name, root.Path, "editor dir "+dir, func(c *sftp.Client) error {
		var e error
		v, e = readEditorDir(c, dir, maxEditorDirEntries)
		return e
	})
	if err != nil {
		editorFail(w, sb.Name, "dir "+dir, err)
		return
	}
	v.Path = root.abs(dir)
	jsonResponse(w, 200, v)
}

func (s *Server) editorStat(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	p, err := root.sftpPath(r.URL.Query().Get("path"), false)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	var fi os.FileInfo
	err = s.files.DoAt(ctx, sb.Name, root.Path, "editor stat "+p, func(c *sftp.Client) error {
		var e error
		fi, e = c.Stat(p)
		return e
	})
	if err != nil {
		editorFail(w, sb.Name, "stat "+p, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"size": fi.Size(), "mtime": fi.ModTime().UnixMilli(), "dir": fi.IsDir()})
}

func (s *Server) editorRead(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	p, err := root.sftpPath(r.URL.Query().Get("path"), false)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	var data []byte
	writable := true
	err = s.files.DoAt(ctx, sb.Name, root.Path, "editor read "+p, func(c *sftp.Client) error {
		var e error
		data, e = readEditorFile(c, p)
		if area, limited := root.area(); e == nil && limited {
			writable = dav.InArea(c, p, area, root.Path, true) // as a save judges it
		}
		return e
	})
	if err != nil {
		editorFail(w, sb.Name, "read "+p, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"path": root.abs(p), "content": string(data), "version": editorVersion(data), "writable": writable})
}

// editorRaw serves an image for the preview. Opened by itself (a new tab),
// the CSP sandboxes it: an SVG runs no script and loads nothing.
func (s *Server) editorRaw(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	h := w.Header()
	p, err := root.sftpPath(r.URL.Query().Get("path"), false)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	var data []byte
	var typ string
	err = s.files.DoAt(ctx, sb.Name, root.Path, "editor raw "+p, func(c *sftp.Client) error {
		var e error
		data, typ, e = readEditorImage(c, p)
		return e
	})
	if err != nil {
		editorFail(w, sb.Name, "raw "+p, err)
		return
	}
	h.Set("Content-Type", typ)
	h.Set("Content-Disposition", "inline")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

// editorMedia streams audio or video with Range (seeking) under the raw
// route's headers. The response holds an SFTP lease while it is read, as a
// WebDAV GET does, with no time limit (playback may pause).
func (s *Server) editorMedia(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	h := w.Header()
	p, err := root.sftpPath(r.URL.Query().Get("path"), false)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	typ := editorMediaTypes[strings.ToLower(path.Ext(p))]
	if typ == "" {
		failErr(w, 415, errEditorMedia)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	f, fi, err := s.files.OpenReadAt(ctx, sb.Name, root.Path, p)
	if err == nil && !fi.Mode().IsRegular() {
		f.Close()
		err = errEditorNotFile
	}
	if err != nil {
		editorFail(w, sb.Name, "media "+p, err)
		return
	}
	defer f.Close()
	h.Set("Content-Type", typ)
	h.Set("Content-Disposition", "inline")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// editorDownload sends a file to be saved, with Range (a download can
// resume), holding its SFTP lease while the response is read as the media
// route does; a folder goes as a zip (editorZip).
func (s *Server) editorDownload(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	p, err := root.sftpPath(r.URL.Query().Get("path"), false)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	f, fi, err := s.files.OpenReadAt(ctx, sb.Name, root.Path, p)
	if err == nil && fi.IsDir() {
		f.Close()
		s.editorZip(w, r, sb, root, p)
		return
	}
	if err == nil && !fi.Mode().IsRegular() {
		f.Close()
		err = errEditorNotFile
	}
	if err != nil {
		editorFail(w, sb.Name, "download "+p, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// editorZip streams the folder dir as a zip of its files and folders,
// links left out (they may lead in circles), and what the sandbox user may
// not read or what went away meanwhile too. An error once the zip has
// begun cuts the connection, so the browser does not keep it as complete.
func (s *Server) editorZip(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot, dir string) {
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(dir) + ".zip"}))
	sent := &countWriter{w: w}
	zw := zip.NewWriter(sent)
	skip := func(err error) bool { return errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) }
	var walk func(c *sftp.Client, p, name string) error
	walk = func(c *sftp.Client, p, name string) error {
		infos, err := c.ReadDir(p)
		if err != nil {
			return err
		}
		for _, fi := range infos {
			if fi.Name() == "." || fi.Name() == ".." || strings.Contains(fi.Name(), "/") {
				continue
			}
			sub, subName := path.Join(p, fi.Name()), name+fi.Name()
			h, err := zip.FileInfoHeader(fi)
			if err != nil {
				return err
			}
			h.Name = subName
			switch {
			case fi.IsDir():
				h.Name += "/"
				if _, err := zw.CreateHeader(h); err != nil {
					return err
				}
				if err := walk(c, sub, h.Name); err != nil && !skip(err) {
					return err
				}
			case fi.Mode().IsRegular():
				f, err := dav.Reader(c, sub, fi)
				if skip(err) {
					continue
				} else if err != nil {
					return err
				}
				h.Method = zip.Deflate
				out, err := zw.CreateHeader(h)
				if err == nil {
					_, err = io.Copy(out, f)
				}
				f.Close()
				if err != nil {
					return err
				}
			}
		}
		return nil
	}
	err := s.files.DoAt(ctx, sb.Name, root.Path, "editor zip "+dir, func(c *sftp.Client) error {
		return walk(c, dir, "")
	})
	if err == nil {
		err = zw.Close()
	}
	if err != nil && sent.n == 0 {
		w.Header().Del("Content-Disposition")
		editorFail(w, sb.Name, "zip "+dir, err)
	} else if err != nil {
		log.Printf("editor %s: zip %s: %v", sb.Name, dir, english(err))
		panic(http.ErrAbortHandler)
	}
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.n += int64(n)
	return n, err
}

// editorUpload writes the request's body to a file in the area as a
// WebDAV PUT does: to a temporary name next to it, which takes the file's
// place only once the body is complete. Missing folders on the way are
// made (a folder dropped on the list). A file already there is replaced
// only with replace=1 (the page asks first); a link there is replaced, not
// written through.
func (s *Server) editorUpload(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	q := r.URL.Query()
	p, err := root.sftpPath(q.Get("path"), false)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	err = s.files.DoAt(ctx, sb.Name, root.Path, "editor upload "+p, func(c *sftp.Client) error {
		inArea := func(p string) bool {
			area, limited := root.area()
			return !limited || dav.InArea(c, p, area, root.Path, false)
		}
		if err := mkdirs(c, path.Dir(p), inArea); err != nil {
			return err
		}
		if !inArea(p) {
			return errEditorReadOnly
		}
		old, err := c.Stat(p)
		switch {
		case err == nil && !old.Mode().IsRegular():
			return errEditorNotFile
		case err == nil && q.Get("replace") != "1":
			return errEditorExists
		case errors.Is(err, fs.ErrNotExist):
			old = nil
		case err != nil:
			return err
		}
		return dav.WriteFrom(c, p, r.Body, old)
	})
	if err != nil {
		editorFail(w, sb.Name, "upload "+p, err)
		return
	}
	jsonResponse(w, 200, map[string]string{"path": root.abs(p)})
}

// editorChange makes a folder, deletes, renames or copies (what), each
// path judged in the area first (with the root at /, only the home
// changes; a copy reads from anywhere).
func (s *Server) editorChange(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot, what string) {
	q := r.URL.Query()
	p, err := root.sftpPath(q.Get("path"), false)
	to := p
	if err == nil && (what == "rename" || what == "copy") {
		to, err = root.sftpPath(q.Get("to"), false)
	}
	if err != nil {
		failErr(w, 400, err)
		return
	}
	if to != p && strings.HasPrefix(to, strings.TrimSuffix(p, "/")+"/") {
		failErr(w, 400, errEditorIntoItself)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	err = s.files.DoAt(ctx, sb.Name, root.Path, "editor "+what+" "+p, func(c *sftp.Client) error {
		inArea := func(p string) bool {
			area, limited := root.area()
			return !limited || dav.InArea(c, p, area, root.Path, false)
		}
		if what == "copy" {
			if !inArea(to) {
				return errEditorReadOnly
			}
			fi, err := c.Lstat(p)
			if err != nil {
				return err
			}
			if to, err = freeName(c, to, fi.IsDir()); err != nil {
				return err
			}
			return copyTree(c, p, to, fi)
		}
		if what != "delete" {
			// SFTP v3 tells no "exists"; a rename must not replace one.
			if _, err := c.Lstat(to); err == nil {
				return errEditorExists
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		switch what {
		case "mkdir":
			return mkdirs(c, p, inArea)
		case "delete":
			if !inArea(p) {
				return errEditorReadOnly
			}
			return dav.RemoveAll(c, p)
		}
		if !inArea(p) || !inArea(to) {
			return errEditorReadOnly
		}
		return c.Rename(p, to)
	})
	if err != nil {
		editorFail(w, sb.Name, what+" "+p, err)
		return
	}
	jsonResponse(w, 200, map[string]string{"path": root.abs(to)})
}

// freeName is to, or, when that name is taken, to with " (2)", " (3)"
// and so on before its extension (a folder's at the end), as a file
// explorer keeps both.
func freeName(c *sftp.Client, to string, dir bool) (string, error) {
	ext := path.Ext(to)
	if dir || ext == "" || ext == "."+strings.TrimPrefix(path.Base(to), ".") {
		ext = "" // a folder, or a name such as .bashrc
	}
	stem := strings.TrimSuffix(to, ext)
	for n := 1; n <= 1000; n++ {
		p := to
		if n > 1 {
			p = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		if _, err := c.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return p, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errEditorExists
}

// copyTree copies from (fi, as Lstat gives it) to to, which does not
// exist: a folder with what is in it, a link as a link (not what it leads
// to), a file with its permissions. The whole tree is listed before
// anything is written, so a copy that lands inside from through a link is
// copied once, not listed and copied again. Other kinds (sockets, devices)
// are left out; a copy that fails midway leaves what it copied.
func copyTree(c *sftp.Client, from, to string, fi fs.FileInfo) error {
	type entry struct {
		rel string // under from; "" for from itself
		fi  fs.FileInfo
	}
	tree := []entry{{"", fi}}
	for i := 0; i < len(tree); i++ { // each folder before what is in it
		if !tree[i].fi.IsDir() {
			continue
		}
		list, err := c.ReadDir(path.Join(from, tree[i].rel))
		if err != nil {
			return err
		}
		for _, e := range list {
			tree = append(tree, entry{path.Join(tree[i].rel, e.Name()), e})
		}
	}
	for _, e := range tree {
		src, dst, perm := path.Join(from, e.rel), path.Join(to, e.rel), e.fi.Mode().Perm()
		var err error
		switch {
		case e.fi.Mode()&fs.ModeSymlink != 0:
			var target string
			if target, err = c.ReadLink(src); err == nil {
				err = c.Symlink(target, dst)
			}
		case e.fi.IsDir():
			err = c.Mkdir(dst)
		case e.fi.Mode().IsRegular():
			err = copySFTPFile(c, src, dst, perm)
		}
		if err != nil {
			return err
		}
	}
	// A folder's permissions once it is filled (a read-only one too).
	for i := len(tree) - 1; i >= 0; i-- {
		if e := tree[i]; e.fi.IsDir() {
			if err := c.Chmod(path.Join(to, e.rel), e.fi.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

// copySFTPFile copies the file from to to, which it makes (never over another
// file), with the permissions perm.
func copySFTPFile(c *sftp.Client, from, to string, perm fs.FileMode) error {
	src, err := c.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := c.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	return c.Chmod(to, perm)
}

// mkdirs makes the folder dir and the missing ones above it, each judged
// by inArea before it is made.
func mkdirs(c *sftp.Client, dir string, inArea func(string) bool) error {
	fi, err := c.Stat(dir)
	switch {
	case err == nil && fi.IsDir():
		return nil
	case err == nil:
		return errEditorNoDir
	case !errors.Is(err, fs.ErrNotExist) || dir == ".":
		return err
	}
	if err := mkdirs(c, path.Dir(dir), inArea); err != nil {
		return err
	}
	if !inArea(dir) {
		return errEditorReadOnly
	}
	return c.Mkdir(dir)
}

func (s *Server) editorSave(w http.ResponseWriter, r *http.Request, sb Sandbox, root FilesRoot) {
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Base    string `json:"base"`
		Force   bool   `json:"force"`
	}
	if decodeLimit(w, r, &body, 6*maxEditorBytes+4096) != nil { // JSON escapes
		failCode(w, 400, "editor_bad_body", nil, "保存する内容を受け取れませんでした")
		return
	}
	p, err := root.sftpPath(body.Path, false)
	if err != nil {
		failErr(w, 400, err)
		return
	}
	data := []byte(body.Content)
	if len(data) > maxEditorBytes {
		failErr(w, 413, errEditorLarge)
		return
	}
	ctx, cancel := timeout(r.Context(), time.Minute)
	defer cancel()
	var version string
	err = s.files.DoAt(ctx, sb.Name, root.Path, "editor save "+p, func(c *sftp.Client) error {
		// A link to a file is written through (saveEditorFile); any other
		// is replaced where it is.
		_, serr := c.Stat(p)
		if area, limited := root.area(); limited && !dav.InArea(c, p, area, root.Path, serr == nil) {
			return errEditorReadOnly
		}
		var e error
		version, e = saveEditorFile(c, p, data, body.Base, body.Force)
		return e
	})
	if err != nil {
		editorFail(w, sb.Name, "save "+p, err)
		return
	}
	jsonResponse(w, 200, map[string]string{"path": root.abs(p), "version": version})
}
