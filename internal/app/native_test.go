package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"iwato/internal/native"
	"iwato/internal/netd"
	"iwato/internal/policy"
	"iwato/internal/termd"
)

// fakeNetd keeps what a netd is told and has proposals for every sandbox.
type fakeNetd struct {
	nativeRuntime // what the fake does not have
	state         netd.State
	proposals     []netd.Proposal
	blocked       []netd.Blocked
	fail          error
	undecided     error
	sets          int
	grants        map[string]netd.Grant
	kept          error // of a request to forget one
	locked        bool
	env           map[string]string // the last one given
	noEnv         error             // of SetEnv
	running       bool
}

type noPrograms struct{ nativeRuntime }

func (noPrograms) RunIn(context.Context, string, termd.Run) (*native.Process, error) {
	return nil, errors.New("no programs")
}

func (f *fakeNetd) Box(context.Context, string) (native.BoxState, error) {
	return native.BoxState{ID: "x", Running: f.running}, nil
}

func (f *fakeNetd) SetEnv(_ context.Context, _ string, vars map[string]string) error {
	if f.noEnv != nil {
		return f.noEnv
	}
	f.env = vars
	return nil
}

func (f *fakeNetd) Ask(_ context.Context, q netd.Request) (netd.Answer, error) {
	a := netd.Answer{KeepsGrants: true}
	if f.fail != nil {
		return a, f.fail
	}
	switch {
	case q.Grant != nil:
		f.grants[q.Grant.ID] = *q.Grant
	case q.Forget != "" && f.kept != nil:
		return a, f.kept
	case q.Forget != "":
		delete(f.grants, q.Forget)
	case q.Refresh != "":
		g := f.grants[q.Refresh]
		g.ExpiresAt = time.Now().Add(time.Hour)
		f.grants[q.Refresh] = g
	case q.Set != nil:
		f.state, f.sets = *q.Set, f.sets+1
	case q.Asked != "":
		a.Proposals, a.Blocked = slices.Clone(f.proposals), f.blocked
	case q.Decide != nil:
		if f.undecided != nil {
			return a, f.undecided
		}
		i := slices.IndexFunc(f.proposals, func(p netd.Proposal) bool { return p.ID == q.Decide.ID })
		p := &f.proposals[i]
		p.DecidedAt, p.Reason = time.Now(), q.Decide.Reason
		switch {
		case q.Decide.Undo:
			p.Status = "pending"
		case q.Decide.Approve:
			p.Status, p.Name = "approved", q.Decide.Name
		default:
			p.Status = "rejected"
		}
	}
	if f.locked {
		return netd.Answer{Locked: true}, nil
	}
	a.Grants = map[string]netd.GrantStatus{}
	for id, g := range f.grants {
		a.Grants[id] = netd.GrantStatus{ExpiresAt: g.ExpiresAt, RefreshedAt: time.Now()}
	}
	return a, nil
}

func (f *fakeNetd) rules(t *testing.T, n *Native, sandbox string) map[string]policy.Rule {
	t.Helper()
	id, err := n.rec.of(sandbox)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range f.state.Sandboxes {
		if s.ID == id.ID {
			return s.Rules
		}
	}
	t.Fatal("netd does not know", sandbox)
	return nil
}

func (f *fakeNetd) propose(id, name, host, path string) {
	f.proposals = append(f.proposals, netd.Proposal{ID: id, Name: name, Intent: "need it", Status: "pending", CreatedAt: time.Now(), Rule: policy.Rule{Name: name, Binaries: []policy.Binary{{Path: "/usr/bin/curl"}}, Endpoints: []policy.Endpoint{
		{Host: host, Port: 443, Protocol: "rest", Enforcement: policy.EnforcementEnforce, Rules: []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: path}}}}}}})
}

func newNative(t *testing.T) (*Native, *fakeNetd) {
	f := &fakeNetd{nativeRuntime: noPrograms{}, grants: map[string]netd.Grant{}}
	return &Native{rt: f, store: &policyStore{}, rec: newRecords(t.TempDir()), sandboxes: func() []Sandbox { return []Sandbox{newSandbox("dev"), newSandbox("other")} }}, f
}

// TestNativePolicy: each change is one version, which netd has before it counts.
func TestNativePolicy(t *testing.T) {
	n, f := newNative(t)
	w, ctx := newSandbox("dev"), t.Context()
	version := func(want uint32, rules ...string) {
		t.Helper()
		st, err := n.LatestPolicy(ctx, w)
		if err != nil || st.Revision.Version != want || st.ActiveVersion != want {
			t.Fatal(st, err)
		}
		var got []string
		for k := range st.Revision.Policy.NetworkPolicies {
			got = append(got, k)
		}
		slices.Sort(got)
		if !slices.Equal(got, rules) {
			t.Errorf("rules %v", got)
		}
		if sent := f.rules(t, n, "dev"); rulesKey(sent) != rulesKey(st.Revision.Policy.NetworkPolicies) {
			t.Error("netd has others:", sent)
		}
	}
	if rules, err := n.PolicyRules(ctx, w); err != nil || rules != nil {
		t.Error("a policy before the first:", rules, err)
	}
	for i, host := range []string{"a.example", "b.example"} {
		c, err := n.EditPolicy(ctx, w, PolicyEdit{Op: "add", Rule: host[:1], Host: host, Ports: []uint32{443}, Binaries: []string{"/usr/bin/curl"}})
		if err != nil || c.Version != uint32(i+1) || c.Rule != host[:1] {
			t.Fatal(c, err)
		}
	}
	version(2, "a", "b")
	if len(f.state.Sandboxes) != 2 || len(f.state.HandleKey) != 32 {
		t.Errorf("%+v", f.state)
	}
	if b := f.rules(t, n, "dev")["a"].Binaries; len(b) != 1 || b[0].Path != everyProgram {
		t.Error("a rule that netd cannot apply:", b)
	}

	// A rule for some programs is not opened by an addition to it.
	if c, err := n.EditPolicy(ctx, newSandbox("other"), PolicyEdit{Op: "add", Rule: "x", Host: "x.example", Ports: []uint32{443}}); err != nil || c.Rule != "x" {
		t.Error(c, err)
	}
	if _, err := n.ReplacePolicyRules(ctx, newSandbox("other"), 1, map[string]policy.Rule{"x": storeRule("closed.example")}); err != nil {
		t.Error(err)
	}
	if c, err := n.EditPolicy(ctx, newSandbox("other"), PolicyEdit{Op: "add", Rule: "x", Host: "x.example", Ports: []uint32{443}}); err != nil || c.Rule != "x_2" || forEveryProgram(f.rules(t, n, "other")["x"]) {
		t.Error(c, err)
	}
	if _, err := n.ReplacePolicyRules(ctx, newSandbox("other"), 3, map[string]policy.Rule{"allow_y_example_443": storeRule("closed.example")}); err != nil {
		t.Error(err)
	}
	if c, err := n.EditPolicy(ctx, newSandbox("other"), PolicyEdit{Op: "add", Host: "y.example", Ports: []uint32{443}}); err != nil || c.Rule != "allow_y_example_443_2" {
		t.Error(c, err)
	}

	// What netd does not take is no version.
	f.fail = errors.New("no netd")
	if _, err := n.EditPolicy(ctx, w, PolicyEdit{Op: "remove", Rule: "a"}); err == nil {
		t.Error("the failure is not told")
	}
	f.fail = nil
	version(2, "a", "b")
	sets := f.sets
	if _, err := n.RemoveProvider(ctx, w, "none"); err != nil || f.sets != sets+1 {
		t.Error("netd is not told by a change of nothing:", err)
	}
	f.fail = errors.New("no netd")
	_, _ = n.EditPolicy(ctx, w, PolicyEdit{Op: "remove", Rule: "a"})
	f.fail, sets = nil, f.sets
	if err := n.Sync(ctx, false); err != nil || f.sets != sets+1 {
		t.Error("netd may have the failed one:", err)
	}
	if err := n.Sync(ctx, false); err != nil || f.sets != sets+1 {
		t.Error("sent again:", err)
	}

	if c, err := n.RemoveProvider(ctx, w, "none"); err != nil || c.Version != 2 || f.sets != sets+1 {
		t.Error("a change of nothing:", c, err)
	}
	if _, err := n.ReplacePolicyRules(ctx, w, 1, nil); err == nil {
		t.Error("an old version was replaced")
	}
	if c, err := n.ReplacePolicyRules(ctx, w, 2, map[string]policy.Rule{"b": storeRule("b.example")}); err != nil || c.Version != 3 {
		t.Error(c, err)
	}
	version(3, "b")
	commits, err := n.PolicyCommits(ctx, w, 10)
	if err != nil || len(commits) != 3 {
		t.Fatal(commits, err)
	}
	if v, err := n.RevertPolicyCommit(ctx, w, commits[0].SHA); err != nil || v != 4 {
		t.Error(v, err)
	}
	version(4, "a", "b")
	if h, err := n.PolicyHistory(ctx, w); err != nil || len(h) != 4 || h[0].Version != 4 || !h[0].Active || h[3].Version != 1 || h[3].Active {
		t.Error(h, err)
	}
	if p, err := n.PolicyAt(ctx, w, 1); err != nil || p.Version != 1 || p.Active != 4 || len(p.Rules) != 1 {
		t.Error(p, err)
	}
	if st, err := n.PolicyStore(ctx, w); err != nil || st.State != "synced" || st.Version != 4 {
		t.Error(st, err)
	}

	// Another start of Iwato knows the same sandboxes.
	id, _ := n.rec.of("dev")
	again := &records{path: n.rec.path}
	if x, err := again.of("dev"); err != nil || x.ID != id.ID || x.CAKey != id.CAKey {
		t.Error("another identity:", err)
	}
	if o, _ := again.of("other"); o.UID == id.UID || o.ID == id.ID {
		t.Error("shared identities")
	}
	if err := n.ForgetPolicyStore("dev"); err != nil {
		t.Error(err)
	}
	if x, _ := n.rec.of("dev"); x.ID == id.ID || x.UID != id.UID {
		t.Errorf("a deleted sandbox made again: %+v", x)
	}
	if rules, _ := n.PolicyRules(ctx, w); rules != nil {
		t.Error("a deleted sandbox's policy is left")
	}
}

func TestNativeProposals(t *testing.T) {
	n, f := newNative(t)
	w, ctx := newSandbox("dev"), t.Context()
	f.propose("p1", "api", "api.example", "/v1/**")
	f.propose("p2", "api", "api2.example", "/v2/**")
	f.propose("p3", "bad", "bad.example", "/**")
	view := func() ProposalView {
		t.Helper()
		v, err := n.Proposals(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := view()
	if len(v.Pending) != 3 || v.Pending[0].Intent != "need it" || v.Pending[0].Source != "agent" {
		t.Fatalf("%+v", v.Pending)
	}
	if p, err := n.PreviewApproval(ctx, w, v.Pending[0].ID, v.Pending[0].Digest, nil); err != nil || !strings.Contains(p.YAML, "api.example") {
		t.Error(p, err)
	}
	if _, err := n.DecideProposal(ctx, w, "approve", v.Pending[0].ID, "other", nil); err == nil {
		t.Error("approved what the owner did not see")
	}
	items := []ProposalApproval{{ID: v.Pending[0].ID, Digest: v.Pending[0].Digest}, {ID: v.Pending[1].ID, Digest: v.Pending[1].Digest}, {ID: "none"}}
	b, err := n.ApproveProposals(ctx, w, items, nil)
	if err != nil || len(b.Changes) != 2 || len(b.Skipped) != 1 || b.Changes[1].Version != 1 || b.Changes[1].Rule != "api_2" {
		t.Fatalf("%+v %v", b, err)
	}
	rules := f.rules(t, n, "dev")
	if len(rules) != 2 || rules["api_2"].Endpoints[0].Host != "api2.example" || !rules["api"].Endpoints[0].AdvisorProposed || len(droppedParts(rules)) != 0 {
		t.Errorf("%+v", rules)
	}
	if _, err := n.DecideProposal(withRejectNote(ctx, "no  thanks"), w, "reject", v.Pending[2].ID, v.Pending[2].Digest, nil); err != nil || f.proposals[2].Reason != "the owner rejected this rule in Iwato: no thanks" {
		t.Error(err, f.proposals[2].Reason)
	}
	v = view()
	if len(v.Pending) != 0 || len(v.Rejected) != 1 || len(v.Unlinked) != 0 || len(v.Policy.Rules) != 2 || len(v.Policy.Rules[1].Chunks) != 1 || v.Policy.Rules[1].Source != "proposal" {
		t.Errorf("%+v", v)
	}

	// Undone, it waits again; so does one whose rule is gone.
	link := v.Policy.Rules[1].Chunks[0]
	if _, err := n.UndoProposal(ctx, w, link.ID, true); err == nil {
		t.Error("restored one whose rule is there")
	}
	if c, err := n.UndoProposal(ctx, w, link.ID, false); err != nil || c.Version != 2 || len(f.rules(t, n, "dev")) != 1 || f.proposals[1].Status != "pending" {
		t.Error(c, err, f.proposals[1].Status)
	}
	if _, err := n.EditPolicy(ctx, w, PolicyEdit{Op: "remove", Rule: "api"}); err != nil {
		t.Fatal(err)
	}
	if v = view(); len(v.Unlinked) != 1 {
		t.Fatalf("%+v", v.Unlinked)
	}
	if _, err := n.UndoProposal(ctx, w, v.Unlinked[0].ID, true); err != nil || f.proposals[0].Status != "pending" {
		t.Error(err)
	}

	// The sandbox could not be told of an approval: the next try adds no rule.
	v = view()
	f.undecided = errors.New("no netd")
	if _, err := n.DecideProposal(ctx, w, "approve", v.Pending[0].ID, v.Pending[0].Digest, nil); err == nil {
		t.Error("the failure is not told")
	}
	f.undecided = nil
	if c, err := n.DecideProposal(ctx, w, "approve", v.Pending[0].ID, v.Pending[0].Digest, nil); err != nil || c.Rule != "api" || len(f.rules(t, n, "dev")) != 1 {
		t.Error(c, err, f.rules(t, n, "dev"))
	}
	// A rejected one can be approved after all, but not with others from an old page.
	if b, err := n.ApproveProposals(ctx, w, []ProposalApproval{{ID: v.Rejected[0].ID, Digest: v.Rejected[0].Digest}}, nil); err != nil || len(b.Changes) != 0 {
		t.Error("approved a rejected one with others:", err)
	}
	if c, err := n.DecideProposal(ctx, w, "approve", v.Rejected[0].ID, v.Rejected[0].Digest, nil); err != nil || c.Rule != "bad" {
		t.Error(c, err)
	}

	// Each has a rule of its own, also when another is the same or was removed.
	f.propose("p4", "bad", "bad.example", "/**")
	f.propose("p5", "_provider_x", "odd.example", "/**")
	f.propose("p6", "gone", "other.example", "/**")
	f.proposals = append(f.proposals, netd.Proposal{ID: "p7", Name: "gone", Status: "approved", Rule: f.proposals[0].Rule})
	for id, want := range map[string]string{"p4": "bad_2", "p5": "proposed_provider_x", "p6": "gone_2"} {
		p := view().Pending
		x := p[slices.IndexFunc(p, func(p PendingProposal) bool { return p.ID == requestID(id) })]
		if c, err := n.DecideProposal(ctx, w, "approve", x.ID, x.Digest, nil); err != nil || c.Rule != want {
			t.Error(id, c, err)
		}
	}
	if _, err := n.UndoProposal(ctx, w, requestID("p7"), false); err == nil {
		t.Error("undid one whose rule is gone")
	}
	for id, gone := range map[string]string{"p4": "bad_2", "p6": "gone_2"} {
		before := len(f.rules(t, n, "dev"))
		_, err := n.UndoProposal(ctx, w, requestID(id), false)
		if _, there := f.rules(t, n, "dev")[gone]; err != nil || there || len(f.rules(t, n, "dev")) != before-1 {
			t.Error(id, err, f.rules(t, n, "dev"))
		}
	}

	old := time.Now().Add(-time.Hour)
	f.blocked = []netd.Blocked{
		{Host: "api.example", Port: 443, Method: "POST", Path: "/v1/x", Count: 2, Last: time.Now(), Reason: "no rule"},
		{Host: "api.example", Port: 443, Method: "GET", Path: "/v1/x", Count: 1, Last: old}, // allowed since
		{Host: "api.example", Port: 443, Count: 1, Last: old},                               // so is this
		{Host: "api.example", Port: 443, Count: 1, Last: time.Now().Add(time.Hour), Reason: "blocked_ip"},
		{Host: "new.example", Port: 443, Count: 1, Last: time.Now(), Reason: "no rule"}}
	v = view()
	if len(v.Blocked) != 2 || v.Blocked[0].Reason != "blocked_ip" || v.Blocked[1].Host != "new.example" {
		t.Errorf("%+v", v.Blocked)
	}
	if d := v.Policy.Rules[0].Endpoints[0].Denied; len(d) != 1 || d[0].Method != "POST" || d[0].Count != 2 {
		t.Errorf("%+v", d)
	}
}

func TestShowBlockedByWildcard(t *testing.T) {
	now := time.Now()
	p := &CurrentPolicy{Rules: []PolicyRuleView{{Endpoints: []EndpointView{{Host: "*.example.com", Ports: []uint32{443}}}}}}
	got := showBlocked(p, now, []netd.Blocked{
		{Host: "a.example.com", Port: 443, Last: now.Add(-time.Hour)},
		{Host: "example.com", Port: 443, Last: now.Add(-time.Hour)}})
	if len(got) != 1 || got[0].Host != "example.com" {
		t.Errorf("%+v", got)
	}
}

// Allowed for every program, a rule stays its own, with its credential.
func TestAnyProgram(t *testing.T) {
	n, f := newNative(t)
	w, ctx := newSandbox("dev"), t.Context()
	old := storeRule("x.example")
	old.Endpoints[0].CredentialBinding = &policy.CredentialBinding{Provider: "gh"}
	if _, err := n.ReplacePolicyRules(ctx, w, 0, map[string]policy.Rule{"x": old}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.EditPolicy(ctx, w, PolicyEdit{Op: "add", Host: "x.example", Ports: []uint32{443}}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.EditPolicy(ctx, w, PolicyEdit{Op: "any-program", Rule: "x"}); err != nil {
		t.Fatal(err)
	}
	r := f.rules(t, n, "dev")
	if x := r["x"]; len(r) != 2 || !forEveryProgram(x) || x.Endpoints[0].CredentialBinding == nil {
		t.Errorf("%+v", r)
	}
}

func TestDroppedParts(t *testing.T) {
	audit := storeRule("audit.example")
	audit.Binaries = []policy.Binary{{Path: everyProgram}}
	audit.Endpoints[0].Protocol, audit.Endpoints[0].Enforcement = "rest", policy.EnforcementAudit
	got := droppedParts(map[string]policy.Rule{"audit": audit, "curl": storeRule("curl.example")})
	if len(got) != 2 || got[0].Rule != "audit" || got[0].Host != "audit.example" || got[1].Rule != "curl" {
		t.Errorf("%+v", got)
	}
}
