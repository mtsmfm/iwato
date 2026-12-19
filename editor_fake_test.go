//go:build uitest

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/pkg/sftp"
)

// The image preview: only images by their content (not their name), under
// a CSP that sandboxes them; the session, the path checks, the size cap.
func TestEditorRaw(t *testing.T) {
	s, c, _ := newFilesServer(t)
	svg := "\xef\xbb\xbf<?xml version=\"1.0\"?>\n<!-- a -->\n<!DOCTYPE svg PUBLIC \"-//W3C//DTD SVG 1.1//EN\" \"x.dtd\">\n<svg xmlns=\"http://www.w3.org/2000/svg\"><script>alert(1)</script></svg>"
	files := map[string]string{
		"i/a.png":    string(fakePNG()),
		"i/a.jpg":    "\xff\xd8\xff\xe0\x00\x10JFIF\x00",
		"i/a.gif":    "GIF89a\x01\x00\x01\x00",
		"i/a.webp":   "RIFF\x1a\x00\x00\x00WEBPVP8L\x0d\x00\x00\x00",
		"i/a.avif":   "\x00\x00\x00\x1cftypavif\x00\x00\x00\x00avifmif1miaf",
		"i/b.avif":   "\x00\x00\x00\x1cftypmif1\x00\x00\x00\x00mif1avifmiaf",
		"i/a.ico":    "\x00\x00\x01\x00\x01\x00\x10\x10",
		"i/a.svg":    svg,
		"i/link.png": "",
		"i/html.png": "<!doctype html><script>alert(1)</script>",
		"i/x.svg":    "<html><svg></svg></html>",
		"i/ent.svg":  "<!DOCTYPE svg [<!ENTITY x \"y\">]><svg/>",
		"i/a.txt":    "hello",
		"i/a.mp4":    "\x00\x00\x00\x18ftypisom\x00\x00\x00\x00isommp41",
		"i/a.pdf":    "%PDF-1.4\n",
		"i/big.png":  "",
	}
	err := s.files.Do(context.Background(), "dev", "test", func(sc *sftp.Client) error {
		if err := sc.MkdirAll("i/dir"); err != nil {
			return err
		}
		for p, data := range files {
			if p == "i/link.png" {
				continue
			}
			f, err := sc.Create(p)
			if err != nil {
				return err
			}
			f.Write([]byte(data))
			if p == "i/big.png" {
				f.Write(fakePNG())
				if err := f.Truncate(maxEditorImageBytes + 1); err != nil {
					return err
				}
			}
			f.Close()
		}
		return sc.Symlink("a.png", "i/link.png")
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func(p string, cookie *http.Cookie) (*http.Response, string) {
		res, b := request(t, s, "/api/sandboxes/dev/editor/raw?path="+url.QueryEscape(p), "GET", "", cookie, "")
		return res, string(b)
	}
	if res, _ := get("/i/a.png", nil); res.StatusCode != 401 {
		t.Fatalf("without a session: %d", res.StatusCode)
	}
	// stat: what the preview polls to follow changes.
	if res, b := request(t, s, "/api/sandboxes/dev/editor/stat?path=/i/a.png", "GET", "", c, ""); res.StatusCode != 200 || !strings.Contains(string(b), `"mtime":`) || !strings.Contains(string(b), `"size":`) {
		t.Fatal(res.StatusCode, string(b))
	}
	if res, b := request(t, s, "/api/sandboxes/dev/editor/stat?path=/i/dir", "GET", "", c, ""); res.StatusCode != 200 || !strings.Contains(string(b), `"dir":true`) {
		t.Fatal("a folder:", res.StatusCode, string(b))
	}
	if res, _ := request(t, s, "/api/sandboxes/dev/editor/stat?path=/i/none.png", "GET", "", c, ""); res.StatusCode != 404 {
		t.Fatal("a missing file:", res.StatusCode)
	}
	for _, p := range []string{"i/a.png", "../x", "/i/../..", "~/i/a.png", "", "/i/dir"} {
		if res, body := get(p, c); res.StatusCode != 400 {
			t.Errorf("%q: %d %s", p, res.StatusCode, body)
		}
	}
	if res, _ := get("/i/nope.png", c); res.StatusCode != 404 {
		t.Errorf("missing: %d", res.StatusCode)
	}
	for p, want := range map[string]string{"i/a.png": "image/png", "i/link.png": "image/png", "i/a.jpg": "image/jpeg", "i/a.gif": "image/gif", "i/a.webp": "image/webp", "i/a.avif": "image/avif", "i/b.avif": "image/avif", "i/a.ico": "image/x-icon", "i/a.svg": "image/svg+xml"} {
		res, body := get("/"+p, c)
		h := res.Header
		src := files[p]
		if p == "i/link.png" {
			src = files["i/a.png"]
		}
		if res.StatusCode != 200 || h.Get("Content-Type") != want || body != src {
			t.Errorf("%s: %d %q (%d bytes)", p, res.StatusCode, h.Get("Content-Type"), len(body))
			continue
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; sandbox" || h.Get("Content-Disposition") != "inline" || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: headers %v", p, h)
		}
	}
	for _, p := range []string{"i/html.png", "i/x.svg", "i/ent.svg", "i/a.txt", "i/a.mp4", "i/a.pdf"} {
		if res, body := get("/"+p, c); res.StatusCode != 415 || strings.Contains(res.Header.Get("Content-Type"), "image") || strings.Contains(body, "alert") {
			t.Errorf("%s: %d %q %s", p, res.StatusCode, res.Header.Get("Content-Type"), body)
		}
	}
	if res, body := get("/i/big.png", c); res.StatusCode != 413 {
		t.Errorf("too big: %d %s", res.StatusCode, body)
	}
	if res, _ := request(t, s, "/api/sandboxes/dev/editor/raw?path=/i/a.png", "POST", "", c, ""); res.StatusCode != 405 {
		t.Errorf("POST: %d", res.StatusCode)
	}
}

// The media route: the type from the name's allowlist, Range, the raw
// route's headers; other names and non-files refused.
func TestEditorMedia(t *testing.T) {
	s, c, _ := newFilesServer(t)
	data := make([]byte, 300000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	err := s.files.Do(context.Background(), "dev", "test", func(sc *sftp.Client) error {
		if err := sc.MkdirAll("m/dir.mp4"); err != nil {
			return err
		}
		for _, p := range []string{"m/a.MP4", "m/a.wav", "m/a.html", "m/a"} {
			f, err := sc.Create(p)
			if err != nil {
				return err
			}
			f.Write(data)
			f.Close()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func(p, rng string, cookie *http.Cookie) (*http.Response, []byte) {
		r, _ := http.NewRequest("GET", s.origin+"/api/sandboxes/dev/editor/media?path="+url.QueryEscape(p), nil)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if rng != "" {
			r.Header.Set("Range", rng)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, b
	}
	if res, _ := get("/m/a.wav", "", nil); res.StatusCode != 401 {
		t.Fatalf("without a session: %d", res.StatusCode)
	}
	res, b := get("/m/a.MP4", "bytes=200000-200099", c)
	h := res.Header
	if res.StatusCode != 206 || !bytes.Equal(b, data[200000:200100]) || h.Get("Content-Range") != "bytes 200000-200099/300000" || h.Get("Content-Type") != "video/mp4" {
		t.Errorf("range: %d %v (%d bytes)", res.StatusCode, h, len(b))
	}
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; sandbox" || h.Get("Content-Disposition") != "inline" {
		t.Errorf("headers: %v", h)
	}
	if res, b := get("/m/a.wav", "", c); res.StatusCode != 200 || !bytes.Equal(b, data) || res.Header.Get("Content-Type") != "audio/wav" {
		t.Errorf("whole: %d %q (%d bytes)", res.StatusCode, res.Header.Get("Content-Type"), len(b))
	}
	for p, want := range map[string]int{"/m/a.html": 415, "/m/a": 415, "/m/dir.mp4": 400, "/m/nope.mp4": 404, "../x.mp4": 400, "m/a.mp4": 400} {
		if res, b := get(p, "", c); res.StatusCode != want || strings.HasPrefix(res.Header.Get("Content-Type"), "video") || bytes.Contains(b, data[:50]) {
			t.Errorf("%s: %d %q", p, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
}

// The tree's directory listing: the session, the same path checks as the
// other routes, directories first then by name (any case), links said for
// what they lead to, heavy folders marked, the cap, a stopped sandbox.
func TestEditorDir(t *testing.T) {
	s, c, csrf := newFilesServer(t)
	err := s.files.Do(context.Background(), "dev", "test", func(sc *sftp.Client) error {
		for _, p := range []string{"t/b.txt", "t/A.md", "t/zdir/x", "t/Cdir/y", "t/node_modules/z.js", "t/.b.txt.iwato-0123456789ab"} { // the last: an upload in progress, not listed
			if err := sc.MkdirAll(path.Dir(p)); err != nil {
				return err
			}
			f, err := sc.Create(p)
			if err != nil {
				return err
			}
			f.Write([]byte("hello"))
			f.Close()
		}
		if err := sc.Symlink("b.txt", "t/link"); err != nil {
			return err
		}
		return sc.Symlink("zdir", "t/dlink")
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func(q string, cookie *http.Cookie) (int, string) {
		res, b := request(t, s, "/api/sandboxes/dev/editor/dir?path="+url.QueryEscape(q), "GET", "", cookie, "")
		return res.StatusCode, string(b)
	}
	if code, _ := get("/t", nil); code != 401 {
		t.Fatalf("without a session: %d", code)
	}
	for _, q := range []string{"t", "../x", "/t/../..", "~/t", "/t/b.txt", "/nope"} {
		if code, body := get(q, c); code != 400 {
			t.Errorf("%q: %d %s", q, code, body)
		}
	}
	code, body := get("/t/", c)
	var d editorDir
	if code != 200 || json.Unmarshal([]byte(body), &d) != nil {
		t.Fatalf("list: %d %s", code, body)
	}
	var got []string
	for _, e := range d.Entries {
		got = append(got, fmt.Sprintf("%s:%s:%s:%d:%v", e.Name, e.Kind, e.To, e.Size, e.Heavy))
	}
	want := []string{"Cdir:dir::0:false", "node_modules:dir::0:true", "zdir:dir::0:false", "A.md:file::5:false", "b.txt:file::5:false", "dlink:symlink:dir:0:false", "link:symlink:file:5:false"}
	if d.Path != "/t" || d.Total != 7 || d.Truncated || !slices.Equal(got, want) {
		t.Fatalf("list: %+v\n got %q\nwant %q", d, got, want)
	}
	if code, body := get("/", c); code != 200 || !strings.Contains(body, `"name":"t","kind":"dir"`) {
		t.Fatalf("the root: %d %s", code, body)
	}
	err = s.files.Do(context.Background(), "dev", "test", func(sc *sftp.Client) error {
		v, err := readEditorDir(sc, "t", 2)
		if err == nil && (!v.Truncated || v.Total != 7 || len(v.Entries) != 2 || v.Entries[1].Name != "node_modules") {
			err = fmt.Errorf("capped: %+v", v)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := request(t, s, "/api/sandboxes/nope/editor/dir?path=/t", "GET", "", c, ""); res.StatusCode != 404 {
		t.Fatalf("unknown sandbox: %d", res.StatusCode)
	}
	if res, b := request(t, s, "/api/sandboxes/dev/stop", "POST", "", c, csrf); res.StatusCode != 200 {
		t.Fatal(res.StatusCode, string(b))
	}
	if code, body := get("/t", c); code != 409 {
		t.Fatalf("stopped: %d %s", code, body)
	}
}

// A path printed in a terminal: ~/, absolute, or relative to the terminal's
// working directory (~/work before a cd), as an absolute path.
func TestEditorResolve(t *testing.T) {
	s, c, _ := newFilesServer(t)
	get := func(p string) (int, string) {
		res, b := request(t, s, "/api/sandboxes/dev/editor/resolve?term=main&path="+url.QueryEscape(p), "GET", "", c, "")
		var v struct {
			Path, Code string
			Dir        bool
		}
		_ = json.Unmarshal(b, &v)
		if v.Dir {
			v.Path += "/"
		}
		return res.StatusCode, v.Path + v.Code
	}
	for p, want := range map[string]string{
		"iwato/main.go":        "/home/dev/work/iwato/main.go",
		"~/README.md":          "/home/dev/README.md",
		"/home/dev/.bashrc":    "/home/dev/.bashrc",
		"/etc/hostname":        "/etc/hostname",
		"../../../etc/passwd":  "editor_missing",
		"iwato/nope.go":        "editor_missing",
		"iwato":                "/home/dev/work/iwato/",
		"/home/dev/../dev/src": "/home/dev/src/",
	} {
		if _, got := get(p); got != want {
			t.Errorf("%q: %q, want %q", p, got, want)
		}
	}
	s.rt.(*Fake).dirs = map[string]string{"dev/main": homeDir + "/work/iwato"}
	if _, got := get("web/app.js"); got != "/home/dev/work/iwato/web/app.js" {
		t.Errorf("after a cd: %q", got)
	}
}

func TestEditorSavesLargeFiles(t *testing.T) {
	s, c, csrf := newFilesServer(t)
	content := strings.Repeat("rule: value\r\n", 8000) // ~100 KB, over the 16 KB default body limit
	body, _ := json.Marshal(map[string]any{"path": "/home/dev/big.yaml", "content": content, "force": true})
	res, b := request(t, s, "/api/sandboxes/dev/editor/file", "POST", string(body), c, csrf)
	if res.StatusCode != 200 {
		t.Fatalf("save: %d %s", res.StatusCode, b)
	}
	res, b = request(t, s, "/api/sandboxes/dev/editor/file?path=/home/dev/big.yaml", "GET", "", c, "")
	if res.StatusCode != 200 || !strings.Contains(string(b), strings.Repeat(`rule: value\r\n`, 3)) {
		t.Fatalf("read back: %d %.200s", res.StatusCode, b)
	}
}

// The file search: the index (here the SFTP walk) lists folders and files
// of the home, /tmp and the workspace (not /etc), enters no heavy folder,
// and ranks a word in the name over one in the path, the home's first.
func TestEditorSearch(t *testing.T) {
	s, c, csrf := newFilesServer(t)
	err := s.files.Do(context.Background(), "dev", "test", func(sc *sftp.Client) error {
		for _, p := range []string{"home/dev/work/kumo/web/kumo.js", "home/dev/work/kumo/kumori.js", "home/dev/work/kumo/node_modules/kumo/index.js", "tmp/kumo.log", "home/dev/.config/kumo.json", "home/dev/Docs/KUMOREADME.md", "etc/kumo.conf"} {
			if err := sc.MkdirAll(path.Dir(p)); err != nil {
				return err
			}
			f, err := sc.Create(p)
			if err != nil {
				return err
			}
			f.Close()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		Results []searchHit
		Total   int
		Via     string
	}
	get := func(q string) answer {
		t.Helper()
		res, b := request(t, s, "/api/sandboxes/dev/editor/search?q="+url.QueryEscape(q), "GET", "", c, "")
		var a answer
		if res.StatusCode != 200 || json.Unmarshal(b, &a) != nil {
			t.Fatalf("%q: %d %s", q, res.StatusCode, b)
		}
		return a
	}
	paths := func(a answer) (out []string) {
		for _, h := range a.Results {
			p := h.Path
			if h.Dir {
				p += "/"
			}
			out = append(out, p)
		}
		return out
	}
	if a := get(""); a.Total != 0 || len(a.Results) != 0 || a.Via != "sftp" {
		t.Fatalf("empty query: %+v", a)
	}
	want := []string{"/home/dev/work/kumo/", "/home/dev/work/kumo/web/kumo.js", "/tmp/kumo.log", "/home/dev/Docs/KUMOREADME.md", "/home/dev/work/kumo/kumori.js", "/home/dev/work/kumo/web/", "/home/dev/work/kumo/node_modules/", "/home/dev/.config/kumo.json"}
	if got := paths(get("kumo")); !slices.Equal(got, want) {
		t.Errorf("kumo:\n got %q\nwant %q", got, want)
	}
	if got := paths(get("KUMO WEB js")); !slices.Equal(got, []string{"/home/dev/work/kumo/web/kumo.js"}) {
		t.Errorf("every word, any case: %q", got)
	}
	// The words match the path as shown: ~ for the home, so dev (in
	// /home/dev) narrows nothing and ~/work is a word.
	if a := get("kumo dev"); a.Total != 0 {
		t.Errorf("dev matched the home: %q", paths(a))
	}
	if got := paths(get("/home/dev/work/kumo/web/kumo.js")); !slices.Equal(got, []string{"/home/dev/work/kumo/web/kumo.js"}) {
		t.Errorf("a path pasted from a terminal: %q", got)
	}
	if got := paths(get("~/work/kumo/web/")); !slices.Equal(got, []string{"/home/dev/work/kumo/web/", "/home/dev/work/kumo/web/kumo.js"}) {
		t.Errorf("~/work, a folder written as shown (dir/): %q", got)
	}
	if got := paths(get(".config kumo")); !slices.Equal(got, []string{"/home/dev/.config/kumo.json"}) {
		t.Errorf("a dotted word finds hidden paths: %q", got)
	}
	if res, b := request(t, s, "/api/sandboxes/dev/stop", "POST", "", c, csrf); res.StatusCode != 200 {
		t.Fatal(res.StatusCode, string(b))
	}
	if res, b := request(t, s, "/api/sandboxes/dev/editor/search?q=app", "GET", "", c, ""); res.StatusCode != 409 {
		t.Fatalf("stopped: %d %s", res.StatusCode, b)
	}
}

// Upload and download: a file written in the home (a name already there
// only with replace=1), read back as an attachment of no type; nothing
// outside the home, onto a folder, or without the CSRF token.
func TestEditorUploadDownload(t *testing.T) {
	s, c, csrf := newFilesServer(t)
	data := strings.Repeat("\x00binary\xff", 50000)
	up := func(p, query, body, token string) (*http.Response, []byte) {
		return request(t, s, "/api/sandboxes/dev/editor/upload?path="+url.QueryEscape(p)+query, "POST", body, c, token)
	}
	if res, b := up("/home/dev/写真.bin", "", data, csrf); res.StatusCode != 200 || !strings.Contains(string(b), `"/home/dev/写真.bin"`) {
		t.Fatalf("upload: %d %s", res.StatusCode, b)
	}
	if res, b := up("/home/dev/写真.bin", "", "new", csrf); res.StatusCode != 409 || !strings.Contains(string(b), "editor_exists") {
		t.Errorf("a file already there: %d %s", res.StatusCode, b)
	}
	res, b := request(t, s, "/api/sandboxes/dev/editor/download?path="+url.QueryEscape("/home/dev/写真.bin"), "GET", "", c, "")
	h := res.Header
	if res.StatusCode != 200 || string(b) != data || h.Get("Content-Type") != "application/octet-stream" || h.Get("Content-Disposition") != "attachment; filename*=utf-8''%E5%86%99%E7%9C%9F.bin" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("download: %d %v (%d bytes)", res.StatusCode, h, len(b))
	}
	if res, b := up("/home/dev/写真.bin", "&replace=1", "new", csrf); res.StatusCode != 200 {
		t.Errorf("replace: %d %s", res.StatusCode, b)
	}
	if _, b := request(t, s, "/api/sandboxes/dev/editor/download?path="+url.QueryEscape("/home/dev/写真.bin"), "GET", "", c, ""); string(b) != "new" {
		t.Errorf("replaced: %q", b)
	}
	for p, want := range map[string]int{"/tmp/x": 403, "/tmp/new/x": 403, "/home/dev": 403, "/home/dev/写真.bin/x": 400, "home/dev/x": 400} {
		if res, b := up(p, "&replace=1", "x", csrf); res.StatusCode != want {
			t.Errorf("upload %s: %d %s", p, res.StatusCode, b)
		}
	}
	if res, _ := up("/home/dev/y", "", "x", ""); res.StatusCode != 403 {
		t.Errorf("without CSRF: %d", res.StatusCode)
	}
	if res, _ := request(t, s, "/api/sandboxes/dev/editor/upload?path=/home/dev/y", "GET", "", c, ""); res.StatusCode != 405 {
		t.Errorf("GET upload: %d", res.StatusCode)
	}
	if res, _ := request(t, s, "/api/sandboxes/dev/editor/download?path=/home/dev/nope", "GET", "", c, ""); res.StatusCode != 404 {
		t.Errorf("download a missing file: %d", res.StatusCode)
	}
	// A folder dropped: its files' folders are made; it downloads as a zip.
	for p, body := range map[string]string{"/home/dev/proj/a.txt": "a", "/home/dev/proj/src/b.txt": "bb"} {
		if res, b := up(p, "", body, csrf); res.StatusCode != 200 {
			t.Fatalf("upload %s: %d %s", p, res.StatusCode, b)
		}
	}
	res, b = request(t, s, "/api/sandboxes/dev/editor/download?path=/home/dev/proj", "GET", "", c, "")
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/zip" || res.Header.Get("Content-Disposition") != "attachment; filename=proj.zip" {
		t.Fatalf("zip: %d %v", res.StatusCode, res.Header)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range zr.File {
		r, _ := f.Open()
		data, _ := io.ReadAll(r)
		got[f.Name] = string(data)
	}
	if want := map[string]string{"a.txt": "a", "src/": "", "src/b.txt": "bb"}; !maps.Equal(got, want) {
		t.Errorf("zip entries: %v", got)
	}
}

// Make a folder, rename, delete: only in the home, never over another
// name, a link deleted without what it leads to; POST with the CSRF token.
func TestEditorMkdirRenameDelete(t *testing.T) {
	s, c, csrf := newFilesServer(t)
	do := func(what, p, to, token string) (int, string) {
		u := "/api/sandboxes/dev/editor/" + what + "?path=" + url.QueryEscape(p)
		if to != "" {
			u += "&to=" + url.QueryEscape(to)
		}
		res, b := request(t, s, u, "POST", "", c, token)
		return res.StatusCode, string(b)
	}
	read := func(p string) (int, string) {
		res, b := request(t, s, "/api/sandboxes/dev/editor/download?path="+url.QueryEscape(p), "GET", "", c, "")
		return res.StatusCode, string(b)
	}
	if code, b := do("mkdir", "/home/dev/new/deep", "", csrf); code != 200 || !strings.Contains(b, `"/home/dev/new/deep"`) {
		t.Fatalf("mkdir: %d %s", code, b)
	}
	if code, b := do("mkdir", "/home/dev/new/deep", "", csrf); code != 409 || !strings.Contains(b, "editor_exists") {
		t.Errorf("mkdir again: %d %s", code, b)
	}
	// A new file is an empty upload.
	for p, body := range map[string]string{"/home/dev/new/deep/a.txt": "a", "/home/dev/empty.txt": ""} {
		if res, b := request(t, s, "/api/sandboxes/dev/editor/upload?path="+url.QueryEscape(p), "POST", body, c, csrf); res.StatusCode != 200 {
			t.Fatalf("upload %s: %d %s", p, res.StatusCode, b)
		}
	}
	if code, b := do("rename", "/home/dev/new", "/home/dev/renamed", csrf); code != 200 || !strings.Contains(b, `"/home/dev/renamed"`) {
		t.Fatalf("rename: %d %s", code, b)
	}
	if code, b := read("/home/dev/renamed/deep/a.txt"); code != 200 || b != "a" {
		t.Errorf("renamed folder's file: %d %q", code, b)
	}
	if code, _ := read("/home/dev/new/deep/a.txt"); code != 404 {
		t.Errorf("the old path: %d", code)
	}
	for _, c := range []struct {
		what, p, to string
		want        int
	}{
		{"rename", "/home/dev/empty.txt", "/home/dev/renamed", 409}, // over another
		{"rename", "/home/dev/empty.txt", "/tmp/empty.txt", 403},
		{"rename", "/tmp", "/home/dev/tmp", 403},
		{"rename", "/home/dev/nope", "/home/dev/nope2", 404},
		{"mkdir", "/tmp/x", "", 403},
		{"delete", "/home/dev", "", 403},
		{"delete", "/tmp", "", 403},
		{"delete", "/", "", 400},
		{"delete", "home/dev/empty.txt", "", 400},
	} {
		if code, b := do(c.what, c.p, c.to, csrf); code != c.want {
			t.Errorf("%s %s %s: %d %s", c.what, c.p, c.to, code, b)
		}
	}
	if code, _ := do("delete", "/home/dev/empty.txt", "", ""); code != 403 {
		t.Errorf("without CSRF: %d", code)
	}
	if res, _ := request(t, s, "/api/sandboxes/dev/editor/delete?path=/home/dev/empty.txt", "GET", "", c, ""); res.StatusCode != 405 {
		t.Errorf("GET delete: %d", res.StatusCode)
	}
	for _, p := range []string{"/home/dev/renamed", "/home/dev/empty.txt", "/home/dev/iwato"} { // the last: a link to work/iwato
		if code, b := do("delete", p, "", csrf); code != 200 {
			t.Fatalf("delete %s: %d %s", p, code, b)
		}
	}
	if code, _ := read("/home/dev/renamed/deep/a.txt"); code != 404 {
		t.Errorf("deleted folder's file: %d", code)
	}
	if code, _ := read("/home/dev/work/iwato/README.md"); code != 200 {
		t.Errorf("what the deleted link led to: %d", code)
	}
	res, b := request(t, s, "/api/sandboxes/dev/editor/dir?path=/home/dev", "GET", "", c, "")
	if res.StatusCode != 200 || strings.Contains(string(b), `"iwato"`) || strings.Contains(string(b), `"empty.txt"`) {
		t.Errorf("the home after: %d %s", res.StatusCode, b)
	}
}

// Copy and move: a copy keeps both names (" (2)" before the extension), a
// folder copies with what is in it and a link as a link, nothing goes into
// itself, and a copy writes only in the home.
func TestEditorCopyMove(t *testing.T) {
	s, c, csrf := newFilesServer(t)
	do := func(what, p, to string) (int, string) {
		res, b := request(t, s, "/api/sandboxes/dev/editor/"+what+"?path="+url.QueryEscape(p)+"&to="+url.QueryEscape(to), "POST", "", c, csrf)
		return res.StatusCode, string(b)
	}
	read := func(p string) (int, string) {
		res, b := request(t, s, "/api/sandboxes/dev/editor/download?path="+url.QueryEscape(p), "GET", "", c, "")
		return res.StatusCode, string(b)
	}
	for p, body := range map[string]string{"/home/dev/src/a.txt": "a", "/home/dev/src/sub/b.txt": "b", "/home/dev/a.tar.gz": "z", "/home/dev/.hidden": "h"} {
		if res, b := request(t, s, "/api/sandboxes/dev/editor/upload?path="+url.QueryEscape(p), "POST", body, c, csrf); res.StatusCode != 200 {
			t.Fatalf("upload %s: %d %s", p, res.StatusCode, b)
		}
	}
	for _, c := range []struct{ p, to, want string }{
		{"/home/dev/src", "/home/dev/dst", "/home/dev/dst"},
		{"/home/dev/src", "/home/dev/dst", "/home/dev/dst (2)"},
		{"/home/dev/src/a.txt", "/home/dev/src/a.txt", "/home/dev/src/a (2).txt"}, // in its own folder
		{"/home/dev/a.tar.gz", "/home/dev/a.tar.gz", "/home/dev/a.tar (2).gz"},
		{"/home/dev/.hidden", "/home/dev/.hidden", "/home/dev/.hidden (2)"},
		{"/home/dev/iwato", "/home/dev/iwato-link", "/home/dev/iwato-link"}, // a link to work/iwato
	} {
		if code, b := do("copy", c.p, c.to); code != 200 || !strings.Contains(b, `"`+c.want+`"`) {
			t.Errorf("copy %s to %s: %d %s, want %s", c.p, c.to, code, b, c.want)
		}
	}
	for p, want := range map[string]string{"/home/dev/dst/sub/b.txt": "b", "/home/dev/dst (2)/a.txt": "a", "/home/dev/src/a (2).txt": "a", "/home/dev/src/a.txt": "a"} {
		if code, b := read(p); code != 200 || b != want {
			t.Errorf("%s: %d %q", p, code, b)
		}
	}
	res, b := request(t, s, "/api/sandboxes/dev/editor/dir?path=/home/dev", "GET", "", c, "")
	// The memory server does not follow a link inside a path: the listing
	// tells the copy is a link.
	if res.StatusCode != 200 || !strings.Contains(string(b), `"name":"iwato-link","kind":"symlink"`) {
		t.Errorf("the copied link: %d %s", res.StatusCode, b)
	}
	if err := s.rt.(*Fake).files["dev"].Symlink("src/sub", "/home/dev/sublink"); err != nil {
		t.Fatal(err)
	}
	// Move into another folder (a rename with another folder).
	if code, b := do("rename", "/home/dev/src/a (2).txt", "/home/dev/dst/sub/a (2).txt"); code != 200 {
		t.Errorf("move: %d %s", code, b)
	}
	if code, _ := read("/home/dev/dst/sub/a (2).txt"); code != 200 {
		t.Errorf("moved file: %d", code)
	}
	for _, c := range []struct {
		what, p, to string
		want        int
	}{
		{"copy", "/home/dev/src", "/home/dev/src/sub/src", 400},         // into itself
		{"copy", "/home/dev/sublink", "/home/dev/src/sub/sublink", 200}, // a link is copied as a link
		{"rename", "/home/dev/src", "/home/dev/src/sub/src", 400},
		{"copy", "/home/dev/src/a.txt", "/tmp/a.txt", 403},
		{"copy", "/home/dev/nope", "/home/dev/nope2", 404},
		{"rename", "/home/dev/src/a.txt", "/home/dev/dst/a.txt", 409}, // a move never replaces
	} {
		if code, b := do(c.what, c.p, c.to); code != c.want {
			t.Errorf("%s %s %s: %d %s", c.what, c.p, c.to, code, b)
		}
	}
}
