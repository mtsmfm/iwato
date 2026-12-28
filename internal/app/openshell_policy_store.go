package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	v1 "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// Iwato is the source of truth for each sandbox's network policy (ADR
// 0022): every change Iwato makes is a commit in the sandbox's repository
// (policy_store.go) and is applied to OpenShell as a whole policy
// (UpdateConfig with policy), with the commit and the change's kind as the
// revision's provenance. The sections other than network_policies are sent
// as the latest revision has them (OpenShell refuses changing them on a
// live sandbox) and recorded in the commit too. The providers' rules
// (_provider_*) are no revision's: the gateway composes them on read, so a
// whole policy without them keeps them.
//
// OpenShell's policy is read to import it (a sandbox without a repository)
// and to see changes made outside Iwato (drift). The policy screen shows a
// drift for the owner to import or overwrite, and its writes are refused
// until then (refuseDrift); writes made elsewhere (attaching a provider, a
// recreate) import it as its own commit first, since the owner cannot act
// on it from there.

const (
	provenanceCommit = "iwato/commit"
	provenanceChange = "iwato/change"
)

// policyStoreOf is the store (in memory when none was set).
func (o *OpenShell) policyStoreOf() *policyStore {
	o.storeOnce.Do(func() {
		if o.store == nil {
			o.store = &policyStore{}
		}
	})
	return o.store
}

// PolicyNote says why a change is made: its kind (approve, edit, yaml,
// preset, undo, revert, import, overwrite, recreate) and its reason, the
// commit message.
type PolicyNote struct {
	Kind    string
	Message string
}

type policyNoteKey struct{}

// withPolicyNote gives the writes made with ctx their reason.
func withPolicyNote(ctx context.Context, kind, message string) context.Context {
	return context.WithValue(ctx, policyNoteKey{}, PolicyNote{Kind: kind, Message: message})
}

func noteOf(ctx context.Context, fallback string) PolicyNote {
	n, _ := ctx.Value(policyNoteKey{}).(PolicyNote)
	if n.Kind == "" {
		n.Kind = "edit"
	}
	if n.Message == "" {
		n.Message = fallback
	}
	return n
}

// PolicyStoreState compares the repository with OpenShell: "synced", "none"
// (no repository yet), or "drift" (OpenShell's latest revision was made
// outside Iwato and differs).
type PolicyStoreState struct {
	State   string        `json:"state"`
	Head    *PolicyCommit `json:"head,omitempty"`
	Version uint32        `json:"version"`
	// Commit is the latest revision's provenance (empty: not Iwato's).
	Commit string `json:"commit,omitempty"`
	// Drift is what a drift is made of (driftOf).
	Drift *PolicyDrift `json:"drift,omitempty"`
}

// PolicyDrift is what a drift is made of: the rules only OpenShell's
// latest revision has (Import keeps them, Overwrite removes them), those
// only the head has (Import removes them, Overwrite puts them back), those
// both have with different contents, and OpenShell's revisions since
// Iwato's last one (back to the one with the head's rules), newest first,
// which tell who changed what and when.
type PolicyDrift struct {
	OpenShellOnly []string        `json:"openshellOnly"`
	IwatoOnly     []string        `json:"iwatoOnly"`
	Changed       []string        `json:"changed"`
	Revisions     []DriftRevision `json:"revisions"`
}

// DriftRevision is one of OpenShell's revisions: when it was made, the
// commit and kind of change of Iwato's that made it (none: not Iwato's),
// whether its rules are the head's (Base: Iwato made or imported it), and
// the rules it added, removed and changed from the one before it (Unknown:
// that one is missing or could not be read).
type DriftRevision struct {
	Version uint32    `json:"version"`
	At      time.Time `json:"at"`
	Commit  string    `json:"commit,omitempty"`
	Change  string    `json:"change,omitempty"`
	Base    bool      `json:"base,omitempty"`
	Unknown bool      `json:"unknown,omitempty"`
	Added   []string  `json:"added"`
	Removed []string  `json:"removed"`
	Changed []string  `json:"changed"`
}

// policyDriftRevisions is how many of OpenShell's revisions a drift lists
// at most.
const policyDriftRevisions = 10

type driftEntry struct {
	version uint32
	head    plumbing.Hash
	drift   *PolicyDrift
}

// ruleChanges are the names of the rules only to has, only from has, and
// both have with different contents.
func ruleChanges(from, to map[string]v1.NetworkPolicyRule) (added, removed, changed []string) {
	added, removed, changed = []string{}, []string{}, []string{}
	key := func(name string, r v1.NetworkPolicyRule) string {
		return rulesKey(map[string]v1.NetworkPolicyRule{name: r})
	}
	for _, name := range slices.Sorted(maps.Keys(to)) {
		if r, ok := from[name]; !ok {
			added = append(added, name)
		} else if key(name, r) != key(name, to[name]) {
			changed = append(changed, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(from)) {
		if _, ok := to[name]; !ok {
			removed = append(removed, name)
		}
	}
	return added, removed, changed
}

// driftOf works out what the drift between the head and OpenShell's
// latest revision is made of, once for each pair of the two (the policy
// screen reads the state while the drift stays) unless a revision could
// not be read, and logs it then.
func (o *OpenShell) driftOf(ctx context.Context, w Sandbox, sync *storeSync) *PolicyDrift {
	version := sync.latest.Revision.Version
	o.driftMu.Lock()
	e, ok := o.drifts[w.Name]
	o.driftMu.Unlock()
	if ok && e.version == version && e.head == sync.head {
		return e.drift
	}
	d := &PolicyDrift{Revisions: []DriftRevision{}}
	d.OpenShellOnly, d.IwatoOnly, d.Changed = ruleChanges(sync.rules, revisionRulesOf(sync.latest))
	head, complete := rulesKey(sync.rules), true
	for cur := sync.latest; cur != nil && len(d.Revisions) < policyDriftRevisions; {
		rev := cur.Revision
		r := DriftRevision{Version: rev.Version, At: rev.CreatedAt, Commit: rev.Provenance[provenanceCommit], Change: rev.Provenance[provenanceChange],
			Base: rulesKey(revisionRulesOf(cur)) == head, Added: []string{}, Removed: []string{}, Changed: []string{}}
		var prev *v1.PolicyStatusResult
		if rev.Version > 1 {
			var err error
			if prev, err = o.latestPolicy(ctx, w, v1.WithVersion(rev.Version-1)); err != nil {
				prev, complete = nil, false
			}
		}
		if prev != nil {
			r.Added, r.Removed, r.Changed = ruleChanges(revisionRulesOf(prev), revisionRulesOf(cur))
		} else {
			r.Unknown = true
		}
		d.Revisions = append(d.Revisions, r)
		if r.Commit != "" || r.Base {
			break
		}
		cur = prev
	}
	var revs []string
	for _, r := range d.Revisions {
		who := "not Iwato's"
		if r.Commit != "" {
			who = "Iwato's " + shortSHA(r.Commit) + " " + r.Change
		}
		if r.Base {
			who += ", the head's rules"
		}
		what := fmt.Sprintf("added %v, removed %v, changed %v", r.Added, r.Removed, r.Changed)
		if r.Unknown {
			what = "not compared with the one before"
		}
		revs = append(revs, fmt.Sprintf("%d at %s %s (%s)", r.Version, r.At.UTC().Format(time.RFC3339), who, what))
	}
	log.Printf("sandbox %s: policy drift: OpenShell version %d differs from Iwato's %s: only in OpenShell %v, only in Iwato %v, changed %v; revisions, newest first: %s",
		w.Name, version, shortSHA(sync.head.String()), d.OpenShellOnly, d.IwatoOnly, d.Changed, strings.Join(revs, "; "))
	if !complete {
		return d
	}
	o.driftMu.Lock()
	if o.drifts == nil {
		o.drifts = map[string]driftEntry{}
	}
	o.drifts[w.Name] = driftEntry{version: version, head: sync.head, drift: d}
	o.driftMu.Unlock()
	return d
}

// shortSHA is a commit's first 7 digits.
func shortSHA(sha string) string {
	return sha[:min(7, len(sha))]
}

// storeSync is the repository after syncing: its head and rules, and the
// latest revision they match.
type storeSync struct {
	repo   *git.Repository
	head   plumbing.Hash
	rules  map[string]v1.NetworkPolicyRule
	latest *v1.PolicyStatusResult
}

// policyCompare reads OpenShell's latest revision (once per change: the
// change holds the sandbox's policy lock) and compares it with the
// repository. A commit OpenShell took but the branch missed (Iwato stopped
// between the two, or a write is between the two now) counts as the head;
// only a writer (holding the policy lock) moves the branch to it.
func (o *OpenShell) policyCompare(ctx context.Context, w Sandbox, writer bool) (*storeSync, PolicyStoreState, error) {
	latest, err := o.latestPolicy(ctx, w)
	if err != nil {
		return nil, PolicyStoreState{}, err
	}
	st := PolicyStoreState{Version: latest.Revision.Version, Commit: latest.Revision.Provenance[provenanceCommit]}
	store := o.policyStoreOf()
	repo, err := store.open(w.Name, false)
	if err != nil {
		return nil, st, err
	}
	sync := &storeSync{repo: repo, latest: latest}
	if repo == nil {
		st.State = "none"
		return sync, st, nil
	}
	if sync.head, err = store.head(repo); err != nil {
		return nil, st, err
	}
	if sync.head.IsZero() {
		st.State = "none"
		return sync, st, nil
	}
	if st.Commit != "" && st.Commit != sync.head.String() {
		if c, err := repo.CommitObject(plumbing.NewHash(st.Commit)); err == nil && len(c.ParentHashes) == 1 && c.ParentHashes[0] == sync.head {
			if writer {
				if err := store.advance(repo, sync.head, c.Hash); err != nil {
					return nil, st, err
				}
			}
			sync.head = c.Hash
		}
	}
	b, commit, err := store.content(repo, sync.head)
	if err != nil {
		return nil, st, err
	}
	if sync.rules, err = decodeStoreRules(b); err != nil {
		return nil, st, err
	}
	view := policyCommitView(commit)
	st.Head = &view
	st.State = "drift"
	if st.Commit == sync.head.String() || o.sameSince(ctx, w, latest, sync) {
		st.State = "synced"
	}
	return sync, st, nil
}

// policyLookBack is how many revisions before the latest the drift check
// reads for the last one Iwato made.
const policyLookBack = 5

// sameSince says whether the network rules are unchanged since Iwato's
// last revision: revisions made since (the supervisor adding filesystem
// paths, an approval that changed nothing) do not count. Without such a
// revision nearby, the rules are compared with the head's.
func (o *OpenShell) sameSince(ctx context.Context, w Sandbox, latest *v1.PolicyStatusResult, sync *storeSync) bool {
	key := rulesKey(revisionRulesOf(latest))
	for v := latest.Revision.Version; v > 1 && latest.Revision.Version-v < policyLookBack; v-- {
		rev, err := o.latestPolicy(ctx, w, v1.WithVersion(v-1))
		if err != nil {
			break
		}
		if rev.Revision.Provenance[provenanceCommit] == sync.head.String() {
			return rulesKey(revisionRulesOf(rev)) == key
		}
	}
	return rulesKey(sync.rules) == key
}

func revisionRulesOf(st *v1.PolicyStatusResult) map[string]v1.NetworkPolicyRule {
	if st == nil || st.Revision.Policy == nil {
		return map[string]v1.NetworkPolicyRule{}
	}
	out := map[string]v1.NetworkPolicyRule{}
	for k, r := range st.Revision.Policy.NetworkPolicies {
		if !isProviderRule(k) {
			out[k] = r
		}
	}
	return out
}

type refuseDriftKey struct{}

// refuseDrift makes the writes made with ctx refuse a drift (the policy
// screen's).
func refuseDrift(ctx context.Context) context.Context {
	return context.WithValue(ctx, refuseDriftKey{}, true)
}

// syncStore makes the repository match OpenShell before a write: a
// sandbox without one gets OpenShell's policy as its first commit, and a
// drift is imported as a commit or refused (refuseDrift).
func (o *OpenShell) syncStore(ctx context.Context, w Sandbox) (*storeSync, error) {
	sync, st, err := o.policyCompare(ctx, w, true)
	if err != nil {
		return nil, err
	}
	switch st.State {
	case "none":
		message := fmt.Sprintf("Import the policy from OpenShell (version %d)", st.Version)
		if len(w.Presets) > 0 {
			var ids []string
			for _, r := range w.Presets {
				ids = append(ids, r.ID)
			}
			message = fmt.Sprintf("Start from the presets %s (OpenShell version %d)", strings.Join(ids, ", "), st.Version)
		}
		return o.importPolicy(ctx, w, sync, message)
	case "drift":
		if ctx.Value(refuseDriftKey{}) != nil {
			return nil, errCode("policy_drift", nil, "Iwato の外でポリシーが変更されました。取り込むか Iwato の版で上書きしてから、もう一度試してください")
		}
		// Logged: the change that imports it removes what only Iwato had.
		if d := o.driftOf(ctx, w, sync); len(d.IwatoOnly) > 0 {
			log.Printf("sandbox %s: importing OpenShell version %d before a change removes rules %v", w.Name, st.Version, d.IwatoOnly)
		}
		return o.importPolicy(ctx, w, sync, fmt.Sprintf("Import changes made outside Iwato (OpenShell version %d)", st.Version))
	}
	return sync, nil
}

// importPolicy commits OpenShell's latest revision as it is (nothing is
// applied).
func (o *OpenShell) importPolicy(ctx context.Context, w Sandbox, sync *storeSync, message string) (*storeSync, error) {
	store := o.policyStoreOf()
	repo, err := store.open(w.Name, true)
	if err != nil {
		return nil, err
	}
	p := v1.SandboxPolicy{}
	if sync.latest.Revision.Policy != nil {
		p = *sync.latest.Revision.Policy
	}
	p.NetworkPolicies = revisionRulesOf(sync.latest)
	content, err := encodeStorePolicy(&p)
	if err != nil {
		return nil, err
	}
	c, err := store.write(repo, content, sync.head, commitMessage("import", message))
	if err != nil {
		return nil, err
	}
	if err := store.advance(repo, sync.head, c); err != nil {
		return nil, err
	}
	return &storeSync{repo: repo, head: c, rules: p.NetworkPolicies, latest: sync.latest}, nil
}

// The sandbox object's version moves with each of Iwato's revisions (their
// annotations go onto it), with providers attached or detached, and with
// the sandbox's own status while it starts (a recreate's rules go in then):
// a conflict is retried while OpenShell's latest revision is still the one
// the change was made on, and given up once another revision appeared.
const policyConflictTries = 8

var policyConflictWait = 250 * time.Millisecond

func retryConflict(ctx context.Context, attempt func() error, unchanged func() bool) error {
	err := attempt()
	for try := 1; err != nil && v1.IsConflict(err) && try < policyConflictTries; try++ {
		if !unchanged() {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(try) * policyConflictWait):
		}
		err = attempt()
	}
	return err
}

// policyUnchanged: OpenShell's latest revision is still sync's.
func (o *OpenShell) policyUnchanged(ctx context.Context, w Sandbox, sync *storeSync) bool {
	forgetPolicy(ctx, w.Name)
	latest, err := o.latestPolicy(ctx, w)
	if err != nil {
		return false
	}
	var was uint32
	if sync.latest != nil {
		was = sync.latest.Revision.Version
	}
	return latest.Revision.Version == was
}

// errPolicyConflict: OpenShell's sandbox changed while Iwato applied.
func errPolicyConflict(err error) error {
	return errCode("policy_conflict", map[string]any{"detail": safeCLIError(err)}, "適用中にサンドボックスが変わりました。もう一度試してください: "+safeCLIError(err))
}

// commitPolicy applies rules as the sandbox's whole network policy and,
// once OpenShell took it, moves the repository's branch to the commit
// that holds it. It answers OpenShell's new version.
func (o *OpenShell) commitPolicy(ctx context.Context, w Sandbox, sync *storeSync, rules map[string]v1.NetworkPolicyRule, note PolicyNote) (uint32, error) {
	p := v1.SandboxPolicy{}
	if sync.latest.Revision.Policy != nil {
		p = *sync.latest.Revision.Policy
	}
	p.NetworkPolicies = map[string]v1.NetworkPolicyRule{}
	for k, r := range rules {
		if !isProviderRule(k) {
			p.NetworkPolicies[k] = r
		}
	}
	store := o.policyStoreOf()
	content, err := encodeStorePolicy(&p)
	if err != nil {
		return 0, err
	}
	c, err := store.write(sync.repo, content, sync.head, commitMessage(note.Kind, note.Message))
	if err != nil {
		return 0, err
	}
	update := &v1.ConfigUpdate{Name: w.Name, Policy: &p, Annotations: map[string]string{provenanceCommit: c.String(), provenanceChange: note.Kind}}
	defer forgetPolicy(ctx, w.Name)
	var res *v1.ConfigUpdateResult
	if o.updateConfig != nil {
		res, err = o.updateConfig(ctx, update)
	} else {
		sdk, _, cerr := o.clients(ctx)
		if cerr != nil {
			return 0, cerr
		}
		err = retryConflict(ctx, func() error {
			sb, gerr := sdk.Sandboxes().Get(ctx, openshellWorkspace, w.Name)
			if gerr != nil {
				return gerr
			}
			update.ExpectedResourceVersion = sb.ResourceVersion
			res, err = sdk.Config().Update(ctx, openshellWorkspace, update)
			return err
		}, func() bool { return o.policyUnchanged(ctx, w, sync) })
		if err != nil {
			if v1.IsConflict(err) {
				return 0, errPolicyConflict(err)
			}
			err = fmt.Errorf("ポリシーを変えられませんでした: %w", err)
		}
	}
	if err != nil {
		return 0, err
	}
	if err := store.advance(sync.repo, sync.head, c); err != nil {
		return 0, err
	}
	sync.head, sync.rules = c, p.NetworkPolicies
	if res == nil {
		return 0, nil
	}
	return res.Version, nil
}

// changePolicy syncs the repository, changes its rules and applies them.
func (o *OpenShell) changePolicy(ctx context.Context, w Sandbox, note PolicyNote, change func(map[string]v1.NetworkPolicyRule) (map[string]v1.NetworkPolicyRule, error)) (uint32, error) {
	sync, err := o.syncStore(ctx, w)
	if err != nil {
		return 0, err
	}
	rules, err := change(cloneRules(sync.rules))
	if err != nil {
		return 0, err
	}
	return o.commitPolicy(ctx, w, sync, rules, note)
}

// opsMessage describes merge operations for a commit message.
func opsMessage(ops []v1.PolicyMergeOperation) string {
	var lines []string
	for _, op := range ops {
		switch {
		case op.AddRule != nil:
			var hosts []string
			for _, e := range op.AddRule.Rule.Endpoints {
				hosts = append(hosts, endpointLabel(e.Host, endpointPorts(e)))
			}
			lines = append(lines, fmt.Sprintf("Add rule %s (%s)", op.AddRule.RuleName, strings.Join(hosts, ", ")))
		case op.RemoveRule != nil:
			lines = append(lines, "Remove rule "+op.RemoveRule.RuleName)
		case op.RemoveBinary != nil:
			lines = append(lines, fmt.Sprintf("Remove %s from rule %s", op.RemoveBinary.BinaryPath, op.RemoveBinary.RuleName))
		case op.RemoveEndpoint != nil:
			lines = append(lines, fmt.Sprintf("Remove %s:%d from rule %s", op.RemoveEndpoint.Host, op.RemoveEndpoint.Port, op.RemoveEndpoint.RuleName))
		case op.AddAllowRules != nil:
			lines = append(lines, fmt.Sprintf("Allow requests on %s in rule %s", op.AddAllowRules.Target.Host, op.AddAllowRules.Target.RuleName))
		}
	}
	return strings.Join(lines, "\n")
}

// applyOps makes merge operations the way `openshell policy update` does
// (simulateMerge), on the repository's rules, and applies the result as a
// whole: OpenShell's merge would leave the repository behind.
func (o *OpenShell) applyOps(ctx context.Context, w Sandbox, ops []v1.PolicyMergeOperation) (*v1.ConfigUpdateResult, error) {
	note := noteOf(ctx, opsMessage(ops))
	if detail := opsMessage(ops); detail != note.Message {
		note.Message += "\n\n" + detail
	}
	version, err := o.changePolicy(ctx, w, note, func(rules map[string]v1.NetworkPolicyRule) (map[string]v1.NetworkPolicyRule, error) {
		return simulateMerge(rules, ops)
	})
	if err != nil {
		return nil, err
	}
	return &v1.ConfigUpdateResult{Version: version}, nil
}

// reassert applies the repository's policy again when OpenShell's latest
// revision is no longer it (an operation on a proposal merged into it).
func (o *OpenShell) reassert(ctx context.Context, w Sandbox, kind string) (uint32, error) {
	forgetPolicy(ctx, w.Name)
	sync, st, err := o.policyCompare(ctx, w, true)
	if err != nil || st.State != "drift" {
		return st.Version, err
	}
	return o.commitPolicy(ctx, w, sync, sync.rules, PolicyNote{Kind: kind, Message: "Put back the policy after OpenShell changed it"})
}

// approvedRule is the rule an approval writes (ADR 0022): every program
// (program matching is no boundary), and per inspected endpoint with
// explicit methods and paths, one endpoint per distinct path with that
// path set, so that the rule reaches only what was approved. An endpoint
// of another inspected protocol (a websocket, approved as proposed) is
// enforced: audit, OpenShell's default, would let through every message,
// beyond the access the approve dialog shows. Its endpoints stay the
// advisor's, as OpenShell marks them.
func approvedRule(name string, in v1.NetworkPolicyRule) v1.NetworkPolicyRule {
	out := v1.NetworkPolicyRule{Name: name, Binaries: []v1.PolicyNetworkBinary{{Path: "/**"}}}
	for _, e := range cloneRule(in).Endpoints {
		if p := strings.ToLower(e.Protocol); p != "rest" && slices.Contains(inspectedProtocols, p) && e.TLS != v1.NetworkTLSModeSkip {
			e.Enforcement = v1.NetworkEnforcementModeEnforce
		}
		out.Endpoints = append(out.Endpoints, splitByPath(e)...)
	}
	for i := range out.Endpoints {
		out.Endpoints[i].AdvisorProposed = true
	}
	return out
}

// splitByPath makes an endpoint with REST allow rules one endpoint per
// distinct path. Each also keeps the rules of paths no more specific that
// can match requests on its own: OpenShell routes a request to the most specific endpoint only, so
// GET /api/** must be on /api/upload's endpoint too. An endpoint with a
// path already, an access preset, audit, or a rule for any path stays as it
// is.
func splitByPath(e v1.PolicyNetworkEndpoint) []v1.PolicyNetworkEndpoint {
	if e.Protocol != "rest" || e.Path != "" || e.Access != v1.NetworkAccessPresetUnspecified || e.Enforcement != v1.NetworkEnforcementModeEnforce || len(e.Rules) == 0 {
		return []v1.PolicyNetworkEndpoint{e}
	}
	var paths []string
	for _, r := range e.Rules {
		if r.Allow == nil || r.Allow.Path == "" || r.Allow.Path == "**" || r.Allow.Path == "/**" {
			return []v1.PolicyNetworkEndpoint{e}
		}
		if !slices.Contains(paths, r.Allow.Path) {
			paths = append(paths, r.Allow.Path)
		}
	}
	var out []v1.PolicyNetworkEndpoint
	for _, p := range paths {
		x := e
		x.Path = p
		x.Rules = nil
		for _, r := range e.Rules {
			if r.Allow.Path == p || pathSpecificity(r.Allow.Path) <= pathSpecificity(p) && pathPatternsOverlap(r.Allow.Path, p) {
				x.Rules = append(x.Rules, r)
			}
		}
		x.DenyRules = slices.Clone(e.DenyRules)
		x.AllowedIPs = slices.Clone(e.AllowedIPs)
		x.Ports = slices.Clone(e.Ports)
		out = append(out, x)
	}
	return out
}

// shadowedSource is the endpoint a path-specific endpoint e takes requests
// from at runtime: of the other endpoints on its host and a shared port
// whose path can match the same requests with a lower specificity, the most
// specific (OpenShell routes a request to the most specific matching
// endpoint). ok is false when there is none.
func shadowedSource(e v1.PolicyNetworkEndpoint, rules map[string]v1.NetworkPolicyRule) (src v1.PolicyNetworkEndpoint, ok bool) {
	best := -1
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		for _, x := range rules[name].Endpoints {
			spec := pathSpecificity(x.Path)
			if !strings.EqualFold(x.Host, e.Host) || len(sharedPorts(effectivePorts(x), effectivePorts(e))) == 0 ||
				spec >= pathSpecificity(e.Path) || !pathPatternsOverlap(x.Path, e.Path) || spec <= best {
				continue
			}
			src, best, ok = x, spec, true
		}
	}
	return src, ok
}

// inheritShadowed keeps what an approval's path-specific endpoints would
// take away: each gets the allow and deny rules of the endpoint it shadows
// (shadowedSource) that can match requests on its path, and that
// endpoint's credential binding as the default (attach false drops it),
// or the binding of a bound endpoint as specific as it (equalBinding).
// An uninspected or audited source let every request through, so the
// endpoint allows every method on its path. An MCP source gives another
// protocol's endpoint nothing: its rules name MCP methods, and its
// credential is for MCP.
func inheritShadowed(plan v1.NetworkPolicyRule, rules map[string]v1.NetworkPolicyRule, attach *bool) v1.NetworkPolicyRule {
	for i := range plan.Endpoints {
		e := &plan.Endpoints[i]
		if e.Path == "" && bindable(*e) && wholePathEndpoint(*e, rules) {
			// Without a path it would be shadowed by that endpoint.
			e.Path = "/**"
		}
		if e.Path == "" {
			continue
		}
		src, ok := shadowedSource(*e, rules)
		if !ok || strings.EqualFold(src.Protocol, "mcp") && !strings.EqualFold(e.Protocol, "mcp") {
			continue
		}
		switch {
		case src.Protocol == "" || src.Enforcement != v1.NetworkEnforcementModeEnforce:
			e.Rules = appendUniqueAllow(e.Rules, v1.L7Rule{Allow: &v1.L7Allow{Method: "*", Path: e.Path}})
		default:
			for _, m := range accessMethods[accessNames[src.Access]] {
				e.Rules = appendUniqueAllow(e.Rules, v1.L7Rule{Allow: &v1.L7Allow{Method: m, Path: e.Path}})
			}
			for _, r := range src.Rules {
				if r.Allow != nil && pathPatternsOverlap(r.Allow.Path, e.Path) {
					e.Rules = appendUniqueAllow(e.Rules, r)
				}
			}
		}
		for _, d := range src.DenyRules {
			if pathPatternsOverlap(d.Path, e.Path) && !slices.ContainsFunc(e.DenyRules, func(x v1.L7DenyRule) bool { return x.Method == d.Method && x.Path == d.Path }) {
				e.DenyRules = append(e.DenyRules, d)
			}
		}
		if src.CredentialBinding != nil && (attach == nil || *attach) {
			b := *src.CredentialBinding
			e.CredentialBinding = &b
		}
	}
	for i := range plan.Endpoints {
		e := &plan.Endpoints[i]
		if e.CredentialBinding != nil || attach != nil && !*attach {
			continue
		}
		if b := equalBinding(*e, rules); b != nil {
			e.CredentialBinding = b
		}
	}
	return plan
}

// wholePathEndpoint: an endpoint on e's host and port has the path /**
// (a provider's initial rules have it), which would take every request
// from e without a path.
func wholePathEndpoint(e v1.PolicyNetworkEndpoint, rules map[string]v1.NetworkPolicyRule) bool {
	for _, r := range rules {
		for _, x := range r.Endpoints {
			if x.Path == "/**" && strings.EqualFold(x.Host, e.Host) && len(sharedPorts(effectivePorts(x), effectivePorts(e))) > 0 {
				return true
			}
		}
	}
	return false
}

// equalBinding is the binding of a bound endpoint that overlaps e with the
// same path specificity: OpenShell refuses the two unless they bind the
// same provider, so e carries it by default too.
func equalBinding(e v1.PolicyNetworkEndpoint, rules map[string]v1.NetworkPolicyRule) *types.NetworkCredentialBinding {
	if !bindable(e) {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		for _, x := range rules[name].Endpoints {
			if x.CredentialBinding != nil && strings.EqualFold(x.Host, e.Host) && len(sharedPorts(effectivePorts(x), effectivePorts(e))) > 0 &&
				pathSpecificity(x.Path) == pathSpecificity(e.Path) && pathPatternsOverlap(x.Path, e.Path) {
				b := *x.CredentialBinding
				return &b
			}
		}
	}
	return nil
}

// ApprovalAttach is the credential an approved endpoint carries by
// default: the binding of the endpoint it shadows (inheritShadowed).
// Required: an endpoint as specific as it is bound (equalBinding), so it
// cannot go without the credential (bindingRequired).
type ApprovalAttach struct {
	Host     string   `json:"host"`
	Ports    []uint32 `json:"ports"`
	Path     string   `json:"path"`
	Provider string   `json:"provider"`
	Required bool     `json:"required,omitempty"`
}

// approvalAttach lists the endpoints of the approved rule that carry a
// credential by default.
func approvalAttach(plan v1.NetworkPolicyRule, rules map[string]v1.NetworkPolicyRule) []ApprovalAttach {
	var out []ApprovalAttach
	for _, e := range plan.Endpoints {
		if e.CredentialBinding != nil {
			provider := e.CredentialBinding.Provider
			e.CredentialBinding = nil
			out = append(out, ApprovalAttach{Host: e.Host, Ports: endpointPorts(e), Path: e.Path, Provider: provider, Required: equalBinding(e, rules) != nil})
		}
	}
	return out
}

// bindingRequired refuses an approved endpoint left without the credential
// of a bound endpoint as specific as it (equalBinding): OpenShell refuses
// the two unless they bind the same provider, and only a narrower path
// avoids it.
func bindingRequired(plan v1.NetworkPolicyRule, rules map[string]v1.NetworkPolicyRule) error {
	for _, e := range plan.Endpoints {
		if e.CredentialBinding != nil {
			continue
		}
		if b := equalBinding(e, rules); b != nil {
			return errCode("approval_credential_required", map[string]any{"host": e.Host, "path": e.Path, "provider": b.Provider},
				fmt.Sprintf("%s%s には %s の認証情報が付いた同じ範囲の宛先があるので、認証情報なしでは承認できません。付けないなら、もっと狭いパスに絞ってください", e.Host, e.Path, b.Provider))
		}
	}
	return nil
}

// freeRuleName is name, or name_N when the rules have it.
func freeRuleName(rules map[string]v1.NetworkPolicyRule, name string) string {
	out := name
	for i := 2; ; i++ {
		if !isOpenNetworkRule(out) {
			if _, ok := rules[out]; !ok {
				return out
			}
		}
		out = fmt.Sprintf("%s_%d", name, i)
	}
}

// ambiguityError is OpenShell's refusal of ambiguous endpoints, in its
// words (failGateway reads it).
func ambiguityError(list []EndpointAmbiguity) error {
	if len(list) == 0 {
		return nil
	}
	var lines []string
	for _, a := range list {
		lines = append(lines, a.String())
	}
	return errors.New("network endpoint ambiguity validation failed:\n" + strings.Join(lines, "\n"))
}

// withProviders is rules with the attached providers' rules, as the
// gateway composes them.
func (o *OpenShell) withProviders(ctx context.Context, w Sandbox, rules map[string]v1.NetworkPolicyRule) (map[string]v1.NetworkPolicyRule, error) {
	effective := map[string]v1.NetworkPolicyRule{}
	if cfg, err := o.effectivePolicy(ctx, w); err != nil {
		return nil, err
	} else if cfg.Policy != nil {
		effective = cfg.Policy.NetworkPolicies
	}
	return withProviderRules(rules, effective), nil
}

// checkWithProviders refuses rules that OpenShell would refuse with the
// attached providers' rules: endpoints that overlap with the same path
// specificity but differ in how requests are handled.
func (o *OpenShell) checkWithProviders(ctx context.Context, w Sandbox, before, after map[string]v1.NetworkPolicyRule) error {
	effective := map[string]v1.NetworkPolicyRule{}
	if cfg, err := o.effectivePolicy(ctx, w); err != nil {
		return err
	} else if cfg.Policy != nil {
		effective = cfg.Policy.NetworkPolicies
	}
	return ambiguityError(newAmbiguities(withProviderRules(before, effective), withProviderRules(after, effective)))
}

// PolicyStore says how the repository compares with OpenShell.
func (o *OpenShell) PolicyStore(ctx context.Context, w Sandbox) (PolicyStoreState, error) {
	sync, st, err := o.policyCompare(ctx, w, false)
	if err == nil && st.State == "drift" {
		st.Drift = o.driftOf(ctx, w, sync)
	}
	return st, err
}

// PolicyCommits lists the repository's history, newest first.
func (o *OpenShell) PolicyCommits(_ context.Context, w Sandbox, limit int) ([]PolicyCommit, error) {
	return policyCommits(o.policyStoreOf(), w, limit)
}

func policyCommits(store *policyStore, w Sandbox, limit int) ([]PolicyCommit, error) {
	repo, err := store.open(w.Name, false)
	if err != nil || repo == nil {
		return []PolicyCommit{}, err
	}
	return store.log(repo, limit)
}

// PolicyCommitDiff is one commit: its message and what it changed in
// policy.yaml (a unified diff).
func (o *OpenShell) PolicyCommitDiff(_ context.Context, w Sandbox, sha string) (PolicyCommit, string, error) {
	return policyCommitDiff(o.policyStoreOf(), w, sha)
}

func policyCommitDiff(store *policyStore, w Sandbox, sha string) (PolicyCommit, string, error) {
	repo, c, err := storeCommit(store, w, sha)
	if err != nil {
		return PolicyCommit{}, "", err
	}
	view := policyCommitView(c)
	if len(c.ParentHashes) == 0 {
		b, _, err := store.content(repo, c.Hash)
		if err != nil {
			return view, "", err
		}
		lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		return view, "--- /dev/null\n+++ b/" + policyFile + "\n+" + strings.Join(lines, "\n+") + "\n", nil
	}
	parent, err := repo.CommitObject(c.ParentHashes[0])
	if err != nil {
		return view, "", err
	}
	patch, err := parent.Patch(c)
	if err != nil {
		return view, "", err
	}
	return view, patch.String(), nil
}

// storeCommit finds a commit of the sandbox's repository by its hash.
func storeCommit(store *policyStore, w Sandbox, sha string) (*git.Repository, *object.Commit, error) {
	if !commitPattern.MatchString(sha) {
		return nil, nil, errCode("policy_commit_not_found", nil, "この変更は見つかりません")
	}
	repo, err := store.open(w.Name, false)
	if err != nil {
		return nil, nil, err
	}
	if repo == nil {
		return nil, nil, errCode("policy_commit_not_found", nil, "この変更は見つかりません")
	}
	c, err := repo.CommitObject(plumbing.NewHash(sha))
	if err != nil {
		return nil, nil, errCode("policy_commit_not_found", nil, "この変更は見つかりません")
	}
	return repo, c, nil
}

// RevertPolicyCommit undoes one commit as a new commit: the rules it
// changed go back to how they were before it, unless a later change
// changed them again. The first commit cannot be undone.
func (o *OpenShell) RevertPolicyCommit(ctx context.Context, w Sandbox, sha string) (uint32, error) {
	before, after, note, err := revertOf(o.policyStoreOf(), w, sha)
	if err != nil {
		return 0, err
	}
	return o.changePolicy(ctx, w, note, func(rules map[string]v1.NetworkPolicyRule) (map[string]v1.NetworkPolicyRule, error) {
		return revertRules(rules, before, after)
	})
}

// revertOf is a commit's rules before and after it, and the note of its undoing.
func revertOf(store *policyStore, w Sandbox, sha string) (before, after map[string]v1.NetworkPolicyRule, note PolicyNote, err error) {
	repo, c, err := storeCommit(store, w, sha)
	if err != nil {
		return nil, nil, note, err
	}
	if len(c.ParentHashes) == 0 {
		return nil, nil, note, errCode("policy_revert_root", nil, "最初の版は取り消せません")
	}
	read := func(h plumbing.Hash) (map[string]v1.NetworkPolicyRule, error) {
		b, _, err := store.content(repo, h)
		if err != nil {
			return nil, err
		}
		return decodeStoreRules(b)
	}
	if after, err = read(c.Hash); err != nil {
		return nil, nil, note, err
	}
	if before, err = read(c.ParentHashes[0]); err != nil {
		return nil, nil, note, err
	}
	view := policyCommitView(c)
	return before, after, PolicyNote{Kind: "revert", Message: fmt.Sprintf("Revert %q\n\nThis reverts commit %s.", view.Subject, c.Hash)}, nil
}

// revertRules puts the rules a commit changed (before → after) back in
// rules as they were before it. A rule changed again since is a conflict.
func revertRules(rules, before, after map[string]v1.NetworkPolicyRule) (map[string]v1.NetworkPolicyRule, error) {
	key := func(m map[string]v1.NetworkPolicyRule, name string) string {
		r, ok := m[name]
		if !ok {
			return ""
		}
		return rulesKey(map[string]v1.NetworkPolicyRule{name: r})
	}
	names := slices.Collect(maps.Keys(before))
	for k := range after {
		if _, ok := before[k]; !ok {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	var conflicts []string
	changed := false
	for _, name := range names {
		was, now := key(before, name), key(after, name)
		if was == now {
			continue
		}
		changed = true
		if key(rules, name) != now {
			conflicts = append(conflicts, name)
			continue
		}
		if r, ok := before[name]; ok {
			rules[name] = r
		} else {
			delete(rules, name)
		}
	}
	if len(conflicts) > 0 {
		return nil, errCode("policy_revert_conflict", map[string]any{"rules": conflicts}, "後の変更が同じ規則を変えているので、取り消せません: "+strings.Join(conflicts, "、"))
	}
	if !changed {
		return nil, errCode("policy_revert_empty", nil, "この変更は規則を変えていません")
	}
	return rules, nil
}

// ImportPolicy commits OpenShell's latest policy (a drift accepted).
func (o *OpenShell) ImportPolicy(ctx context.Context, w Sandbox) (PolicyStoreState, error) {
	sync, st, err := o.policyCompare(ctx, w, true)
	if err != nil {
		return st, err
	}
	if st.State != "synced" {
		if _, err := o.importPolicy(ctx, w, sync, fmt.Sprintf("Import changes made outside Iwato (OpenShell version %d)", st.Version)); err != nil {
			return st, err
		}
	}
	_, st, err = o.policyCompare(ctx, w, true)
	return st, err
}

// OverwritePolicy applies the repository's policy over a drift.
func (o *OpenShell) OverwritePolicy(ctx context.Context, w Sandbox) (uint32, error) {
	sync, st, err := o.policyCompare(ctx, w, true)
	if err != nil {
		return 0, err
	}
	if st.State == "none" {
		return 0, errCode("policy_store_missing", nil, "このサンドボックスのポリシーはまだ記録されていません")
	}
	return o.commitPolicy(ctx, w, sync, sync.rules, PolicyNote{Kind: "overwrite", Message: fmt.Sprintf("Overwrite changes made outside Iwato (OpenShell version %d)", st.Version)})
}

// ForgetPolicyStore deletes the sandbox's repository (it was deleted).
func (o *OpenShell) ForgetPolicyStore(name string) error {
	return o.policyStoreOf().remove(name)
}
