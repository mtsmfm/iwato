package main

import (
	"context"
	"fmt"
	"log"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"iwato/internal/termsync"
)

// notifier polls the sandboxes' proposals waiting for the owner and
// forwards new ones an agent made as Web Push messages, and tells when a
// terminal's program is done, waits for the owner or rings (see observe).
// It pushes only while at least one device is subscribed and no page is
// open and in use (presence.go); without subscriptions it still watches the
// terminals, for the marks on the page (stopped).
//
// A push goes out at once after a quiet spell; what comes within window of
// it is held and goes out as one push when the window is over, so a burst
// of proposals is one notification.
type notifier struct {
	s        *Server
	interval time.Duration
	window   time.Duration
	now      func() time.Time
	mu       sync.Mutex
	seen     map[string]map[string]bool
	pending  map[string]int                   // agent proposals waiting per sandbox, as last read
	held     []PushMessage                    // new messages not pushed yet (poll only)
	sent     time.Time                        // when the last push went out (poll only)
	terms    map[string]map[string]*termWatch // sandbox → terminal
	idle     func() (time.Duration, bool)     // since this PC's last input (hostIdle)
}

// pcActive: the owner who used this PC within it is at the PC, and the
// other devices stay quiet while a browser on it gets the push (as Slack
// holds mobile pushes while the desktop is active).
const pcActive = 5 * time.Minute

func newNotifier(s *Server) *notifier {
	return &notifier{s: s, interval: 15 * time.Second, window: time.Minute, now: time.Now, seen: map[string]map[string]bool{}, pending: map[string]int{}, terms: map[string]map[string]*termWatch{}, idle: hostIdle}
}

func (n *notifier) run(ctx context.Context) {
	t := time.NewTicker(termPoll)
	defer t.Stop()
	var read time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			proposals := n.now().Sub(read) >= n.interval
			if proposals {
				read = n.now()
			}
			if n.s.push != nil && n.s.push.Count() > 0 {
				n.poll(ctx, proposals)
			} else {
				list := n.s.sandboxList()
				for _, w := range list {
					n.watchTerms(w)
				}
				n.forget(list)
			}
		}
	}
}

// poll pushes what is new: the terminals at every call, the proposals too
// when asked (they are read from the gateway, less often).
func (n *notifier) poll(ctx context.Context, proposals bool) {
	start := time.Now()
	defer func() {
		if d := time.Since(start); d > slowRequest {
			log.Printf("notifier: a poll took %v (proposals: %v)", d.Round(time.Millisecond), proposals)
		}
	}()
	list := n.s.sandboxList()
	var messages []PushMessage
	if proposals {
		messages = n.gather(ctx, list)
	} else {
		for _, w := range list {
			messages = append(messages, n.watchTerms(w)...)
		}
		n.forget(list)
	}
	n.push(ctx, list, n.batch(messages))
}

// batch adds the new messages to those held and returns what to push now:
// nothing within window of the last push, else one message for all held.
// While a page is open and in use, the owner sees there what is new: the
// messages are dropped, held ones too, and count as delivered.
func (n *notifier) batch(messages []PushMessage) []PushMessage {
	if n.s.presence.active() {
		if k := len(messages) + len(n.held); k > 0 {
			log.Printf("notifier: dropped %d messages: a page is in use", k)
		}
		n.held = nil
		return nil
	}
	n.held = append(n.held, messages...)
	if len(n.held) == 0 || n.now().Sub(n.sent) < n.window {
		return nil
	}
	held := n.held
	n.held = nil
	n.sent = n.now()
	return []PushMessage{merge(held)}
}

// merge makes one message of several: the counts, and a line per message.
// A click opens what the first one opens.
func merge(messages []PushMessage) PushMessage {
	if len(messages) == 1 {
		return messages[0]
	}
	first := messages[0]
	var sandboxes, lines []string
	for _, m := range messages {
		if !slices.Contains(sandboxes, m.sandbox) {
			sandboxes = append(sandboxes, m.sandbox)
		}
	}
	for _, m := range messages {
		line := "・" + m.summary
		if len(sandboxes) > 1 {
			line = "・" + m.sandbox + ": " + m.summary
		}
		lines = append(lines, line)
	}
	// The push service refuses payloads over 3000 bytes and sw.js shows
	// 300 characters.
	if len(lines) > 5 {
		lines = append(lines[:5], fmt.Sprintf("…ほか %d 件", len(lines)-5))
	}
	m := PushMessage{Body: truncate(strings.Join(lines, "\n"), 300), Tag: first.Tag, Path: first.Path, sandbox: first.sandbox}
	idle := 0
	for _, m := range messages {
		if m.idle {
			idle++
		}
	}
	var counts []string
	if n := len(messages) - idle; n > 0 {
		counts = append(counts, fmt.Sprintf("承認待ち %d 件", n))
	}
	if idle > 0 {
		counts = append(counts, fmt.Sprintf("ターミナル %d 件", idle))
	}
	m.Title = strings.Join(counts, "、")
	if len(sandboxes) == 1 {
		m.Title = first.sandbox + ": " + m.Title
	} else {
		m.sandbox = ""
	}
	return m
}

// gather collects the new messages of every sandbox.
func (n *notifier) gather(ctx context.Context, list []Sandbox) []PushMessage {
	var messages []PushMessage
	for _, w := range list {
		messages = append(messages, n.collect(ctx, w)...)
	}
	n.forget(list)
	return messages
}

// forget drops what it knows of the sandboxes that are gone.
func (n *notifier) forget(list []Sandbox) {
	n.mu.Lock()
	maps.DeleteFunc(n.seen, func(name string, _ map[string]bool) bool { return !listed(list, name) })
	maps.DeleteFunc(n.pending, func(name string, _ int) bool { return !listed(list, name) })
	maps.DeleteFunc(n.terms, func(name string, _ map[string]*termWatch) bool { return !listed(list, name) })
	n.mu.Unlock()
}

func listed(list []Sandbox, name string) bool {
	return slices.ContainsFunc(list, func(w Sandbox) bool { return w.Name == name })
}

func (n *notifier) push(ctx context.Context, list []Sandbox, messages []PushMessage) {
	// Every message carries the current total, so the badge of an app that
	// is not running follows whenever a notification arrives.
	n.mu.Lock()
	badge := 0
	for _, w := range list {
		badge += n.pending[w.Name]
	}
	n.mu.Unlock()
	idle, known := n.idle()
	atPC := known && idle < pcActive
	for _, m := range messages {
		m.Local = n.s.origin
		m.Badge = &badge
		sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		start := time.Now()
		err := n.s.push.Send(sendCtx, m, atPC)
		cancel()
		if err != nil {
			log.Printf("push: sent in %v (at the PC: %v); failed: %s", time.Since(start).Round(time.Millisecond), atPC, strings.ReplaceAll(err.Error(), "\n", "; "))
		} else {
			log.Printf("push: sent in %v (at the PC: %v)", time.Since(start).Round(time.Millisecond), atPC)
		}
	}
}

// pendingRuntime lists only the proposals waiting for the owner, which is
// all the notifier needs (Proposals also reads the policy and the logs).
type pendingRuntime interface {
	PendingProposals(context.Context, Sandbox) ([]PendingProposal, error)
}

// readPending reads the sandbox's pending proposals; ok is false when the
// runtime has none.
func (n *notifier) readPending(ctx context.Context, w Sandbox) (pending []PendingProposal, ok bool, err error) {
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if rt, ok := n.s.rt.(pendingRuntime); ok {
		p, err := rt.PendingProposals(c, w)
		return p, true, err
	}
	if rt, ok := n.s.rt.(proposalRuntime); ok {
		v, err := rt.Proposals(c, w)
		return v.Pending, true, err
	}
	return nil, false, nil
}

// collect returns messages not yet delivered for one sandbox: each
// pending approval an agent proposed is delivered once. Those OpenShell
// drafted from blocked connections are not pushed (the policy tab lists
// them).
func (n *notifier) collect(ctx context.Context, w Sandbox) []PushMessage {
	current := map[string]bool{}
	var out []PushMessage
	n.mu.Lock()
	seen := n.seen[w.Name]
	n.mu.Unlock()
	if seen == nil {
		seen = map[string]bool{}
	}
	add := func(key string, m PushMessage) {
		current[key] = true
		m.sandbox = w.Name
		if !seen[key] {
			out = append(out, m)
		}
	}
	if pending, ok, e := n.readPending(ctx, w); ok {
		if e != nil {
			keep(current, seen, "proposal:")
		} else {
			// The badge counts what is pushed: the agent's proposals, not
			// the ones OpenShell drafts from blocked connections (as the
			// page's badges do, web/app.js agentPending).
			agent := 0
			for _, p := range pending {
				if p.State == "pending-approval" && p.Source == "agent" {
					agent++
					add("proposal:"+p.ID, PushMessage{Title: w.Name + ": 承認待ち", Body: fmt.Sprintf("ポリシーの提案が承認を待っています: %s", p.Summary), Tag: "approval-" + p.ID, Path: openPath(w.Name, "tab", "policy"), summary: p.Summary})
				}
			}
			n.mu.Lock()
			n.pending[w.Name] = agent
			n.mu.Unlock()
		}
	}
	// Keep only keys still present upstream, so the set stays bounded.
	n.mu.Lock()
	n.seen[w.Name] = current
	n.mu.Unlock()
	return append(out, n.watchTerms(w)...)
}

// Terminals (ADR 0040). A program that reports its own state (OSC 7501:
// Claude Code, Codex) is judged by that alone: done, blocked (waiting for
// the owner) and error are pushed (see reported); its bells are not. Of
// other programs, only a bell or a notification outside an input window
// is pushed, at once, once per alertEvery. The screen is never judged.
//
// While a page is in use (presence.go) nothing is pushed: the page marks
// a reported end instead (stopped); a bell is not marked.
const (
	termPoll = 5 * time.Second
	// A bell within ownerWindow after a client's input is the owner's doing.
	ownerWindow = 5 * time.Second
	// Some agents report done between steps and work on.
	statusSettle = 3 * time.Second
	alertEvery   = time.Minute
	// idleLines bounds the last screen lines a push about it shows.
	idleLines = 5
)

// termWatch is what the notifier knows of one terminal.
type termWatch struct {
	stopped  time.Time // when it reported an end, until it reports work or quits
	attached time.Time // the screen's attachment (termScreen.attached)
	alerts   uint64    // termsync.Activity.Alerts seen
	alerted  time.Time // the last alert pushed
	ends     uint64    // termsync.Activity.Ends seen
}

type termEvent int

const (
	termNone termEvent = iota
	termAlert
	termFinished // the program reported done
	termBlocked
	termFailed
)

func newTermWatch(now time.Time, scr termScreen) *termWatch {
	ends := scr.activity.Ends
	if now.Sub(scr.attached) < time.Minute {
		ends = scr.activity.Replayed // reported since the attach (the first poll skips termSettle) is news
	}
	return &termWatch{attached: scr.attached, alerts: scr.activity.Alerts, ends: ends}
}

// observe tells what the terminal's activity brings that is new at now: a
// bell, or the program's own report, with its text.
func (t *termWatch) observe(now time.Time, a termsync.Activity) (termEvent, string) {
	alert, text := t.takeAlerts(a)
	if a.Status.State != "" || a.Ends != t.ends {
		return t.reported(now, a)
	}
	t.stopped = time.Time{} // the program that reported went away
	if !alert || now.Sub(t.alerted) < alertEvery {
		return termNone, ""
	}
	t.alerted = now
	return termAlert, text
}

// reported tells what the program's own report brings that is new: its
// last done or error once it held statusSettle or the program went on to
// anything but work (idle, or a clear as it quit); a block while it still
// holds after statusSettle.
func (t *termWatch) reported(now time.Time, a termsync.Activity) (termEvent, string) {
	if a.Status.State == "working" || a.Status.State == "background" {
		t.ends, t.stopped = a.Ends, time.Time{}
		return termNone, ""
	}
	if a.Ends == t.ends || a.Status == a.Ended && now.Sub(a.EndAt) < statusSettle {
		return termNone, ""
	}
	t.ends = a.Ends
	if a.Ended.State == "blocked" && a.Status != a.Ended {
		return termNone, "" // answered (or given up) already
	}
	t.stopped = now
	ev := map[string]termEvent{"done": termFinished, "blocked": termBlocked, "error": termFailed}[a.Ended.State]
	msg := a.Ended.Msg
	if ev == termBlocked && msg == "" {
		msg = map[string]string{"permission": "承認を待っています", "question": "質問への回答を待っています", "auth": "サインインを待っています"}[a.Ended.Kind]
	}
	return ev, msg
}

func (t *termWatch) takeAlerts(a termsync.Activity) (bool, string) {
	n := 0
	if a.Alerts > t.alerts {
		n = int(min(a.Alerts-t.alerts, uint64(len(a.Recent))))
	}
	t.alerts = a.Alerts
	found, text := false, ""
	for _, al := range a.Recent[len(a.Recent)-n:] {
		if !al.Input.IsZero() && al.At.Sub(al.Input) < ownerWindow {
			continue
		}
		found = true
		if al.Text != "" {
			text = al.Text
		}
	}
	return found, text
}

// watchTerms returns a message for each of the sandbox's terminals that is
// done or rang (none while a page is in use: the page marks those done).
// Terminals that ended are forgotten.
func (n *notifier) watchTerms(w Sandbox) []PushMessage {
	rt, ok := n.s.rt.(screensRuntime)
	if !ok {
		return nil
	}
	screens := rt.TerminalScreens(w)
	now := n.now()
	present := n.s.presence.active()
	n.mu.Lock()
	defer n.mu.Unlock()
	old := n.terms[w.Name]
	current := map[string]*termWatch{}
	var out []PushMessage
	names := slices.Collect(maps.Keys(screens))
	starts, _ := n.s.rt.(terminalStarts)
	orderTerms(names, func(name string) (time.Time, bool) {
		if starts == nil {
			return time.Time{}, false
		}
		return starts.TerminalStarted(w, name)
	})
	for i, name := range names {
		scr := screens[name]
		place := ""
		if len(names) > 1 {
			place = strconv.Itoa(i + 1)
		}
		t := old[name]
		if (t == nil || !t.attached.Equal(scr.attached)) && scr.activity.Replaying {
			if t != nil {
				current[name] = t
			}
			continue // the replay's ends are no news: counted once it is in
		}
		if t == nil || !t.attached.Equal(scr.attached) {
			// First seen, or attached again (after an update of Iwato, a
			// lost connection): the replayed bells are no news. A stop
			// stays marked.
			fresh := newTermWatch(now, scr)
			if t != nil {
				fresh.stopped = t.stopped
			}
			t = fresh
		} else if ev, text := t.observe(now, scr.activity); ev != termNone && !present {
			out = append(out, termMessage(w.Name, name, place, scr.lines, ev, text))
		}
		current[name] = t
	}
	if len(current) == 0 {
		delete(n.terms, w.Name)
	} else {
		n.terms[w.Name] = current
	}
	return out
}

// stopped returns, for each of the sandbox's terminals that stopped and has
// not been taken up since, when it stopped (the page marks it until the owner
// views it). n may be nil (no Web Push).
func (n *notifier) stopped(sandbox string) map[string]int64 {
	if n == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	var out map[string]int64
	for name, t := range n.terms[sandbox] {
		if !t.stopped.IsZero() {
			if out == nil {
				out = map[string]int64{}
			}
			out[name] = t.stopped.Unix()
		}
	}
	return out
}

// termMessage tells that a terminal is done (or rang: alert, with the
// notification's text), with the last lines of its screen that say
// something (not the borders and blank lines an agent's input box draws). A
// newer one about the terminal replaces it on the device. place is its
// number in the page's tabs ("" when it is the only one).
func termMessage(sandbox, term, place string, lines []string, ev termEvent, text string) PushMessage {
	var tail []string
	for i := len(lines) - 1; i >= 0 && len(tail) < idleLines; i-- {
		if l := strings.TrimSpace(lines[i]); strings.IndexFunc(l, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
			tail = append(tail, l)
		}
	}
	slices.Reverse(tail)
	label := sandbox
	if place != "" {
		label += " (" + place + ")"
	}
	words := map[termEvent][2]string{
		termAlert:    {"通知", "ベルが鳴りました"},
		termFinished: {"完了", "作業が終わりました"},
		termBlocked:  {"入力待ち", "入力を待っています"},
		termFailed:   {"エラー", "エラーで止まりました"},
	}[ev]
	what := words[0]
	summary := what
	if place != "" {
		summary = "(" + place + ") " + summary
	}
	body := strings.Join(tail, "\n")
	if text = strings.TrimSpace(text); text != "" {
		body, tail = text, strings.Split(text, "\n")
	}
	if len(tail) > 0 {
		summary += ": " + truncate(tail[len(tail)-1], 60)
	}
	body = truncate(body, 300)
	if body == "" {
		body = words[1]
	}
	return PushMessage{Title: label + ": " + what, Body: body, Tag: "idle-" + sandbox + "-" + term,
		Path: openPath(sandbox, "term", term), sandbox: sandbox, summary: summary, idle: true}
}

// openPath is the page a click on a sandbox's notification opens: the
// sandbox with a terminal session or tab shown (key "term" or "tab").
func openPath(sandbox, key, value string) string {
	q := url.Values{"sandbox": {sandbox}}
	if value != "" {
		q.Set(key, value)
	}
	return "/?" + q.Encode()
}

// keep carries delivered keys over a failed read, so a transient error does
// not cause the same approval to be pushed again.
func keep(current, seen map[string]bool, prefixes ...string) {
	for k := range seen {
		for _, p := range prefixes {
			if strings.HasPrefix(k, p) {
				current[k] = true
			}
		}
	}
}
