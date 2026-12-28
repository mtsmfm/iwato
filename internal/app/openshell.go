package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"maps"
	"strings"
	"time"

	"iwato/internal/hostterm"
	"iwato/internal/termd"
)

const (
	// openshellWorkspace is the OpenShell workspace (its namespace for
	// sandboxes) that holds Iwato's sandboxes.
	openshellWorkspace = "default"
	gatewayPort        = 17670
	driverPort         = 17671
)

// persistVolume names the volume that keeps one of the sandbox's
// persisted paths.
func persistVolume(c Config, w Sandbox, target string) string {
	h := sha256.Sum256([]byte(target))
	return c.resourceName(w, "persist-"+hex.EncodeToString(h[:4]))
}

// errTerminalEnded and errTerminalLimit refuse an attach.
var errTerminalEnded = errCodeEn("terminal_ended", nil, "このターミナルは終了しています", "this terminal has ended", nil)

func errTerminalLimit() error {
	return errCodeEn("terminal_limit", map[string]any{"max": maxTerminals}, fmt.Sprintf("ターミナルは %d 個までです", maxTerminals), fmt.Sprintf("at most %d terminals", maxTerminals), nil)
}

// errNotStoppable: OpenShell stops only a ready sandbox.
var errNotStoppable = errCodeEn("not_stoppable", nil, "OpenShell は準備中のサンドボックスを止められません。準備が終わるのを待つか、削除してください", "OpenShell cannot stop a sandbox it is still preparing; wait for it, or delete it", nil)

// termEnv adds a truecolor terminal to the environment OpenShell gives the
// shells (USER is the image's, SHELL the login shell found in the image).
var termEnv = map[string]string{"COLORTERM": "truecolor"}

// sandboxEnv is the sandbox's environment: termEnv, HOME (otherwise the
// workspace) and IWATO_PERSIST, what persists: the home alone for a new
// sandbox (only what is under it does), and an older one's paths outside
// it until the owner recreates it. Agents and scripts read it (the
// sandbox's /AGENTS.md names it).
func sandboxEnv(w Sandbox) map[string]string {
	env := maps.Clone(termEnv)
	env["HOME"] = homeDir
	env["IWATO_PERSIST"] = strings.Join(w.volumePaths(), ":")
	return env
}

// exportHome makes the home of a process Iwato starts with an exec (an extra
// terminal, a helper) the home volume when the sandbox has one. An exec does
// not get the HOME the sandbox was created with, and a sandbox created before
// the home was a volume has no homeDir and keeps its own home, so the script
// decides by looking.
const exportHome = `h=` + homeDir + `
if [ -d "$h" ] && [ -w "$h" ]; then HOME=$h; export HOME; fi
`

// enterWork moves a terminal's shell to ~/work (workDir, made when missing,
// as the sandbox user) when its home is the home volume and the workspace
// is not the home itself: the image convention's WORKDIR (/sandbox) is
// outside the home, where nothing persists. A sandbox whose workspace is
// the home (made from the standard image before the convention) keeps it.
const enterWork = `if [ "$HOME" = ` + homeDir + ` ] && [ "$(pwd -P)" != "$HOME" ]; then
  mkdir -p "$HOME/` + workDir + `" 2>/dev/null; cd "$HOME/` + workDir + `" 2>/dev/null || :
fi
`

// shellCommand is a terminal's shell: the image's login shell, in ~/work
// (enterWork), else in the workspace like the main process OpenShell
// starts without a command.
var shellCommand = []string{"/bin/sh", "-c", exportHome + enterWork + `exec "${SHELL:-/bin/sh}" -l`}

// maxTerminals bounds a sandbox's terminals, the main one included.
const maxTerminals = 8

// traceMax bounds one part of a terminal recording; traceParts is how many
// of a terminal's last parts are kept (a busy program fills a part in
// 20 minutes).
const (
	traceMax   = 64 << 20
	traceParts = 3
)

// traceScript writes a recording ($1, a file name) into the sandbox user's
// ~/.local/state/iwato/term-trace (the home is a volume, so it stays), and
// removes the ones older than 14 days and the part $2 (when given) first.
const traceScript = exportHome + `umask 077
d=${HOME:-/tmp}/.local/state/iwato/term-trace
mkdir -p "$d" && chmod 700 "$d" || exit 1
find "$d" -name '*.jsonl' -mtime +14 -delete 2>/dev/null
[ -z "$2" ] || rm -f "$d/$2"
exec cat >"$d/$1"`

// newTrace is a terminal's recording: start runs a program in the sandbox and
// returns its input.
func newTrace(w Sandbox, t TermRef, cols, rows int, start func(args []string) (io.WriteCloser, error)) *hostterm.Recorder {
	base := fmt.Sprintf("%s-%s-%s", w.Name, t.Name, time.Now().UTC().Format("20060102T150405Z"))
	// Part 1 is base.jsonl, the next base-2.jsonl, …
	name := func(part int) string {
		if part <= 1 {
			return base + ".jsonl"
		}
		return fmt.Sprintf("%s-%d.jsonl", base, part)
	}
	failed := func(err error) { log.Printf("terminal %s/%s: recording stopped: %v", w.Name, t.Name, english(err)) }
	parts := func(part int) io.WriteCloser {
		args := []string{"/bin/sh", "-c", traceScript, "iwato-term-trace", name(part)}
		if part > traceParts {
			args = append(args, name(part-traceParts))
		}
		return hostterm.NewAsyncWriter(func() (io.WriteCloser, error) {
			p, err := start(args)
			if err == nil {
				log.Printf("terminal %s/%s: recording its output in the sandbox, ~/.local/state/iwato/term-trace/%s", w.Name, t.Name, name(part))
			}
			return p, err
		}, failed, 256)
	}
	return hostterm.NewRecorder(parts, hostterm.TraceHeader{Sandbox: w.Name, Term: t.Name, Cols: cols, Rows: rows}, traceMax)
}

// termSettle is how long a new attachment's screen takes to settle: the
// replayed output and the repaint it asks for.
const termSettle = 5 * time.Second

func termScreens(sessions map[string]*hostterm.Session) map[string]termScreen {
	out := map[string]termScreen{}
	for name, s := range sessions {
		select {
		case <-s.Done():
			continue
		default:
		}
		if time.Since(s.Started()) < termSettle {
			continue
		}
		t := termScreen{attached: s.Started()}
		_, _, t.lines = s.Screen()
		t.title, t.topic, t.program = s.Title(), s.Topic(), s.Program()
		t.activity, t.background = s.Activity(), s.Background()
		out[name] = t
	}
	return out
}

// runningTerms lists the daemon's terminals in the order they started.
func runningTerms(l *termd.List) []string {
	var names []string
	started := map[string]time.Time{}
	for _, t := range l.Terminals {
		if validTermName(t.Name) {
			names = append(names, t.Name)
			if t.Started > 0 { // older daemons send none
				started[t.Name] = time.UnixMilli(t.Started)
			}
		}
	}
	orderTerms(names, func(name string) (time.Time, bool) {
		at, ok := started[name]
		return at, ok
	})
	return names
}
