package screen

import (
	"encoding/base64"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Program status (OSC 7501, https://www.superlogical.com/rex/docs/build/program-status):
// a program reports its own state. Claude Code reports only after the
// terminal answered its "?" before the DA1 that follows it. Reports for
// ids beneath the program (subagents) are not kept: what the program says
// of itself decides, as in Orca.

// statusReply answers "?": the states and kinds this terminal reads.
const statusReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

const (
	maxStatusMsg = 2048
	maxTopic     = 60 // characters
)

// Status is what the program last reported of itself: State is ""
// (nothing, or cleared), "idle", "working", "blocked", "done" or "error";
// Kind says what a block waits for ("permission", "question", "auth" or
// ""); Msg is the program's line about it.
type Status struct {
	State, Kind, Msg string
}

func (t *Term) programStatus(body string) {
	if !t.Statuses {
		return
	}
	if strings.TrimSpace(body) == "?" {
		t.reply(statusReply)
		return
	}
	var r Status
	for _, pair := range strings.Split(body, ":") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "id":
			return
		case "state":
			r.State = v
		case "kind":
			r.Kind = v
		case "msg":
			r.Msg = statusText(v)
		}
	}
	switch r.State {
	case "clear":
		r = Status{}
	case "idle", "working", "done", "error":
		r.Kind = ""
	case "blocked":
		if r.Kind != "permission" && r.Kind != "question" && r.Kind != "auth" {
			r.Kind = ""
		}
	default:
		return
	}
	if r.Msg == "" && r.State == t.status.State && r.Kind == t.status.Kind {
		r.Msg = t.status.Msg // a repeat without its line
	}
	if r != t.status && (r.State == "done" || r.State == "blocked" || r.State == "error") {
		t.ended, t.ends = r, t.ends+1 // a repeat (a redraw, a state sent unasked) is no new end
	}
	t.status = r
}

// statusText decodes a report's base64 text, its line breaks and tabs as
// spaces; "" when it is not UTF-8 text.
func statusText(v string) string {
	if len(v) > maxStatusMsg*4/3+4 {
		return ""
	}
	b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(v, "="))
	if err != nil || len(b) > maxStatusMsg {
		return ""
	}
	text := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		return r
	}, string(b))
	if !utf8.Valid(b) || strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return ""
	}
	return text
}

// Status is what the program last reported of itself (OSC 7501).
func (t *Term) Status() Status { return t.status }

// ClearStatus forgets the reported state: the program went away.
func (t *Term) ClearStatus() { t.status, t.topic = Status{}, "" }

// Topic is what the program says it works on (iwato-topic, which the
// sandbox's AGENTS.md tells agents to run).
func (t *Term) Topic() string { return t.topic }

// Ended is the program's last report of done, blocked or error, and how
// many it made so far: one that a clear or more reports followed at once
// is still counted.
func (t *Term) Ended() (Status, uint64) { return t.ended, t.ends }

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
