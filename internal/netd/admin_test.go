//go:build linux

package netd

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"iwato/internal/netproto"
	"iwato/internal/policy"
)

// TestApplyCredentials: a state's attachments become the sandbox's credentials,
// and one that cannot be told apart is refused with the whole state.
func TestApplyCredentials(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	at := AttachmentState{ID: "1", Provider: "corp", Credentials: []policy.ProfileCredential{{Name: "token"}, {Name: "live", HeaderName: "x-live"}}, Secrets: map[string]string{"token": "secret"}, Grants: map[string]string{"live": "g"}}
	state := func(key []byte, ats ...AttachmentState) State {
		b, err := json.Marshal(State{HandleKey: key, Sandboxes: []SandboxState{{ID: "box", Secret: "sesame", Attachments: ats}}})
		if err != nil {
			t.Fatal(err)
		}
		var s State
		if err := decoder(strings.NewReader(string(b))).Decode(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := admin{server: NewServer(), vault: testVault(), grants: testGrants(t.TempDir())}
	if err := a.apply(state(key, at)); err != nil {
		t.Fatal(err)
	}
	a.grants.setOwner(true)
	if err := a.grants.add(Grant{ID: "g", TokenURL: "https://a.example", ClientID: "c", RefreshToken: "r", AccessToken: "granted", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	h := http.Header{"Authorization": {"Bearer " + policy.DeriveHandle(key, "1", "token")}, "X-Live": {policy.DeriveHandle(key, "1", "live")}}
	d := policy.RequestDecision{CredentialMode: policy.CredentialModeExplicit, BoundProvider: "corp"}
	if _, _, err := a.server.boxes["box"].creds.SubstituteRequest(d, h, "", nil); err != nil || h.Get("Authorization") != "Bearer secret" || h.Get("X-Live") != "granted" {
		t.Error(h, err)
	}
	if both := (Request{Set: &State{}, Forget: "g"}); a.do(both) == nil || len(a.ids) != 1 || a.grants.token("g") != "granted" {
		t.Error("two things in a request")
	}
	for _, s := range []State{state(nil, at), state(key, at, at)} {
		if a.apply(s) == nil {
			t.Error("accepted")
		}
	}
}

// TestRun goes through an update: a second netd takes over from the first with
// the state that one kept, and the first ends once its connections have.
func TestRun(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	begin := func(name string) (stop func(), done chan error, ask func(string) Answer) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		sock := filepath.Join(dir, name)
		before, _ := os.Readlink(netproto.SocketPathIn(dir))
		done = make(chan error, 1)
		go func() { done <- run(ctx, dir, state, sock) }()
		ask = func(q string) Answer {
			t.Helper()
			var out strings.Builder
			if err := pipe(sock, strings.NewReader(q), &out); err != nil {
				t.Fatal(err)
			}
			var a Answer
			if err := json.Unmarshal([]byte(out.String()), &a); err != nil {
				t.Fatalf("%q: %v", out.String(), err)
			}
			return a
		}
		for range 200 {
			if c, err := net.Dial("unix", sock); err == nil {
				c.Close()
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if a := ask(`{"set":{"sandboxes":[]}}`); a.Error == "" || !a.Locked {
			t.Errorf("before it is unlocked: %+v", a)
		}
		if _, err := os.Stat(state); err == nil {
			wrong, _ := json.Marshal(Request{Unlock: []byte(strings.Repeat("w", 32))})
			if a := ask(string(wrong)); !a.WrongKey || !a.Locked {
				t.Errorf("unlocked with another key: %+v", a)
			}
		}
		if now, _ := os.Readlink(netproto.SocketPathIn(dir)); now != before {
			t.Error("a locked one takes the connections")
		}
		unlock, _ := json.Marshal(Request{Unlock: testKey})
		if a := ask(string(unlock)); a.Error != "" || a.Locked {
			t.Fatalf("%+v", a)
		}
		for range 200 {
			if now, _ := os.Readlink(netproto.SocketPathIn(dir)); now != before {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return cancel, done, ask
	}
	request := func() string { // the reply's message
		t.Helper()
		c, err := net.Dial("unix", netproto.SocketPathIn(dir))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		err = netproto.Start(c, netproto.Request{Sandbox: "box", Secret: "sesame", Kind: netproto.KindConnect, Host: "x.example", Port: 22})
		if err == nil {
			t.Fatal("allowed")
		}
		return err.Error()
	}

	if err := os.WriteFile(filepath.Join(dir, "netd-KILLED.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stop1, done1, ask1 := begin("one")
	if got := request(); got != "invalid: unknown sandbox" {
		t.Error("without a state:", got)
	}
	set, _ := json.Marshal(Request{Set: &State{Sandboxes: []SandboxState{{ID: "box", Secret: "sesame", Rules: map[string]policy.Rule{
		"r": {Endpoints: []policy.Endpoint{{Host: "a.example", Port: 22, Protocol: "nonsense"}}}}}}}})
	if a := ask1(string(set)); a.Error != "" || len(a.Dropped["box"]) != 1 {
		t.Errorf("%+v", a)
	}
	if got := request(); got != "denied: no_matching_rule" {
		t.Error("with one:", got)
	}
	for _, bad := range []string{`{"set":{"sandboxes":[{"id":"box"}]}}`, `{"set":{"sandboxes":[],"new_limit":1}}`, `{"set":{"sandboxes":[{"id":"box","secret":"x","rules":{"r":{"Endpoints":[{"NewLimit":1}]}}}]}}`} {
		if a := ask1(bad); a.Error == "" {
			t.Errorf("accepted %s", bad)
		}
	}
	if got := request(); got != "denied: no_matching_rule" {
		t.Error("a refused state changed something:", got)
	}

	open, err := net.Dial("unix", netproto.SocketPathIn(dir)) // one of the first's
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	time.Sleep(50 * time.Millisecond)
	stop2, done2, ask2 := begin("two")
	stop1()
	if got := request(); got != "denied: no_matching_rule" {
		t.Error("after the update:", got)
	}
	select {
	case err := <-done1:
		t.Error("the first left its connection:", err)
	case <-time.After(200 * time.Millisecond):
	}
	// A stopped one still takes a state, and keeps it.
	if a := ask1(`{"set":{"sandboxes":[]}}`); a.Error != "" || !a.Stopping {
		t.Error(a.Error)
	}
	if b, _ := os.ReadFile(state); len(b) == 0 || strings.Contains(string(b), "sandboxes") {
		t.Errorf("kept %q", b)
	} else if b, err := testVault().open("state", b); err != nil || strings.Contains(string(b), `"box"`) {
		t.Errorf("kept %s, %v", b, err)
	}
	open.Close()
	select {
	case err := <-done1:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the first did not end")
	}
	if a := ask2(`{"set":{"sandboxes":[]}}`); a.Error != "" || len(a.Connections) != 0 {
		t.Errorf("%+v", a)
	}
	if got := request(); got != "invalid: unknown sandbox" {
		t.Error("a removed sandbox:", got)
	}
	stop2()
	<-done2
}
