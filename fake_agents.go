//go:build uitest

package main

import (
	"encoding/base64"
	"io"
	"slices"
	"strings"
	"time"
)

// serve -fake -fake-agents: terminals that run made-up agents, to see the
// sidebar's terminals change. Each plays its steps in a loop; a step that asks waits for a
// key.

type fakeStep struct {
	pause      time.Duration
	out, state string // state: "working", "blocked:kind=permission", ...
	msg        string
	ask        bool
}

type fakeAgentRun struct {
	sandbox, term, title string
	program, set         string // set: the title the program sets, in place of a topic
	steps                []fakeStep
	keys                 chan string
}

const (
	fkBold, fkDim, fkRed, fkGreen, fkOff = "\x1b[1m", "\x1b[2m", "\x1b[31m", "\x1b[32m", "\x1b[0m"
)

func seedAgentSandboxes(c *Config) {
	c.Sandboxes = nil
	for _, n := range []string{"web-app", "api-server", "infra", "docs"} {
		c.Sandboxes = append(c.Sandboxes, newSandbox(n))
	}
}

// work is lines of output, a fraction of a second apart.
func work(msg string, lines ...string) []fakeStep {
	steps := []fakeStep{{state: "working", msg: msg}}
	for _, l := range lines {
		pause := 260 * time.Millisecond
		if strings.HasPrefix(l, "●") {
			l, pause = fkBold+l+fkOff, 1300*time.Millisecond
		} else if s := strings.TrimSpace(l); strings.HasPrefix(s, "+") {
			l = fkGreen + l + fkOff
		} else if strings.HasPrefix(s, "-") || strings.Contains(s, "error") {
			l = fkRed + l + fkOff
		} else {
			l = fkDim + l + fkOff
		}
		steps = append(steps, fakeStep{pause: pause, out: l + "\r\n"})
	}
	return steps
}

func (d *Fake) startAgents() {
	ask := func(kind, msg, text string, options ...string) fakeStep {
		out := "\r\n" + fkBold + text + fkOff + "\r\n"
		for i, o := range options {
			mark := "  "
			if i == 0 {
				mark = "❯ "
			}
			out += mark + string(rune('1'+i)) + ". " + o + "\r\n"
		}
		return fakeStep{pause: time.Second, out: out, state: "blocked:kind=" + kind, msg: msg, ask: true}
	}
	done := func(msg string) fakeStep {
		return fakeStep{pause: time.Second, out: "\r\n● " + msg + "\r\n\r\n> ", state: "done", msg: msg, ask: true}
	}
	users := work("一覧の取得をまとめています", "● Read(internal/users/list.go)", "  214 行を読みました", "● Update(internal/users/list.go)", "  -   for _, u := range users {", "  -       u.Teams = s.teams(ctx, u.ID)", "  +   teams := s.teamsOf(ctx, ids(users))", "  +   for i := range users {", "  +       users[i].Teams = teams[users[i].ID]", "● Bash(go test ./internal/users)", "  ok   internal/users        0.412s", "  ok   internal/users/store  1.038s", "")
	search := work("索引の効果を測っています", "● Bash(python bench/search.py)", "  query=invoice   p50 412ms  p95 1.92s", "  query=tanaka    p50 388ms  p95 1.71s", "● Write(migrations/0042_search_index.sql)", "  + CREATE INDEX CONCURRENTLY idx_docs_fts", "  +   ON docs USING gin (to_tsvector('simple', body));", "● Bash(python bench/search.py)", "  query=invoice   p50 31ms   p95 88ms", "")
	types := work("型エラーを直しています", "● Bash(npx tsc --noEmit)", "  src/cart/total.ts(41,9): error TS2345", "  src/cart/total.ts(58,17): error TS18048", "● Update(src/cart/total.ts)", "  -  const rate = rates[region];", "  +  const rate = rates[region] ?? rates.default;", "")
	ci := work("e2e を分けています", "● Bash(scripts/ci-times.sh)", "  lint        0m41s", "  unit        3m12s", "  e2e         9m58s", "● Update(.github/workflows/ci.yml)", "  +    strategy:", "  +      matrix:", "  +        shard: [1, 2, 3]", "")
	child := func(state, title string) string {
		return "\x1b]7501;state=" + state + ":id=sh1:title=" + base64.StdEncoding.EncodeToString([]byte(title)) + "\x1b\\"
	}
	ci = append([]fakeStep{{pause: time.Second, out: child("working", "CI の結果を待つ") + "● PR を出しました。CI が終わったらお知らせします\r\n\r\n> ", state: "working", msg: "1 shell still running", ask: true}, {out: child("clear", "")}}, ci...)
	login := append([]fakeStep{ask("permission", "npm test -- login を実行してよいですか?", "Bash command\r\n\r\n  npm test -- login\r\n\r\nDo you want to proceed?", "Yes", "Yes, and don't ask again for npm test", "No")},
		append(work("テストを実行しています", "● Bash(npm test -- login)", "  PASS  login.test.ts (18)", "  PASS  session.test.ts (24)", ""), done("ログイン画面のテストを直しました"))...)
	pricing := append([]fakeStep{ask("question", "料金ページ、どちらで進めますか?", "料金ページ、どちらで進めますか?", "3 枚のカード", "比較表", "Type something else")},
		append(work("選ばれた案を仕上げています", "● Update(src/pricing.tsx)", "  -  <PlanList plans={plans} />", "  +  <PlanChooser plans={plans} />", "● Bash(npm run build)", "  built in 3.1s", ""), done("料金ページを作り直しました"))...)
	readme := append([]fakeStep{done("英語版の README を書きました。リンク 17 本も確かめました")}, work("直しています", "● Update(README.en.md)", "  + Install the app, then open the setup guide.", "")...)
	runs := []*fakeAgentRun{
		{sandbox: "api-server", term: mainTerm, title: "/users の N+1 を直す", program: "claude", steps: users},
		{sandbox: "api-server", term: "2", title: "検索を速くする", program: "codex", steps: search},
		{sandbox: "web-app", term: "3", title: "型エラーを減らす", program: "grok", steps: types},
		{sandbox: "infra", term: mainTerm, title: "CI を短くする", program: "claude", steps: ci},
		{sandbox: "web-app", term: mainTerm, title: "ログイン画面のテストを直す", program: "claude", steps: login},
		{sandbox: "web-app", term: "2", title: "料金ページを作り直す", program: "agy", set: "Antigravity CLI · 料金ページを作り直す", steps: pricing},
		{sandbox: "docs", term: mainTerm, title: "README を英語にする", program: "claude", set: "✳ Claude Code", steps: readme},
		{sandbox: "docs", term: "2", title: "make serve", program: "bash", set: "dev@docs: ~/work/site", steps: []fakeStep{{pause: time.Second, out: "~/work/site$ ", ask: true}}},
	}
	d.mu.Lock()
	d.agents = map[string]*fakeAgentRun{}
	for _, a := range runs {
		a.keys = make(chan string, 1)
		d.started[a.sandbox] = true
		if d.terms[a.sandbox] == nil {
			d.terms[a.sandbox] = map[string][]*fakeTerm{}
		}
		d.terms[a.sandbox][a.term] = nil
		d.markStarted(a.sandbox, a.term)
		d.agents[a.sandbox+"/"+a.term] = a
	}
	d.mu.Unlock()
	for _, a := range runs {
		head := "\x1b]2;✳ Claude Code\x07\x1b]6464;topic;" + base64.StdEncoding.EncodeToString([]byte(a.title)) + "\x1b\\"
		if a.set != "" {
			head = "\x1b]2;" + a.set + "\x07"
		}
		d.agentWrite(a, head+fkBold+"> "+a.title+fkOff+"\r\n\r\n")
		go func() {
			for {
				for _, s := range a.steps {
					time.Sleep(s.pause)
					out := s.out
					if s.state != "" {
						out += "\x1b]7501;state=" + s.state + ":msg=" + base64.StdEncoding.EncodeToString([]byte(s.msg)) + ":app=fake\x1b\\"
					}
					d.agentWrite(a, out)
					if s.ask {
						select {
						case <-a.keys:
						default:
						}
						d.agentWrite(a, "\r\n"+fkBold+"> "+<-a.keys+fkOff+"\r\n\r\n")
					}
				}
			}
		}()
	}
}

func (d *Fake) agentWrite(a *fakeAgentRun, s string) {
	key := a.sandbox + "/" + a.term
	d.watch(key).Feed([]byte(s))
	d.mu.Lock()
	d.addHistory(key, s)
	ts := slices.Clone(d.terms[a.sandbox][a.term])
	d.mu.Unlock()
	for _, t := range ts {
		_, _ = io.WriteString(t.p, s)
	}
}

// agentInput is input to a made-up agent's terminal: a digit answers at
// once, a line at its Enter.
func (d *Fake) agentInput(key string, b []byte) bool {
	d.mu.Lock()
	a := d.agents[key]
	line := ""
	if a != nil && b[0] != 0x1b {
		switch s := string(b); {
		case s == "\r":
			line = d.typedLine[key]
			delete(d.typedLine, key)
			if line == "" {
				line = "1"
			}
		case len(s) == 1 && s >= "1" && s <= "5" && d.typedLine[key] == "":
			line = s
		default:
			if d.typedLine == nil {
				d.typedLine = map[string]string{}
			}
			d.typedLine[key] += s
		}
	}
	d.mu.Unlock()
	if line != "" {
		select {
		case a.keys <- line:
		default:
		}
	}
	return a != nil
}
