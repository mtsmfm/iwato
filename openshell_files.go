package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"iwato/internal/dav"
	"iwato/internal/openshell/client"
	"iwato/internal/termd"
)

// The pool takes OpenShell's packet size from the transport.
var _ dav.ClientOptioner = client.SFTP{}

// DialFiles opens the sandbox's files: the daemon's SFTP server when its
// daemon has one (the image convention), rooted at / (at the home for an
// older daemon); otherwise OpenShell's, rooted at the workspace, through
// the sandbox's SSH connection (the same relay as the main terminal),
// which tells no root: the drive works there, the editor and paste do
// not (recreating with the standard image gives /). A sandbox that does
// not run is dav.ErrStopped.
func (o *OpenShell) DialFiles(ctx context.Context, w Sandbox) (dav.Transport, error) {
	if o.Status(ctx, w).State != "running" {
		return nil, dav.ErrStopped
	}
	sdk, conn, err := o.clients(ctx)
	if err != nil {
		return nil, err
	}
	d, err := o.daemon(ctx, w)
	if err != nil {
		return nil, err
	}
	if d.has(termd.CapSFTPWhole) {
		return dav.WithRoot(&client.DaemonSFTP{Conn: conn, Workspace: openshellWorkspace, Sandbox: w.Name, Bin: d.bin, Root: "/", Show: filesShown(w)}, "/"), nil
	}
	if d.has(termd.CapSFTP) {
		return dav.WithRoot(&client.DaemonSFTP{Conn: conn, Workspace: openshellWorkspace, Sandbox: w.Name, Bin: d.bin, Root: homeDir}, homeDir), nil
	}
	// The relay lives as long as the transport (the pool closes it), not
	// the request that opened it.
	c, err := client.DialSSH(context.WithoutCancel(ctx), sdk, openshellWorkspace, w.Name)
	if err != nil {
		if o.Status(ctx, w).State != "running" {
			return nil, dav.ErrStopped
		}
		return nil, err
	}
	return client.SFTP{Client: c}, nil
}

// conventionWorkspace is the workspace of the standard image (ADR 0005),
// whose daemon serves /.
const conventionWorkspace = "/sandbox"

// filesShown are the paths the policy lets the sandbox user read
// (sandboxPolicy) and the workspace, for the daemon's SFTP server to list
// the folders on the way that it may not read (/home on the way to the
// home). /proc, /sys and /dev are left out, as the server leaves them out
// of /.
func filesShown(w Sandbox) []string {
	f := sandboxPolicy(w).Filesystem
	var out []string
	for _, p := range append(append(slices.Clone(f.ReadOnly), f.ReadWrite...), conventionWorkspace) {
		if p == "" || slices.ContainsFunc([]string{"/proc", "/sys", "/dev"}, func(h string) bool { return p == h || strings.HasPrefix(p, h+"/") }) || strings.ContainsRune(p, ':') || slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// indexFilesScript lists every entry under $1 (absolute; nothing when it is
// not there), NUL-separated, each prefixed with find's %y and %Y (its type
// and, for a link, its target's: f, d, l, N, …), without entering the
// folders that match the arguments after $1 (listed themselves). Exit 127:
// no find, or one without -printf (BusyBox); 1: something not readable.
const indexFilesScript = `command -v find >/dev/null 2>&1 || exit 127
find / -maxdepth 0 -printf '' >/dev/null 2>&1 || exit 127
[ -d "$1" ] || exit 0
r=$1
shift
exec find -H "$r" -mindepth 1 \( "$@" \) -prune -printf '%y%Y%p\0' -o -printf '%y%Y%p\0' 2>/dev/null`

// indexPrunes are find's tests for the folders heavyDir names.
func indexPrunes() []string {
	var args []string
	for _, d := range slices.Sorted(maps.Keys(editorSkipDirs)) {
		args = append(args, "-name", d, "-o")
	}
	return append(args, "-path", "*/go/pkg")
}

// IndexFiles lists the entries under root (absolute) with find as the
// sandbox user, at most limit of them (and maxIndexBytes of output).
func (o *OpenShell) IndexFiles(ctx context.Context, w Sandbox, root string, limit int) ([]indexEntry, bool, error) {
	_, conn, err := o.clients(ctx)
	if err != nil {
		return nil, false, err
	}
	if conn == nil { // a test's fake sandbox API
		return nil, false, errNoFind
	}
	p, err := client.Start(ctx, conn, openshellWorkspace, w.Name, append([]string{"/bin/sh", "-c", indexFilesScript, "iwato-index-files", root}, indexPrunes()...), client.Options{})
	if err != nil {
		return nil, false, err
	}
	defer p.Close()
	p.CloseWrite()
	out, err := io.ReadAll(io.LimitReader(p, maxIndexBytes))
	if err != nil && ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	truncated := len(out) >= maxIndexBytes
	if truncated {
		// The last name may be cut: drop it, and stop find.
		if i := bytes.LastIndexByte(out, 0); i >= 0 {
			out = out[:i+1]
		}
		p.Close()
	} else {
		code, err := p.Wait()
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
	}
	return parseIndex(out, truncated, limit)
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
