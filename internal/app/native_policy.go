package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"iwato/internal/policy"
)

// The sandbox's repository (policy_store.go) is the only place its policy is
// kept. A change is written as a commit, sent to netd, and becomes the branch
// once netd took it; a policy's version is its place in the history.

type storedPolicy struct {
	name    string
	repo    *git.Repository // nil: the sandbox has none
	head    plumbing.Hash
	rules   map[string]policy.Rule
	version uint32
	at      time.Time
}

// stored is the sandbox's policy, which the caller does not change.
func (n *Native) stored(name string) (*storedPolicy, error) {
	n.readMu.Lock()
	defer n.readMu.Unlock()
	p := &storedPolicy{name: name, rules: map[string]policy.Rule{}}
	var err error
	if p.repo, err = n.store.open(name, false); err != nil || p.repo == nil {
		return p, err
	}
	if p.head, err = n.store.head(p.repo); err != nil || p.head.IsZero() {
		return p, err
	}
	if last := n.read[name]; last != nil && last.head == p.head {
		p.rules, p.version, p.at = last.rules, last.version, last.at
		return p, nil
	}
	commits, err := n.store.log(p.repo, 1<<30)
	if err != nil {
		return nil, err
	}
	p.version, p.at = uint32(len(commits)), time.Unix(commits[0].Time, 0)
	b, _, err := n.store.content(p.repo, p.head)
	if err != nil {
		return nil, err
	}
	if p.rules, err = decodeStoreRules(b); err != nil {
		return nil, err
	}
	if n.read == nil {
		n.read = map[string]*storedPolicy{}
	}
	n.read[name] = p
	return p, nil
}

// changePolicy applies what change makes of the sandbox's rules. A change that
// makes nothing else adds no version.
func (n *Native) changePolicy(ctx context.Context, w Sandbox, note PolicyNote, change func(*storedPolicy) (map[string]policy.Rule, error)) (uint32, error) {
	return n.changeNoted(ctx, w, &note, change)
}

// changeNoted reads note after change, which may write it.
func (n *Native) changeNoted(ctx context.Context, w Sandbox, note *PolicyNote, change func(*storedPolicy) (map[string]policy.Rule, error)) (uint32, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	cur, err := n.stored(w.Name)
	if err != nil {
		return 0, err
	}
	if cur.repo == nil {
		if cur.repo, err = n.store.open(w.Name, true); err != nil {
			return 0, err
		}
	}
	old := rulesKey(cur.rules)
	rules, err := change(cur)
	if errors.Is(err, errNoChange) || err == nil && cur.version > 0 && rulesKey(rules) == old {
		if n.behind {
			return cur.version, n.send(ctx, nil, nil)
		}
		return cur.version, nil
	}
	if err != nil {
		return 0, err
	}
	content, err := encodeStorePolicy(&policy.SandboxPolicy{NetworkPolicies: rules})
	if err != nil {
		return 0, err
	}
	c, err := n.store.write(cur.repo, content, cur.head, commitMessage(note.Kind, note.Message))
	if err != nil {
		return 0, err
	}
	next := &storedPolicy{name: w.Name, rules: rules, version: cur.version + 1}
	if err := n.send(ctx, next, nil); err != nil {
		return 0, err
	}
	if err := n.store.advance(cur.repo, cur.head, c); err != nil {
		return 0, err
	}
	n.behind = false
	return next.version, nil
}

// edit is changePolicy for a provider's rules, which may not make two providers'
// credentials meet.
func (n *Native) edit(ctx context.Context, w Sandbox, kind, message string, change func(map[string]policy.Rule) (map[string]policy.Rule, error)) (PolicyChange, error) {
	note := noteOf(ctx, message)
	note.Kind = cmp.Or(kind, note.Kind)
	v, err := n.changePolicy(ctx, w, note, func(cur *storedPolicy) (map[string]policy.Rule, error) {
		rules, err := change(cloneRules(cur.rules))
		if err != nil {
			return nil, err
		}
		return rules, ambiguityError(newAmbiguities(cur.rules, rules))
	})
	return PolicyChange{Kind: cmp.Or(kind, "edit"), Version: v, At: time.Now().Unix()}, err
}

func (n *Native) applyOps(ctx context.Context, w Sandbox, ops []policy.MergeOperation) (PolicyChange, error) {
	note := noteOf(ctx, opsMessage(ops))
	if detail := opsMessage(ops); detail != note.Message {
		note.Message += "\n\n" + detail
	}
	v, err := n.changePolicy(ctx, w, note, func(cur *storedPolicy) (map[string]policy.Rule, error) { return simulateMerge(cur.rules, ops) })
	return PolicyChange{Kind: "edit", Rule: opsRule(ops), Version: v, At: time.Now().Unix()}, err
}

func (n *Native) ApplyPolicyChange(ctx context.Context, w Sandbox, ops []policy.MergeOperation) (uint32, error) {
	c, err := n.applyOps(ctx, w, ops)
	return c.Version, err
}

func (n *Native) ApplyPolicyOps(ctx context.Context, w Sandbox, ops []policy.MergeOperation) error {
	_, err := n.applyOps(ctx, w, ops)
	return err
}

func (n *Native) EditPolicy(ctx context.Context, w Sandbox, edit PolicyEdit) (PolicyChange, error) {
	if edit.Op == "add" {
		edit.Binaries, edit.AnyBinary = []string{everyProgram}, false // netd knows no programs
	}
	change := PolicyChange{Kind: "edit", Host: edit.Host, At: time.Now().Unix()}
	var err error
	note := noteOf(ctx, "")
	change.Version, err = n.changeNoted(ctx, w, &note, func(cur *storedPolicy) (map[string]policy.Rule, error) {
		if edit.Op == "add" && edit.Rule == "" && len(edit.Ports) > 0 {
			edit.Rule = generatedRuleName(edit.Host, edit.Ports[0])
		}
		if r, ok := cur.rules[edit.Rule]; ok && edit.Op == "add" && !forEveryProgram(r) {
			edit.Rule = freeRuleName(cur.rules, edit.Rule) // its other endpoints stay closed
		}
		if r, ok := cur.rules[edit.Rule]; ok && edit.Op == "any-program" {
			change.Rule = edit.Rule
			note.Message = cmp.Or(note.Message, "Open rule "+edit.Rule+" to every program")
			out := maps.Clone(cur.rules)
			r.Binaries = []policy.Binary{{Path: everyProgram}}
			out[edit.Rule] = r
			return out, nil
		}
		ops, err := edit.operations(cur.rules, cur.rules)
		if err != nil {
			return nil, err
		}
		change.Rule = opsRule(ops)
		note.Message = cmp.Or(note.Message, opsMessage(ops))
		return simulateMerge(cur.rules, ops)
	})
	return change, err
}

func (n *Native) ReplacePolicyRules(ctx context.Context, w Sandbox, version uint32, rules map[string]policy.Rule) (PolicyChange, error) {
	v, err := n.changePolicy(ctx, w, noteOf(ctx, "Edit the policy as YAML"), func(cur *storedPolicy) (map[string]policy.Rule, error) {
		if cur.version != version {
			return nil, errPolicyStale(version, cur.version)
		}
		return rules, nil
	})
	return PolicyChange{Kind: "edit", Version: v, At: time.Now().Unix()}, err
}

func (n *Native) AddProviderRules(ctx context.Context, w Sandbox, provider string, rules map[string]policy.Rule) (PolicyChange, error) {
	return n.edit(ctx, w, "provider", "Attach provider "+provider, func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		if _, bound := withoutProvider(cur, provider); bound {
			return nil, errNoChange
		}
		for _, k := range slices.Sorted(maps.Keys(rules)) {
			r := cloneRule(rules[k])
			r.Name = freeRuleName(cur, k)
			cur[r.Name] = r
		}
		return cur, nil
	})
}

func (n *Native) RemoveProvider(ctx context.Context, w Sandbox, provider string) (PolicyChange, error) {
	return n.edit(ctx, w, "provider", "Detach provider "+provider, func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		out, _ := withoutProvider(cur, provider)
		return out, nil
	})
}

func (n *Native) SetProviderEndpoints(ctx context.Context, w Sandbox, provider string, want map[string]policy.Rule) (PolicyChange, error) {
	return n.edit(ctx, w, "provider", "Change the tools provider "+provider+" allows", func(cur map[string]policy.Rule) (map[string]policy.Rule, error) {
		out, _ := withProviderEndpoints(cur, provider, want)
		return out, nil
	})
}

func (n *Native) SetBinding(ctx context.Context, w Sandbox, b PolicyBinding) (PolicyChange, error) {
	return n.edit(ctx, w, "binding", bindingMessage(b), func(cur map[string]policy.Rule) (map[string]policy.Rule, error) { return setBinding(cur, b) })
}

func (n *Native) RevertPolicyCommit(ctx context.Context, w Sandbox, sha string) (uint32, error) {
	before, after, note, err := revertOf(n.store, w, sha)
	if err != nil {
		return 0, err
	}
	return n.changePolicy(ctx, w, note, func(cur *storedPolicy) (map[string]policy.Rule, error) {
		return revertRules(cloneRules(cur.rules), before, after)
	})
}

func (n *Native) PolicyCommits(_ context.Context, w Sandbox, limit int) ([]PolicyCommit, error) {
	return policyCommits(n.store, w, limit)
}

func (n *Native) PolicyCommitDiff(_ context.Context, w Sandbox, sha string) (PolicyCommit, string, error) {
	return policyCommitDiff(n.store, w, sha)
}

// ForgetPolicyStore is called when the sandbox has left the configuration.
func (n *Native) ForgetPolicyStore(name string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n.behind = true
	return errors.Join(n.store.remove(name), n.rec.forget(name), n.send(ctx, nil, nil))
}

func (n *Native) PolicyStore(_ context.Context, w Sandbox) (PolicyStoreState, error) {
	p, err := n.stored(w.Name)
	if err != nil || p.version == 0 {
		return PolicyStoreState{State: "none"}, err
	}
	head, err := n.store.log(p.repo, 1)
	if err != nil {
		return PolicyStoreState{}, err
	}
	return PolicyStoreState{State: "synced", Head: &head[0], Version: p.version, Commit: p.head.String()}, nil
}

// ImportPolicy and OverwritePolicy settle a policy that differs elsewhere, which
// it cannot here: netd gets the stored one again.
func (n *Native) ImportPolicy(ctx context.Context, w Sandbox) (PolicyStoreState, error) {
	return n.PolicyStore(ctx, w)
}

func (n *Native) OverwritePolicy(ctx context.Context, w Sandbox) (uint32, error) {
	if err := n.Sync(ctx, true); err != nil {
		return 0, err
	}
	p, err := n.stored(w.Name)
	if err != nil {
		return 0, err
	}
	return p.version, nil
}

func (p *storedPolicy) status() *policy.Status {
	return &policy.Status{ActiveVersion: p.version, Revision: policy.Revision{Version: p.version, Status: policy.LoadStatusLoaded, CreatedAt: p.at, LoadedAt: p.at,
		Policy: &policy.SandboxPolicy{NetworkPolicies: p.rules}}}
}

func (n *Native) LatestPolicy(_ context.Context, w Sandbox) (*policy.Status, error) {
	p, err := n.stored(w.Name)
	if err != nil {
		return nil, err
	}
	return p.status(), nil
}

func (n *Native) PolicyRules(_ context.Context, w Sandbox) (map[string]policy.Rule, error) {
	p, err := n.stored(w.Name)
	if err != nil || p.version == 0 {
		return nil, err
	}
	return p.rules, nil
}

func (n *Native) PolicyLayers(ctx context.Context, w Sandbox) (base, effective map[string]policy.Rule, err error) {
	rules, err := n.PolicyRules(ctx, w)
	return rules, rules, err
}

func (n *Native) PolicyHistory(_ context.Context, w Sandbox) ([]PolicyRevision, error) {
	p, err := n.stored(w.Name)
	if err != nil || p.version == 0 {
		return []PolicyRevision{}, err
	}
	commits, err := n.store.log(p.repo, policyHistorySize)
	list := []PolicyRevision{}
	for i, c := range commits {
		r := PolicyRevision{Version: p.version - uint32(i), Status: "superseded", CreatedAt: c.Time, LoadedAt: c.Time}
		if i == 0 {
			r.Status, r.Active = "loaded", true
		}
		list = append(list, r)
	}
	return list, err
}

func (n *Native) PolicyAt(_ context.Context, w Sandbox, version uint32) (*CurrentPolicy, error) {
	p, err := n.stored(w.Name)
	if err != nil {
		return nil, err
	}
	if version == 0 || version > p.version {
		return nil, errCode("policy_commit_not_found", nil, "この変更は見つかりません")
	}
	commits, err := n.store.log(p.repo, int(p.version-version)+1)
	if err != nil {
		return nil, err
	}
	c := commits[len(commits)-1]
	b, _, err := n.store.content(p.repo, plumbing.NewHash(c.SHA))
	if err != nil {
		return nil, err
	}
	at := &storedPolicy{version: version, at: time.Unix(c.Time, 0)}
	if at.rules, err = decodeStoreRules(b); err != nil {
		return nil, err
	}
	st := at.status()
	st.ActiveVersion = p.version
	return policyView(st, at.rules), nil
}

// DroppedPart is a part of the policy that allows nothing, or, when Blocked,
// refuses all that it covers, because netd does not know it.
type DroppedPart struct {
	Rule    string `json:"rule"`
	Host    string `json:"host,omitempty"`
	Reason  string `json:"reason"`
	Blocked bool   `json:"blocked,omitempty"`
	// Programs: the rule is for some programs only; the edit "any-program"
	// makes it apply.
	Programs bool `json:"programs,omitempty"`
}

func forEveryProgram(r policy.Rule) bool {
	return slices.ContainsFunc(r.Binaries, func(b policy.Binary) bool { return b.Path == everyProgram || b.Path == "**" })
}

func droppedParts(rules map[string]policy.Rule) []DroppedPart {
	var out []DroppedPart
	_, dropped := policy.CompileSnapshot(rules, policy.SnapshotOptions{})
	for _, d := range dropped {
		p := DroppedPart{Rule: d.Rule, Reason: d.Reason, Blocked: d.Blocked}
		if r, ok := rules[d.Rule]; ok && d.Endpoint < len(r.Endpoints) {
			p.Host = r.Endpoints[d.Endpoint].Host
		}
		out = append(out, p)
	}
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		r := rules[name]
		if len(r.Endpoints) > 0 && !forEveryProgram(r) {
			out = append(out, DroppedPart{Rule: name, Reason: "a rule for some programs only is not supported", Programs: true})
		}
	}
	return out
}

// bindingMessage is the commit message of a changed binding.
func bindingMessage(b PolicyBinding) string {
	where := fmt.Sprintf("%s:%s%s of rule %s", b.Host, joinPorts(b.Ports), b.Path, b.Rule)
	if b.Provider == "" {
		return "Remove the credential from " + where
	}
	return "Attach provider " + b.Provider + "'s credential to " + where
}
