package screen

import (
	"encoding/base64"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Program status (OSC 7501, https://www.superlogical.com/rex/docs/build/program-status):
// a program reports its own state, for itself (the root record) or for ids
// beneath it (an agent's subagents). Claude Code reports only after the
// terminal answered its "?" before the DA1 that follows it.

// statusReply answers "?": the states and kinds this terminal reads.
const statusReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

const (
	maxStatusRecords = 64
	maxStatusMsg     = 2048
)

// Status is what the program reports of itself, its subagents counted:
// State is "" (nothing reported), "idle", "working", "blocked", "done" or
// "error"; Kind says what a block waits for ("permission", "question",
// "auth" or ""); Msg is the program's line about it.
type Status struct {
	State, Kind, Msg string
}

func (t *Term) programStatus(body string) {
	if strings.TrimSpace(body) == "?" {
		t.reply(statusReply)
		return
	}
	var id string
	var r Status
	for _, pair := range strings.Split(body, ":") {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "id":
			id = v
		case "state":
			r.State = v
		case "kind":
			r.Kind = v
		case "msg":
			r.Msg = statusText(v)
		}
	}
	if len(id) > 128 {
		return
	}
	switch r.State {
	case "clear":
		if id == "" {
			t.status = nil
			return
		}
		for k := range t.status {
			if k == id || strings.HasPrefix(k, id+"/") {
				delete(t.status, k)
			}
		}
		return
	case "idle", "working", "done", "error":
		r.Kind = ""
	case "blocked":
		if r.Kind != "permission" && r.Kind != "question" && r.Kind != "auth" {
			r.Kind = ""
		}
	default:
		return
	}
	if t.status == nil {
		t.status = map[string]Status{}
	}
	if _, ok := t.status[id]; !ok && len(t.status) >= maxStatusRecords {
		return
	}
	t.status[id] = r
}

// statusText decodes a report's base64 text, "" when it is not single-line
// UTF-8 text.
func statusText(v string) string {
	if len(v) > maxStatusMsg*4/3+4 {
		return ""
	}
	b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(v, "="))
	if err != nil || len(b) > maxStatusMsg {
		return ""
	}
	if !utf8.Valid(b) || strings.IndexFunc(string(b), unicode.IsControl) >= 0 {
		return ""
	}
	return string(b)
}

// Status is what the program last reported: blocked when it or a subagent
// waits for the owner, working while any works, else the root's state.
func (t *Term) Status() Status {
	root, ok := t.status[""]
	if root.State == "blocked" {
		return root
	}
	var blocked string // the first id in order, for the same answer each time
	var working bool
	for id, r := range t.status {
		switch r.State {
		case "blocked":
			if blocked == "" || id < blocked {
				blocked = id
			}
		case "working":
			working = true
		}
	}
	switch {
	case blocked != "":
		return t.status[blocked]
	case working:
		return Status{State: "working", Msg: root.Msg}
	case !ok && len(t.status) > 0:
		return Status{State: "idle"}
	}
	return root
}
