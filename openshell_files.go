package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"slices"
	"strings"
	"time"

	"iwato/internal/dav"
	"iwato/internal/openshell/client"
	"iwato/internal/termd"
)

// The pool takes OpenShell's packet size from the transport.
var _ dav.ClientOptioner = client.SFTP{}

// DialFiles opens the sandbox's files: the daemon's SFTP server when its
// daemon has one (the image convention), rooted at / (at the home for an
// older daemon); otherwise OpenShell's, rooted at the workspace, through
// the sandbox's SSH connection (the same relay as the main terminal). A
// sandbox that does not run is dav.ErrStopped.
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
		// Show is fixed for the connection (until the sandbox starts or
		// stops again); without the workspace, / does not list it.
		// Only listed in /: the image tells it without an exec.
		workdir := o.imageWorkdir(ctx, w)
		if workdir == "" {
			workdir, _ = o.workspace(ctx, w)
		}
		return dav.WithRoot(&client.DaemonSFTP{Conn: conn, Workspace: openshellWorkspace, Sandbox: w.Name, Bin: d.bin, Root: "/", Show: filesShown(w, workdir)}, "/"), nil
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
	// The root goes with the transport. Until it is known the drive works
	// (all writable), the editor and paste do not (no absolute paths), and
	// each of their requests asks again.
	dir, err := o.workspace(ctx, w)
	if err != nil {
		log.Printf("files: %s: the workspace: %v", w.Name, english(err))
		return dav.WithLazyRoot(client.SFTP{Client: c}, func(ctx context.Context) (string, error) { return o.workspace(ctx, w) }), nil
	}
	return dav.WithRoot(client.SFTP{Client: c}, dir), nil
}

// workspace is the sandbox's workspace: as an exec sees it, else (no exec
// runs, an image without /bin/sh) the image's WORKDIR. It is asked apart
// from the request that dials: the transport keeps the answer.
func (o *OpenShell) workspace(ctx context.Context, w Sandbox) (string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	dir, err := o.Workdir(ctx, w, ".")
	if err == nil {
		return dir, nil
	}
	if dir := o.imageWorkdir(ctx, w); dir != "" {
		return dir, nil
	}
	return "", err
}

// imageWorkdir is the workspace the sandbox's image gives, "" when the
// image cannot be inspected.
func (o *OpenShell) imageWorkdir(ctx context.Context, w Sandbox) string {
	image := w.Image
	if image == "" {
		image = sandboxImage
	}
	return o.e.imageWorkdir(ctx, image)
}

// workdirScript prints the workspace's absolute path once the workload can
// read $1 under it. An exec without a workdir starts in the sandbox's
// workdir, which is also SFTP's root (both take OpenShell's base workdir);
// SFTP itself cannot tell it (its realpath answers "/" for the root).
const workdirScript = `cd -P . && test -r "$1" && pwd`

// filesShown are the paths the policy lets the sandbox user read
// (sandboxPolicy) and the workspace, for the daemon's SFTP server to list
// the folders on the way that it may not read (/home on the way to the
// home). /proc, /sys and /dev are left out, as the server leaves them out
// of /.
func filesShown(w Sandbox, workdir string) []string {
	f := sandboxPolicy(w).Filesystem
	var out []string
	for _, p := range append(append(slices.Clone(f.ReadOnly), f.ReadWrite...), workdir) {
		if p == "" || slices.ContainsFunc([]string{"/proc", "/sys", "/dev"}, func(h string) bool { return p == h || strings.HasPrefix(p, h+"/") }) || strings.ContainsRune(p, ':') || slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// FilesRoot is where DialFiles's files are in the sandbox: / with the
// daemon's SFTP server (the home with an older daemon's), else the
// workspace (OpenShell's SFTP root).
func (o *OpenShell) FilesRoot(ctx context.Context, w Sandbox) (FilesRoot, error) {
	if s := o.Status(ctx, w).State; s != "running" {
		return FilesRoot{}, dav.ErrStopped
	}
	d, err := o.daemon(ctx, w)
	if err != nil {
		return FilesRoot{}, err
	}
	if d.has(termd.CapSFTPWhole) {
		return FilesRoot{Path: "/"}, nil
	}
	if d.has(termd.CapSFTP) {
		return FilesRoot{Path: homeDir}, nil
	}
	dir, err := o.Workdir(ctx, w, ".")
	if err != nil {
		return FilesRoot{}, err
	}
	return FilesRoot{Path: dir}, nil
}

// Workdir is the absolute path of the sandbox's workspace (OpenShell's
// SFTP root), as the workload sees it, after checking that the workload
// can read rel there.
func (o *OpenShell) Workdir(ctx context.Context, w Sandbox, rel string) (string, error) {
	_, conn, err := o.clients(ctx)
	if err != nil {
		return "", err
	}
	p, err := client.Start(ctx, conn, openshellWorkspace, w.Name, []string{"/bin/sh", "-c", workdirScript, "iwato-workdir", rel}, client.Options{})
	if err != nil {
		return "", err
	}
	defer p.Close()
	p.CloseWrite()
	out, _ := io.ReadAll(p)
	code, err := p.Wait()
	dir := strings.TrimSpace(string(out))
	if err == nil && code != 0 {
		err = fmt.Errorf("the sandbox does not see %s (exit %d): %s", rel, code, dir)
	}
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(dir, "/") || strings.ContainsAny(dir, "\n\x00") {
		return "", fmt.Errorf("the sandbox's workdir: %q", dir)
	}
	return dir, nil
}

// listFilesScript lists the files under $1 (absolute) with ripgrep,
// NUL-separated: what .gitignore leaves, hidden files too, not the globs
// after $1 (-g). Exit 127: no rg; 3: no such folder; 4: one the user may
// not enter or list (Landlock keeps / and /home from being listed).
const listFilesScript = `test -d "$1" || exit 3
cd -- "$1" 2>/dev/null || exit 4
if command -v ls >/dev/null 2>&1 && ! ls . >/dev/null 2>&1; then exit 4; fi
shift
command -v rg >/dev/null 2>&1 || exit 127
exec rg --files --hidden --no-messages --no-config -0 "$@" 2>/dev/null`

// ListFiles lists the files under dir (absolute) with ripgrep as the
// sandbox user, at most maxEditorFiles of them (and maxEditorList bytes of
// output).
func (o *OpenShell) ListFiles(ctx context.Context, w Sandbox, dir string) ([]string, bool, error) {
	_, conn, err := o.clients(ctx)
	if err != nil {
		return nil, false, err
	}
	if conn == nil { // a test's fake sandbox API
		return nil, false, errNoRipgrep
	}
	args := append([]string{"/bin/sh", "-c", listFilesScript, "iwato-list-files", dir}, editorSkipGlobs()...)
	if dir == "/" { // as the SFTP server leaves them out of /
		args = append(args, "-g", "!/proc", "-g", "!/sys", "-g", "!/dev")
	}
	p, err := client.Start(ctx, conn, openshellWorkspace, w.Name, args, client.Options{})
	if err != nil {
		return nil, false, err
	}
	defer p.Close()
	p.CloseWrite()
	out, err := io.ReadAll(io.LimitReader(p, maxEditorList))
	if err != nil && ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	truncated := len(out) >= maxEditorList
	if truncated {
		// The last name may be cut: drop it, and stop rg.
		if i := strings.LastIndexByte(string(out), 0); i >= 0 {
			out = out[:i+1]
		}
		p.Close()
	} else {
		code, err := p.Wait()
		switch {
		case err != nil:
			return nil, false, err
		case code == 127:
			return nil, false, errNoRipgrep
		case code == 3:
			return nil, false, errEditorNoDir
		case code == 4:
			// The SFTP walk lists what the server shows there.
			return nil, false, errNoRipgrep
		case code != 0 && code != 1 && code != 2: // 1: no files, 2: some unreadable
			return nil, false, fmt.Errorf("rg exited %d", code)
		}
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f == "" {
			continue
		}
		if len(files) >= maxEditorFiles {
			truncated = true
			break
		}
		files = append(files, strings.TrimPrefix(f, "./"))
	}
	return files, truncated, nil
}
