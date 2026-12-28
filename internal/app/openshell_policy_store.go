package app

import (
	"context"
	"errors"
	"fmt"
	"iwato/internal/policy"
	"maps"
	"slices"
	"strings"
	"time"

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

type refuseDriftKey struct{}

// refuseDrift makes the writes made with ctx refuse a drift (the policy
// screen's).
func refuseDrift(ctx context.Context) context.Context {
	return context.WithValue(ctx, refuseDriftKey{}, true)
}

// opsMessage describes merge operations for a commit message.
func opsMessage(ops []policy.MergeOperation) string {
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

// approvedRule is the rule an approval writes (ADR 0022): every program
// (program matching is no boundary), and per inspected endpoint with
// explicit methods and paths, one endpoint per distinct path with that
// path set, so that the rule reaches only what was approved. An endpoint
// of another inspected protocol (a websocket, approved as proposed) is
// enforced: audit, OpenShell's default, would let through every message,
// beyond the access the approve dialog shows. Its endpoints stay the
// advisor's, as OpenShell marks them.
func approvedRule(name string, in policy.Rule) policy.Rule {
	out := policy.Rule{Name: name, Binaries: []policy.Binary{{Path: "/**"}}}
	for _, e := range cloneRule(in).Endpoints {
		if p := strings.ToLower(e.Protocol); p != "rest" && slices.Contains(inspectedProtocols, p) && e.TLS != policy.TLSModeSkip {
			e.Enforcement = policy.EnforcementEnforce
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
func splitByPath(e policy.Endpoint) []policy.Endpoint {
	if e.Protocol != "rest" || e.Path != "" || e.Access != policy.AccessUnspecified || e.Enforcement != policy.EnforcementEnforce || len(e.Rules) == 0 {
		return []policy.Endpoint{e}
	}
	var paths []string
	for _, r := range e.Rules {
		if r.Allow == nil || r.Allow.Path == "" || r.Allow.Path == "**" || r.Allow.Path == "/**" {
			return []policy.Endpoint{e}
		}
		if !slices.Contains(paths, r.Allow.Path) {
			paths = append(paths, r.Allow.Path)
		}
	}
	var out []policy.Endpoint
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
func shadowedSource(e policy.Endpoint, rules map[string]policy.Rule) (src policy.Endpoint, ok bool) {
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
// An uninspected source let every request through, so the endpoint allows
// every method on its path. An MCP source gives another
// protocol's endpoint nothing: its rules name MCP methods, and its
// credential is for MCP.
func inheritShadowed(plan policy.Rule, rules map[string]policy.Rule, attach *bool) policy.Rule {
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
		case src.Protocol == "":
			e.Rules = appendUniqueAllow(e.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: "*", Path: e.Path}})
		default:
			for _, m := range accessMethods[accessNames[src.Access]] {
				e.Rules = appendUniqueAllow(e.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: m, Path: e.Path}})
			}
			for _, r := range src.Rules {
				if r.Allow != nil && pathPatternsOverlap(r.Allow.Path, e.Path) {
					e.Rules = appendUniqueAllow(e.Rules, r)
				}
			}
		}
		for _, d := range src.DenyRules {
			if pathPatternsOverlap(d.Path, e.Path) && !slices.ContainsFunc(e.DenyRules, func(x policy.L7DenyRule) bool { return x.Method == d.Method && x.Path == d.Path }) {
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
func wholePathEndpoint(e policy.Endpoint, rules map[string]policy.Rule) bool {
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
func equalBinding(e policy.Endpoint, rules map[string]policy.Rule) *types.NetworkCredentialBinding {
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
func approvalAttach(plan policy.Rule, rules map[string]policy.Rule) []ApprovalAttach {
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
func bindingRequired(plan policy.Rule, rules map[string]policy.Rule) error {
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
func freeRuleName(rules map[string]policy.Rule, name string) string {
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

func policyCommits(store *policyStore, w Sandbox, limit int) ([]PolicyCommit, error) {
	repo, err := store.open(w.Name, false)
	if err != nil || repo == nil {
		return []PolicyCommit{}, err
	}
	return store.log(repo, limit)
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

// revertOf is a commit's rules before and after it, and the note of its undoing.
func revertOf(store *policyStore, w Sandbox, sha string) (before, after map[string]policy.Rule, note PolicyNote, err error) {
	repo, c, err := storeCommit(store, w, sha)
	if err != nil {
		return nil, nil, note, err
	}
	if len(c.ParentHashes) == 0 {
		return nil, nil, note, errCode("policy_revert_root", nil, "最初の版は取り消せません")
	}
	read := func(h plumbing.Hash) (map[string]policy.Rule, error) {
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
func revertRules(rules, before, after map[string]policy.Rule) (map[string]policy.Rule, error) {
	key := func(m map[string]policy.Rule, name string) string {
		r, ok := m[name]
		if !ok {
			return ""
		}
		return rulesKey(map[string]policy.Rule{name: r})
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
