//go:build linux

package netd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"iwato/internal/netproto"
	"iwato/internal/policy"
)

// advisedBox is a sandbox's HTTP client for policy.local.
func advisedBox(t *testing.T) (s *Server, dir string, call func(method, path, body string) (int, map[string]any), ask func(netproto.Request) (*netproto.Stream, error)) {
	t.Helper()
	s, ask, _ = start(t, stallWait)
	dir = t.TempDir()
	s.advisor = newAdvisor(dir)
	s.advisor.setOwner(true)
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: snapshot("db.example"), PolicyYAML: "version: 1\n"})
	tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		c, err := ask(netproto.Request{Sandbox: "box", Secret: "sesame", Kind: netproto.KindPolicy})
		if err != nil {
			return nil, err
		}
		return c, nil
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return s, dir, func(method, path, body string) (int, map[string]any) {
		t.Helper()
		r, _ := http.NewRequest(method, "http://policy.local"+path, strings.NewReader(body))
		res, err := (&http.Client{Transport: tr}).Do(r)
		if err != nil {
			t.Error(err)
			return 0, nil
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		var v map[string]any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Errorf("%s %s: %s", method, path, b)
		}
		return res.StatusCode, v
	}, ask
}

func proposal(endpoint string) string {
	return `{"intent_summary":"why\u202e\nso","operations":[{"addRule":{"ruleName":"r","rule":{"name":"r","binaries":[{"path":"/usr/bin/gh"}],"endpoints":[` + endpoint + `]}}}]}`
}

func getRule(host string) string {
	return `{"host":"` + host + `","port":443,"protocol":"rest","enforcement":"enforce","rules":[{"allow":{"method":"GET","path":"/a/**"}}]}`
}

func TestAdvisor(t *testing.T) {
	s, dir, call, ask := advisedBox(t)
	id := func(v map[string]any) string {
		ids, _ := v["accepted_chunk_ids"].([]any)
		if len(ids) != 1 || len(v["rejection_reasons"].([]any)) != 0 {
			t.Fatal(v)
		}
		return ids[0].(string)
	}
	if status, v := call("GET", "/v1/policy/current", ""); status != 200 || v["policy_yaml"] != "version: 1\n" {
		t.Error(status, v)
	}
	status, v := call("POST", "/v1/proposals", proposal(getRule("a.example")))
	if status != 202 {
		t.Fatal(status, v)
	}
	one := id(v)
	if _, v := call("POST", "/v1/proposals", proposal(getRule("a.example"))); id(v) != one {
		t.Error("the same rule again waits twice")
	}
	_, v = call("POST", "/v1/proposals", proposal(strings.Replace(getRule("a.example"), "/a/", "/b/", 1)))
	two := id(v)
	if two == one {
		t.Error("another rule for the host took the first one's place")
	}

	// The owner decides while the agent waits.
	if _, v := call("GET", "/v1/proposals/"+one+"/wait?timeout=1", ""); v["status"] != "pending" || v["timed_out"] != true {
		t.Error(v)
	}
	waited := make(chan map[string]any)
	go func() {
		_, v := call("GET", "/v1/proposals/"+one+"/wait", "")
		waited <- v
	}()
	time.Sleep(50 * time.Millisecond)
	ps, _, err := newAdvisor(dir).proposals("box") // as another netd reads it
	if err != nil || len(ps) != 2 || ps[0].Intent != "why so" || !ps[0].Rule.Endpoints[0].AdvisorProposed || ps[0].Rule.Endpoints[0].Rules[0].Allow.Path != "/a/**" {
		t.Fatalf("%+v %v", ps, err)
	}
	if err := s.advisor.decide(Decision{Sandbox: "box", ID: one, Approve: true}); err != nil {
		t.Fatal(err)
	}
	if v := <-waited; v["status"] != "approved" || v["policy_reloaded"] != true || v["timed_out"] != false {
		t.Error(v)
	}
	if err := s.advisor.decide(Decision{Sandbox: "box", ID: two, Reason: "narrower"}); err != nil {
		t.Fatal(err)
	}
	if _, v := call("GET", "/v1/proposals/"+two, ""); v["status"] != "rejected" || v["rejection_reason"] != "narrower" {
		t.Error(v)
	}
	// An approval can be undone, and made again under another name.
	if s.advisor.decide(Decision{Sandbox: "box", ID: two, Undo: true}) == nil {
		t.Error("undid a rejection")
	}
	for _, d := range []struct {
		Decision
		status, name string
	}{{Decision{Undo: true}, pending, "r"}, {Decision{Approve: true, Name: "GitHub_2"}, approved, "GitHub_2"}} {
		d.Sandbox, d.ID = "box", one
		if err := s.advisor.decide(d.Decision); err != nil {
			t.Error(err)
		}
		ps, _, _ := s.advisor.proposals("box")
		if i := slices.IndexFunc(ps, func(p Proposal) bool { return p.ID == one }); ps[i].Status != d.status || ps[i].Name != d.name || ps[i].DecidedAt.IsZero() != (d.status == pending) {
			t.Errorf("%+v", ps[i])
		}
	}
	if s.advisor.decide(Decision{Sandbox: "box", ID: one}) == nil || s.advisor.decide(Decision{Sandbox: "other", ID: one, Approve: true}) == nil {
		t.Error("decided")
	}
	for path, want := range map[string]int{"/v1/proposals/nope": 404, "/v1/proposals/nope/wait": 404, "/v1/nope": 404, "/v1/denials?last=x": 400} {
		if status, v := call("GET", path, ""); status != want || v["error"] == nil {
			t.Error(path, status, v)
		}
	}

	// What was blocked is counted, not proposed.
	for range 3 {
		if _, err := ask(request("no.example")); err == nil {
			t.Fatal("allowed")
		}
	}
	if _, v := call("GET", "/v1/denials?last=1", ""); len(v["denials"].([]any)) != 1 || !strings.Contains(v["denials"].([]any)[0].(string), " DENIED no.example:5432 [reason:") || !strings.Contains(v["denials"].([]any)[0].(string), "[count:3]") {
		t.Error(v)
	}

	// A netd that does not keep them takes none.
	s.advisor.setOwner(false)
	n := s.connections()["box"]
	if status, v := call("POST", "/v1/proposals", proposal(getRule("c.example"))); status != 503 || v["error"] != "try_again" {
		t.Error(status, v)
	}
	for range 100 {
		if s.connections()["box"] < n {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.connections()["box"] >= n {
		t.Error("its connection stays, and the next proposal would come to it")
	}
	s.advisor.setOwner(true)
	s.advisor.remove("box")
	if ps, _, err := s.advisor.proposals("box"); err != nil || len(ps) != 0 {
		t.Error(ps, err)
	}
}

// TestAdvisorRefuses what the owner could not be shown, or would not expect.
func TestAdvisorRefuses(t *testing.T) {
	_, _, call, _ := advisedBox(t)
	for _, e := range []string{
		`{"host":"a.example","port":443,"protocol":"rest"}`,
		`{"host":"a.example","port":443,"path":"/a"}`,
		`{"host":"a.example"}`,
		`{"port":443}`,
		`{"host":"a.example","port":443,"protocol":"tcp"}`,
		`{"host":"a.example","port":443,"tls":"skip"}`,
		`{"host":"a.example","port":443,"credentialBinding":{"provider":"github"}}`,
		`{"host":"a.example","port":443,"protocol":"rest","access":"full","enforcement":"audit"}`,
		`{"host":"a.example","port":443,"protocol":"rest","rules":[{"allow":{"method":"GET","path":"/a","query":{"q":"x"}}}]}`,
		`{"host":"a.example","port":443,"protocol":"rest","rules":[{"allow":{"method":"GET","path":"/a\u202eb"}}]}`,
		`{"host":"a.example","port":443,"protocol":"rest","rules":[{"allow":{"method":"GET","path":"/` + strings.Repeat("a", 600) + `"}}]}`,
		`{"host":"a.example","port":443,"allowed_ips":["nonsense"]}`,
		`{"host":"a.example","port":443,"protocol":"rest","access":"full","deny_rules":[{"method":"DELETE","path":"/admin/**"}]}`,
		`{"host":"a.example","port":443,"protocol":"rest","rules":[{"allow":{"method":"GET","path":"/a\u3164b"}}]}`,
		`{"host":"a.example","ports":[` + strings.Repeat("1,", 40000) + `1]}`,
	} {
		if status, v := call("POST", "/v1/proposals", proposal(e)); status != 202 || len(v["accepted_chunk_ids"].([]any)) != 0 || len(v["rejection_reasons"].([]any)) != 1 {
			t.Errorf("%.100s: %d %v", e, status, v)
		}
	}
	if _, v := call("POST", "/v1/proposals", strings.Replace(proposal(getRule("a.example")), `"ruleName":"r"`, `"ruleName":" `+policy.OpenNetworkRuleName+`"`, 1)); len(v["rejection_reasons"].([]any)) != 1 {
		t.Error("the open network's name:", v)
	}
	for _, b := range []string{"{}", "x", `{"operations":[{}],"approve":true}`} {
		if status, _ := call("POST", "/v1/proposals", b); status != 400 {
			t.Errorf("%s: %d", b, status)
		}
	}
	if _, v := call("POST", "/v1/proposals", `{"operations":[{"removeRule":{}},{"add_rule":{"rule":{"endpoints":[{"host":"a.example","port":22}]}}}]}`); len(v["accepted_chunk_ids"].([]any)) != 1 || len(v["rejection_reasons"].([]any)) != 1 {
		t.Error(v)
	}
	n := 1
	for i := range maxPending + 5 {
		_, v := call("POST", "/v1/proposals", proposal(getRule(fmt.Sprintf("h%d.example", i))))
		n += len(v["accepted_chunk_ids"].([]any))
	}
	if n != maxPending {
		t.Errorf("%d wait", n)
	}
}

// TestAdvisorKeepsFew: old decisions go, what waits stays, and what is blocked
// is bounded.
func TestAdvisorKeepsFew(t *testing.T) {
	a := newAdvisor(t.TempDir())
	a.setOwner(true)
	add := func(i int) string {
		var o operation
		if err := decodeSnake([]byte(`{"addRule":{"rule":{"endpoints":[{"host":"h`+fmt.Sprint(i)+`.example","port":22}]}}}`), &o); err != nil {
			t.Fatal(err)
		}
		ids, refused, err := a.submit("box", "", []operation{o})
		if err != nil || len(ids) != 1 {
			t.Fatal(refused, err)
		}
		return ids[0]
	}
	first := add(0)
	old, _, _ := a.proposals("box")
	old = slices.Clone(old)
	for i := range maxProposals - 1 {
		old = append(old, Proposal{ID: fmt.Sprint(i), Status: rejected, DecidedAt: time.Unix(int64(i), 0)})
	}
	b, _ := json.Marshal(old)
	if err := os.WriteFile(a.path("box"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	add(1)
	if ps, _, err := a.proposals("box"); err != nil || ps[1].ID != "1" {
		t.Error("not the earliest decision went", err)
	}
	if ps, _, err := a.proposals("box"); err != nil || len(ps) != maxProposals || ps[0].ID != first {
		t.Error(len(ps), err)
	}
	// What was decided last stays, however old the proposal.
	if err := a.decide(Decision{Sandbox: "box", ID: first, Approve: true}); err != nil {
		t.Fatal(err)
	}
	add(-1)
	if ps, _, _ := a.proposals("box"); len(ps) != maxProposals || ps[0].ID != first {
		t.Error("the last decision is gone")
	}
	for i := range maxBlocked + 10 {
		a.block("box", fmt.Sprint(i), 1, "", "", "")
	}
	a.block("huge", strings.Repeat("h", 9999), 1, strings.Repeat("M", 9999), strings.Repeat("/", 9999), strings.Repeat("r", 9999))
	if b, _ := json.Marshal(a.denials("huge")); len(b) > 2000 {
		t.Error(len(b), "bytes for one that was blocked")
	}
	if d := a.denials("box"); len(d) != maxBlocked || d[0].Host != fmt.Sprint(maxBlocked+9) {
		t.Error(len(d), d[0])
	}
}

// TestAdvisorStream: a policy that changes leaves policy.local alone, and a
// sandbox that goes ends it.
func TestAdvisorStream(t *testing.T) {
	s, _, _, ask := advisedBox(t)
	c, err := ask(netproto.Request{Sandbox: "box", Secret: "sesame", Kind: netproto.KindPolicy})
	if err != nil {
		t.Fatal(err)
	}
	s.Set(Sandbox{ID: "box", Secret: "sesame", Policy: &policy.Snapshot{}})
	if _, err := io.WriteString(c, "GET /v1/denials HTTP/1.1\r\nHost: policy.local\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Read(make([]byte, 100)); n == 0 {
		t.Fatal(err)
	}
	s.Remove("box")
	if _, err := io.Copy(io.Discard, c); err == nil {
		t.Error("still open, or ended as if whole")
	}
	if _, err := ask(netproto.Request{Sandbox: "box", Secret: "wrong", Kind: netproto.KindPolicy}); err == nil {
		t.Error("the secret does not matter")
	}
}

// TestAdminDecides: Iwato lists a sandbox's proposals and decides over the admin
// socket.
func TestAdminDecides(t *testing.T) {
	dir := t.TempDir()
	a := &admin{server: NewServer(), file: dir + "/state.json", vault: testVault(), grants: testGrants(dir)}
	a.server.advisor = newAdvisor(dir)
	a.server.advisor.setOwner(true)
	ln, err := net.Listen("unix", dir+"/admin")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go a.serve(ln)
	ask := func(q Request) (r Answer) {
		t.Helper()
		b, _ := json.Marshal(q)
		var out strings.Builder
		if err := pipe(dir+"/admin", strings.NewReader(string(b)), &out); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(out.String()), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := ask(Request{Set: &State{Sandboxes: []SandboxState{{ID: "box", Secret: "s"}}}}); r.Error != "" {
		t.Fatal(r.Error)
	}
	var o operation
	if err := decodeSnake([]byte(`{"addRule":{"rule":{"endpoints":[{"host":"a.example","port":22}]}}}`), &o); err != nil {
		t.Fatal(err)
	}
	ids, _, err := a.server.advisor.submit("box", "", []operation{o})
	if err != nil {
		t.Fatal(err)
	}
	a.server.advisor.block("box", "b.example", 443, "", "", "no")
	if r := ask(Request{Asked: "box"}); r.Waiting["box"] != 1 || len(r.Proposals) != 1 || r.Proposals[0].Rule.Endpoints[0].Host != "a.example" || len(r.Blocked) != 1 {
		t.Errorf("%+v", r)
	}
	if r := ask(Request{Decide: &Decision{Sandbox: "box", ID: ids[0], Approve: true}}); r.Error != "" || r.Waiting["box"] != 0 || r.Proposals != nil {
		t.Errorf("%+v", r)
	}
	if r := ask(Request{Decide: &Decision{Sandbox: "box", ID: "x"}}); r.Error == "" {
		t.Error("decided")
	}
}
