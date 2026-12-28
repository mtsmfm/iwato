package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"iwato/internal/hostterm"
	"iwato/internal/native"
	"iwato/internal/termd"
)

func isTermError(err error, code string) bool {
	var e *termd.Error
	return errors.As(err, &e) && e.Code == code
}

// Attach joins or starts one of the sandbox's terminals, which the sandbox's
// daemon runs and Iwato keeps the screen of. A size of 0×0 keeps the terminal's.
func (n *Native) Attach(ctx context.Context, w Sandbox, t TermRef, cols, rows int) (Terminal, error) {
	if !validTermName(t.Name) {
		return nil, errors.New("invalid terminal name")
	}
	if err := n.prepared(ctx); err != nil {
		return nil, err
	}
	defer n.attaching.lock(w.Name)()
	if s := n.session(w.Name, t.Name); s != nil {
		if c, err := s.Attach(); err == nil {
			return c, nil
		}
	}
	o := termd.Open{Name: t.Name, Cols: cols, Rows: rows}
	if t.New {
		o.Cmd = shellCommand
	}
	h, err := n.rt.Attach(ctx, w.Name, o)
	if t.Name == mainTerm && !t.New && isTermError(err, termd.ErrAbsent) {
		// Main starts again only when no terminal runs (the list then shows it
		// alone): a page still showing an ended main does not bring it back next
		// to the others.
		if l, lerr := n.rt.Terminals(ctx, w.Name); lerr == nil && len(runningTerms(&l)) == 0 {
			o.Cmd = shellCommand
			h, err = n.rt.Attach(ctx, w.Name, o)
		}
	}
	switch {
	case isTermError(err, termd.ErrAbsent):
		return nil, errTerminalEnded
	case isTermError(err, termd.ErrLimit):
		return nil, errTerminalLimit()
	case err != nil:
		log.Printf("terminal %s/%s: %v", w.Name, t.Name, english(err))
		return nil, err
	}
	if cols == 0 || rows == 0 {
		cols, rows = h.Hello.Cols, h.Hello.Rows
	}
	s := hostterm.NewRecorded(h, cols, rows, n.openTrace(w, t, cols, rows))
	n.termMu.Lock()
	if n.terms == nil {
		n.terms = map[string]map[string]*hostterm.Session{}
	}
	if n.terms[w.Name] == nil {
		n.terms[w.Name] = map[string]*hostterm.Session{}
	}
	n.terms[w.Name][t.Name] = s
	n.setStarted(w.Name, t.Name, time.UnixMilli(h.Hello.Started))
	n.termMu.Unlock()
	go func() {
		<-s.Done()
		log.Printf("terminal %s/%s ended: %v", w.Name, t.Name, english(s.Err()))
		if f := n.termEnded.Load(); f != nil {
			(*f)(w.Name)
		}
	}()
	return s.Attach()
}

func (n *Native) session(sandbox, term string) *hostterm.Session {
	n.termMu.Lock()
	defer n.termMu.Unlock()
	return n.terms[sandbox][term]
}

// setStarted is called under termMu.
func (n *Native) setStarted(sandbox, term string, at time.Time) {
	if n.termStarted == nil {
		n.termStarted = map[string]time.Time{}
	}
	n.termStarted[sandbox+"/"+term] = at
}

// resume attaches the terminals that the sandbox's daemon runs.
func (n *Native) resume(ctx context.Context, w Sandbox) error {
	l, err := n.rt.Terminals(ctx, w.Name)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range runningTerms(&l) {
		term, err := n.Attach(ctx, w, TermRef{Name: name}, 0, 0)
		if err != nil {
			errs = append(errs, fmt.Errorf("terminal %s: %w", name, err))
			continue
		}
		term.Close() // the session stays
	}
	return errors.Join(errs...)
}

// OnTerminalEnd registers f, told the sandbox whenever a session of one of its
// terminals ends.
func (n *Native) OnTerminalEnd(f func(sandbox string)) { n.termEnded.Store(&f) }

// TerminalsIdle tells whether the sandbox runs no terminal. When some run, Iwato
// has a session of each, so that their ends are seen.
func (n *Native) TerminalsIdle(ctx context.Context, w Sandbox) (bool, error) {
	l, err := n.rt.Terminals(ctx, w.Name)
	if err != nil || len(l.Terminals) == 0 {
		return err == nil, err
	}
	if err := n.resume(ctx, w); err != nil {
		log.Printf("sandbox %s: terminals not resumed: %v", w.Name, english(err))
	}
	return false, nil
}

// Terminals lists the running terminals, or main alone: attaching starts it. All
// are outdated when the sandbox's daemon is older than this Iwato's.
func (n *Native) Terminals(ctx context.Context, w Sandbox) (names, outdated []string, multi bool, e error) {
	l, err := n.rt.Terminals(ctx, w.Name)
	if err != nil {
		return nil, nil, false, err
	}
	n.termMu.Lock()
	maps.DeleteFunc(n.termStarted, func(k string, _ time.Time) bool { return strings.HasPrefix(k, w.Name+"/") })
	for _, t := range l.Terminals {
		n.setStarted(w.Name, t.Name, time.UnixMilli(t.Started))
	}
	if n.termVersion == nil {
		n.termVersion = map[string]int{}
	}
	n.termVersion[w.Name] = l.Version
	n.termMu.Unlock()
	if names = runningTerms(&l); len(names) == 0 {
		names = []string{mainTerm}
	}
	return names, n.SandboxRestartTerms(w, names), true, nil
}

// SandboxRestartTerms are those of names that a restart of the sandbox renews.
func (n *Native) SandboxRestartTerms(w Sandbox, names []string) []string {
	n.termMu.Lock()
	defer n.termMu.Unlock()
	if v, ok := n.termVersion[w.Name]; ok && v < termd.Version {
		return slices.Clone(names)
	}
	return []string{}
}

func (n *Native) TerminalScreens(w Sandbox) map[string]termScreen {
	n.termMu.Lock()
	sessions := maps.Clone(n.terms[w.Name])
	n.termMu.Unlock()
	return termScreens(sessions)
}

func (n *Native) KillTerminal(ctx context.Context, w Sandbox, name string) error {
	n.termMu.Lock()
	s := n.terms[w.Name][name]
	delete(n.terms[w.Name], name)
	n.termMu.Unlock()
	if s != nil {
		// Through its attachment, and through a kill of its own when that did not
		// end it.
		s.Kill()
		select {
		case <-s.Done():
		case <-time.After(10 * time.Second):
		}
		s.Close()
		if errors.Is(s.Err(), io.EOF) {
			return nil
		}
	}
	return n.rt.KillTerminal(ctx, w.Name, name)
}

func (n *Native) TermDir(ctx context.Context, w Sandbox, name string) string {
	if s := n.session(w.Name, name); s != nil {
		return s.Dir(ctx)
	}
	return ""
}

func (n *Native) TerminalStarted(w Sandbox, name string) (time.Time, bool) {
	n.termMu.Lock()
	defer n.termMu.Unlock()
	at, ok := n.termStarted[w.Name+"/"+name]
	return at, ok
}

// dropTerminals forgets the terminals of a sandbox that is stopped.
func (n *Native) dropTerminals(name string) {
	n.termMu.Lock()
	sessions := n.terms[name]
	delete(n.terms, name)
	delete(n.termVersion, name)
	n.termMu.Unlock()
	for _, s := range sessions {
		s.Close()
	}
}

func (n *Native) openTrace(w Sandbox, t TermRef, cols, rows int) *hostterm.Recorder {
	if n.e == nil || !n.e.config.TermTrace {
		return nil
	}
	return newTrace(w, t, cols, rows, func(args []string) (io.WriteCloser, error) {
		p, err := n.rt.RunIn(context.Background(), w.Name, termd.Run{Cmd: args}) // as long as the terminal
		if err != nil {
			return nil, err
		}
		return traceInput{p}, nil
	})
}

// traceInput's Close lets the program finish the file.
type traceInput struct{ *native.Process }

func (p traceInput) Close() error {
	err := p.CloseWrite()
	go func() { _, _ = p.Wait(); _ = p.Process.Close() }()
	return err
}
