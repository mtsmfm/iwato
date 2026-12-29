//go:build uitest

package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"iwato/internal/native"
	"iwato/internal/netd"
	"iwato/internal/policy"
)

// Fake paths, as in the standard image.
const (
	fakeGitRemote = "/usr/lib/git-core/git-remote-http"
	fakeClaudeBin = "/sandbox/.local/share/claude/versions/2.1.293"
	fakeNode      = "/sandbox/.local/share/mise/installs/node/22.11.0/bin/node"
	fakeNodeGlob  = "/sandbox/.local/share/mise/installs/node/*/bin/node"
	fakeMise      = "/usr/local/lib/mise/mise"
	// fakeGHE is a GitHub Enterprise host (not the GitHub provider's).
	fakeGHE     = "github.example.com"
	fakeGHERule = "allow_github_example_com_443"
)

// fakeRules are a fake sandbox's first policy and its current one: rules from
// approved proposals and by hand, and none for an approved proposal whose rule was
// taken out.
func (d *Fake) fakeRules(name string) (first, second map[string]policy.Rule) {
	every := func(name string, endpoints ...policy.Endpoint) policy.Rule {
		return policy.Rule{Name: name, Binaries: policyBinaries(everyProgram), Endpoints: endpoints}
	}
	pypi := every("allow_pypi_org_443", l4Endpoint("pypi.org", 443), l4Endpoint("files.pythonhosted.org", 443))
	api := restEndpoint("api.example.com", 443, 8443)
	api.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/v1/**"}}, {Allow: &policy.L7Allow{Method: "POST", Path: "/v1/items"}}}
	api.DenyRules = []policy.L7DenyRule{{Method: "DELETE", Path: "/v1/**"}}
	mise := every("allow_mise_versions_jdx_dev_443", l4Endpoint("mise-versions.jdx.dev", 443))
	first = map[string]policy.Rule{pypi.Name: pypi, mise.Name: mise}
	second = cloneRules(first)
	delete(second, mise.Name)
	ghe := restEndpoint(fakeGHE, 443)
	ghe.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/"}}}
	npm := restEndpoint("registry.npmjs.org", 443)
	npm.Access = policy.AccessReadOnly
	pkg := restEndpoint("npm.pkg.github.com", 443)
	pkg.Access = policy.AccessReadOnly
	// A host on the tailnet: its CGNAT address is internal, so the endpoint lists it
	// in allowed_ips.
	ci := restEndpoint("ci.tailnet.example", 443)
	ci.Access = policy.AccessReadOnly
	ci.AllowedIPs = []string{"100.64.0.0/10"}
	// api.anthropic.com is not inspected, so attaching the Claude provider conflicts
	// (credential_conflicts.go).
	for _, r := range []policy.Rule{every(fakeGHERule, ghe), every("allow_registry_npmjs_org_443", npm, pkg), every("allow_api_example_com_443", api),
		every("allow_ci_tailnet_example_443", ci), every("allow_api_anthropic_com_443", l4Endpoint("api.anthropic.com", 443))} {
		second[r.Name] = r
	}
	if name == "dev" && d.seedPolicy != nil {
		second = cloneRules(d.seedPolicy)
	}
	return first, second
}

// fakeProposals are a fake sandbox's first ones: waiting, approved (their rules are
// in fakeRules) and rejected.
func (d *Fake) fakeProposals(name string) []netd.Proposal {
	now := time.Now()
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	day := 24 * 60
	rule := func(name string, binaries []string, endpoints ...policy.Endpoint) *policy.Rule {
		return &policy.Rule{Name: name, Binaries: policyBinaries(binaries...), Endpoints: endpoints}
	}
	git := restEndpoint("github.com", 443)
	git.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/mtsmfm/iwato.git/info/refs"}}, {Allow: &policy.L7Allow{Method: "POST", Path: "/mtsmfm/iwato.git/git-receive-pack"}}}
	downloads := restEndpoint("downloads.claude.ai", 443)
	downloads.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/claude-code-releases/2.1.294/manifest.json"}}, {Allow: &policy.L7Allow{Method: "GET", Path: "/claude-code-releases/2.1.294/linux-x64/claude"}}}
	gh := restEndpoint(fakeGHE, 443)
	gh.Enforcement = policy.EnforcementAudit
	gh.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/"}}}
	npm := restEndpoint("registry.npmjs.org", 443)
	npm.Access = policy.AccessReadOnly
	pr := restEndpoint("api.github.com", 443)
	pr.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "POST", Path: "/repos/octo-org/octo-repo/pulls"}}}
	mise := restEndpoint("api.github.com", 443)
	mise.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/"}}}
	c := func(id, status, name, intent string, at time.Time, r *policy.Rule) netd.Proposal {
		return netd.Proposal{ID: id, Status: status, Name: name, Intent: intent, CreatedAt: at, Rule: *r}
	}
	chunks := []netd.Proposal{
		// Waiting.
		c("fake-git", "pending", "allow_github_com_443", "iwato リポジトリにブランチを push する", ago(16), rule("allow_github_com_443", []string{fakeGitRemote}, git)),
		// A REST write under a repository, by the GitHub provider's gh.
		c("fake-pr", "pending", "allow_api_github_com_443", "octo-org/octo-repo に PR を作る", ago(14), rule("allow_api_github_com_443", []string{"/usr/bin/gh"}, pr)),
		c("fake-downloads", "pending", "allow_downloads_claude_ai_443", "downloads を使う", ago(174), rule("allow_downloads_claude_ai_443", []string{fakeClaudeBin}, downloads)),
		c("fake-datadog", "pending", "allow_http_intake_logs_us5_datadoghq_com_443", "datadog を使う", ago(302), rule("allow_http_intake_logs_us5_datadoghq_com_443", []string{fakeClaudeBin}, l4Endpoint("http-intake.logs.us5.datadoghq.com", 443))),
		// Audited, where the GitHub provider's rule enforces: approving it as
		// proposed is refused (endpoint_ambiguity.go).
		c("fake-mise-gh", "pending", "allow_api_github_com_443", "mise-gh を使う", ago(8), rule("allow_api_github_com_443", []string{fakeMise}, mise)),
		c("fake-uploads", "pending", "allow_uploads_github_com_443", "リリースにビルドしたファイルを上げる", ago(5), rule("allow_uploads_github_com_443", []string{"/usr/bin/gh"}, l4Endpoint("uploads.github.com", 443))),
		// Approved: two into one rule, one for a glob, and one
		// whose rule was taken out by hand.
		c("fake-gh", "approved", fakeGHERule, "PR の一覧と CI の結果を見る", ago(2*day+40), rule(fakeGHERule, []string{"/usr/bin/gh"}, gh)),
		c("fake-git-api", "approved", fakeGHERule, "git-api を使う", ago(day+90), rule(fakeGHERule, []string{"/usr/bin/git"}, gh)),
		c("fake-npm", "approved", "allow_registry_npmjs_org_443", "npm を使う", ago(150), rule("allow_registry_npmjs_org_443", []string{fakeNodeGlob}, npm)),
		c("fake-mise", "approved", "allow_mise_versions_jdx_dev_443", "mise を使う", ago(3*day), rule("allow_mise_versions_jdx_dev_443", []string{"/usr/local/bin/mise"}, l4Endpoint("mise-versions.jdx.dev", 443))),
		// Rejected.
		c("fake-curl", "rejected", "allow_mise_versions_jdx_dev_443", "curl を使う", ago(day), rule("allow_mise_versions_jdx_dev_443", []string{"/usr/bin/curl"}, l4Endpoint("mise-versions.jdx.dev", 443))),
		c("fake-gh-auto", "rejected", fakeGHERule, "gh-auto を使う", ago(2*day), rule(fakeGHERule, []string{"/usr/bin/gh"}, l4Endpoint(fakeGHE, 443))),
	}
	if name == "experiment" {
		// 100 rules over four endpoints: the approve dialog scrolls.
		var eps []policy.Endpoint
		for e := range 4 {
			ep := restEndpoint(fmt.Sprintf("api%d.many.example", e+1), 443)
			for i := range 25 {
				method := "GET"
				if i%5 == 4 {
					method = "POST"
				}
				ep.Rules = append(ep.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: method, Path: fmt.Sprintf("/v1/items/%d", e*25+i)}})
			}
			eps = append(eps, ep)
		}
		chunks = append(chunks, c("fake-many", "pending", "allow_many_example", "多数の API を呼ぶ", ago(4), rule("allow_many_example", []string{"/usr/bin/curl"}, eps...)))
		// Over the dialog's rule limit: not approvable as proposed.
		huge := restEndpoint("api.huge.example", 443)
		for i := range proposalLimits.Rules + 2 {
			huge.Rules = append(huge.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: "GET", Path: fmt.Sprintf("/v2/things/%d", i)}})
		}
		chunks = append(chunks, c("fake-huge", "pending", "allow_huge_example", "さらに多数の API を呼ぶ", ago(3), rule("allow_huge_example", []string{"/usr/bin/curl"}, huge)))
	}
	decided := map[string]time.Time{"fake-gh": ago(2*day + 30), "fake-git-api": ago(day + 60), "fake-npm": ago(60), "fake-mise": ago(3*day - 10), "fake-curl": ago(day - 30), "fake-gh-auto": ago(2 * day)}
	for i := range chunks {
		chunks[i].DecidedAt = decided[chunks[i].ID]
		if chunks[i].Status == "rejected" {
			chunks[i].Reason = "the owner rejected this rule in Iwato"
		}
	}
	if d.demo {
		chunks = slices.DeleteFunc(chunks, func(c netd.Proposal) bool { return c.Status == "pending" })
	}
	return chunks
}

// fakeBackNetd is iwato-netd and the containers for the fake's Native: it keeps the
// proposals and what was refused, and nothing is enforced.
type fakeBackNetd struct {
	nativeRuntime // what the fake does not have
	mu            sync.Mutex
	proposals     map[string][]netd.Proposal // by the sandbox's ID, as is refused
	blocked       map[string][]netd.Blocked
	grants        map[string]netd.GrantStatus
}

// Box: not running, so that Native runs nothing in it.
func (*fakeBackNetd) Box(context.Context, string) (native.BoxState, error) {
	return native.BoxState{ID: "fake"}, nil
}

func (f *fakeBackNetd) Ask(_ context.Context, q netd.Request) (netd.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := netd.Answer{KeepsGrants: true}
	now := time.Now().UTC().Truncate(time.Second)
	switch {
	case q.Grant != nil:
		f.grants[q.Grant.ID] = netd.GrantStatus{ExpiresAt: q.Grant.ExpiresAt}
	case q.Forget != "":
		delete(f.grants, q.Forget)
	case q.Refresh != "":
		f.grants[q.Refresh] = netd.GrantStatus{RefreshedAt: now, ExpiresAt: now.Add(time.Hour)}
	case q.Asked != "":
		a.Proposals, a.Blocked = slices.Clone(f.proposals[q.Asked]), slices.Clone(f.blocked[q.Asked])
	case q.Decide != nil:
		list := f.proposals[q.Decide.Sandbox]
		i := slices.IndexFunc(list, func(p netd.Proposal) bool { return p.ID == q.Decide.ID })
		if i < 0 {
			return a, errors.New("no such proposal")
		}
		p := &list[i]
		p.DecidedAt, p.Reason = now, q.Decide.Reason
		switch {
		case q.Decide.Undo:
			p.Status, p.DecidedAt = "pending", time.Time{}
		case q.Decide.Approve:
			p.Status, p.Name = "approved", cmp.Or(q.Decide.Name, p.Name)
		default:
			p.Status = "rejected"
		}
	}
	a.Grants = maps.Clone(f.grants)
	return a, nil
}

// keepNothing is as a new installation.
func (d *Fake) keepNothing() {
	d.seedMu.Lock()
	defer d.seedMu.Unlock()
	d.netd = &fakeBackNetd{proposals: map[string][]netd.Proposal{}, blocked: map[string][]netd.Blocked{}, grants: map[string]netd.GrantStatus{}}
	d.native = &Native{rt: d.netd, store: &policyStore{}, rec: &records{}, sandboxes: func() []Sandbox { return nil }}
	d.seeded = map[string]bool{}
}

// policies is the runtime that keeps the sandbox's policy, proposals and
// providers, with the fake's first ones for a sandbox it does not know.
func (d *Fake) policies(w Sandbox) *Native {
	d.seedMu.Lock()
	defer d.seedMu.Unlock()
	if d.seeded[w.Name] {
		return d.native
	}
	ctx := context.Background()
	id, err := d.native.rec.of(w.Name)
	if err != nil {
		panic(err)
	}
	list, _, err := d.native.ListProviders(ctx)
	if err != nil {
		panic(err)
	}
	first, second := d.fakeRules(w.Name)
	if second, err = withProviderInitialRules(second, list, w.Providers); err != nil {
		panic(err)
	}
	if w.OpenNetwork {
		second[openNetworkRuleName] = openNetworkRule()
	}
	for _, rules := range []map[string]policy.Rule{first, second} {
		if _, err := d.native.changePolicy(ctx, w, PolicyNote{Kind: "create", Message: "The sandbox's first policy"}, func(*storedPolicy) (map[string]policy.Rule, error) { return rules, nil }); err != nil {
			panic(err)
		}
	}
	if err := d.native.changeKept(ctx, func(k *kept) error {
		id := k.Sandboxes[w.Name]
		id.Attached = map[string]string{}
		for _, name := range w.Providers {
			if _, ok := k.Providers[name]; ok {
				id.Attached[name] = "fake-" + name
			}
		}
		k.Sandboxes[w.Name] = id
		return nil
	}); err != nil {
		panic(err)
	}
	d.netd.mu.Lock()
	defer d.netd.mu.Unlock()
	d.netd.proposals[id.ID], d.netd.blocked[id.ID] = d.fakeProposals(w.Name), fakeBlockedRequests()
	d.seeded[w.Name] = true
	return d.native
}

// fakeBlockedRequests are refused by rules of fakeRules, and by the GitHub
// provider's.
func fakeBlockedRequests() []netd.Blocked {
	var out []netd.Blocked
	for i, r := range []struct {
		method, host, path string
		count              int
		reason             string
	}{{"PUT", "api.example.com", "/v1/items/42", 2, "method_not_allowed"}, {"GET", "api.example.com", "/v2/status", 1, "path_not_permitted"}, {"DELETE", "api.example.com", "/v1/items/7", 1, "explicit_deny"},
		{"POST", "ci.tailnet.example", "/api/builds", 1, "method_not_allowed"}, {"POST", "api.github.com", "/repos/mtsmfm/iwato/releases", 1, "method_not_allowed"}} {
		at := time.Now().Add(-time.Duration(i+1) * time.Minute)
		out = append(out, netd.Blocked{Host: r.host, Port: 443, Method: r.method, Path: r.path, Count: r.count, First: at, Last: at, Reason: r.reason})
	}
	return out
}

var fakeHost = regexp.MustCompile(`^[a-z0-9.-]{1,100}$`)

func fakeRuleName(host string) string {
	return "allow_" + strings.NewReplacer(".", "_", "-", "_").Replace(host) + "_443"
}

// fakeRefine is fakePropose with a rule of its own: reads under /v1 (the
// fake terminal's refine HOST).
func (d *Fake) fakeRefine(sandbox, host string) string {
	if !fakeHost.MatchString(host) {
		return "refine: bad host"
	}
	e := restEndpoint(host, 443)
	e.Rules = []policy.L7Rule{{Allow: &policy.L7Allow{Method: "GET", Path: "/v1/**"}}}
	return d.fakeSubmit(sandbox, host, e)
}

// fakePropose adds an agent's pending proposal for HOST:443 (the fake
// terminal's propose HOST).
func (d *Fake) fakePropose(sandbox, host string) string {
	if !fakeHost.MatchString(host) {
		return "propose: bad host"
	}
	return d.fakeSubmit(sandbox, host, l4Endpoint(host, 443))
}

// fakeProposeWS adds an agent's pending proposal for a websocket endpoint,
// HOST:443/ws/** read-only, without enforcement (OpenShell's default,
// audit) as agents propose it (the fake terminal's proposews HOST).
func (d *Fake) fakeProposeWS(sandbox, host string) string {
	if !fakeHost.MatchString(host) {
		return "proposews: bad host"
	}
	return d.fakeSubmit(sandbox, host, policy.Endpoint{Host: host, Port: 443, Path: "/ws/**", Protocol: "websocket",
		Access: policy.AccessReadOnly})
}

func (d *Fake) fakeSubmit(sandbox, host string, e policy.Endpoint) string {
	name := fakeRuleName(host)
	d.refuse(sandbox, func(id string) {
		list := d.netd.proposals[id]
		d.netd.proposals[id] = append(list, netd.Proposal{ID: fmt.Sprintf("fake-propose-%d", len(list)), Status: "pending", Name: name, Intent: "propose " + host, CreatedAt: time.Now(),
			Rule: policy.Rule{Name: name, Binaries: policyBinaries("/usr/bin/curl"), Endpoints: []policy.Endpoint{e}}})
	})
	return "proposed " + name
}

// refuse changes what the fake netd has of the sandbox.
func (d *Fake) refuse(sandbox string, f func(id string)) {
	id, err := d.policies(Sandbox{Name: sandbox}).rec.of(sandbox)
	if err != nil {
		return
	}
	d.netd.mu.Lock()
	defer d.netd.mu.Unlock()
	f(id.ID)
}

// created says whether the fake sandbox exists in "OpenShell".
func (d *Fake) created(w Sandbox) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.started[w.Name] || d.stopped[w.Name]
}

func (d *Fake) Proposals(ctx context.Context, w Sandbox) (ProposalView, error) {
	// As OpenShell: a sandbox has a policy once it is made, running or not.
	if !d.created(w) {
		return ProposalView{Pending: []PendingProposal{}, Rejected: []RejectedProposal{}, Unlinked: []UnlinkedProposal{}}, errCode("sandbox_missing", nil, "サンドボックスがありません")
	}
	return d.policies(w).Proposals(ctx, w)
}

// fakeOldRule is for one program only, which the native runtime does not know
// (the fake terminal's oldrule).
const fakeOldRule = "old_downloads"

func (d *Fake) fakeOldRule(ctx context.Context, sandbox string) string {
	rule := policy.Rule{Name: fakeOldRule, Binaries: policyBinaries("/usr/bin/wget"), Endpoints: []policy.Endpoint{l4Endpoint("downloads.example.com", 443)}}
	if err := d.ApplyPolicyOps(ctx, Sandbox{Name: sandbox}, []policy.MergeOperation{{AddRule: &policy.AddRule{RuleName: rule.Name, Rule: rule}}}); err != nil {
		return "oldrule: " + err.Error()
	}
	return "added " + rule.Name
}

// fakeBlock has the native runtime refuse a request (the fake terminal's block
// HOST [METHOD PATH]).
func (d *Fake) fakeBlock(sandbox, line string) string {
	f := strings.Fields(line)
	if len(f) != 1 && len(f) != 3 {
		return "block HOST [METHOD PATH]"
	}
	b := netd.Blocked{Host: f[0], Port: 443, Reason: "no_matching_rule", Count: 1, First: time.Now(), Last: time.Now()}
	if len(f) == 3 {
		b.Method, b.Path = f[1], f[2]
	}
	d.refuse(sandbox, func(id string) { d.netd.blocked[id] = append([]netd.Blocked{b}, d.netd.blocked[id]...) })
	return "blocked " + f[0]
}

func (d *Fake) PendingProposals(ctx context.Context, w Sandbox) ([]PendingProposal, error) {
	if !d.created(w) {
		return nil, errors.New("サンドボックスがありません")
	}
	return d.policies(w).PendingProposals(ctx, w)
}

func (d *Fake) DecideProposal(ctx context.Context, w Sandbox, action, id, digest string, scope *ProposalScope) (PolicyChange, error) {
	return d.policies(w).DecideProposal(ctx, w, action, id, digest, scope)
}

func (d *Fake) ApproveProposals(ctx context.Context, w Sandbox, items []ProposalApproval, check approvalCheck) (ApprovalBatch, error) {
	return d.policies(w).ApproveProposals(ctx, w, items, check)
}

func (d *Fake) PreviewApproval(ctx context.Context, w Sandbox, id, digest string, scope *ProposalScope) (ApprovalPreview, error) {
	return d.policies(w).PreviewApproval(ctx, w, id, digest, scope)
}

func (d *Fake) UndoProposal(ctx context.Context, w Sandbox, id string, restore bool) (PolicyChange, error) {
	return d.policies(w).UndoProposal(ctx, w, id, restore)
}

// Exists says whether the fake sandbox was created.
func (d *Fake) Exists(_ context.Context, w Sandbox) (bool, error) { return d.created(w), nil }

// ApplyPolicyOps merges as the gateway does (a recreate's carried rules).
func (d *Fake) ApplyPolicyOps(ctx context.Context, w Sandbox, ops []policy.MergeOperation) error {
	_, err := d.policies(w).applyOps(ctx, w, ops)
	return err
}

// PolicyLayers is the fake sandbox's latest revision and effective
// policy (none before it starts).
func (d *Fake) PolicyLayers(ctx context.Context, w Sandbox) (map[string]policy.Rule, map[string]policy.Rule, error) {
	if !d.created(w) {
		return nil, nil, nil
	}
	return d.policies(w).PolicyLayers(ctx, w)
}

func (d *Fake) ProposedRule(ctx context.Context, w Sandbox, id string) (*policy.Rule, string, error) {
	return d.policies(w).ProposedRule(ctx, w, id)
}

func (d *Fake) LatestPolicy(ctx context.Context, w Sandbox) (*policy.Status, error) {
	if !d.created(w) {
		return nil, errors.New("サンドボックスがありません")
	}
	return d.policies(w).LatestPolicy(ctx, w)
}

func (d *Fake) PolicyStore(ctx context.Context, w Sandbox) (PolicyStoreState, error) {
	if !d.created(w) {
		return PolicyStoreState{}, errors.New("サンドボックスがありません")
	}
	return d.policies(w).PolicyStore(ctx, w)
}

func (d *Fake) ImportPolicy(ctx context.Context, w Sandbox) (PolicyStoreState, error) {
	return d.policies(w).ImportPolicy(ctx, w)
}

func (d *Fake) OverwritePolicy(ctx context.Context, w Sandbox) (uint32, error) {
	return d.policies(w).OverwritePolicy(ctx, w)
}

func (d *Fake) PolicyCommits(ctx context.Context, w Sandbox, limit int) ([]PolicyCommit, error) {
	return d.policies(w).PolicyCommits(ctx, w, limit)
}

func (d *Fake) PolicyCommitDiff(ctx context.Context, w Sandbox, sha string) (PolicyCommit, string, error) {
	return d.policies(w).PolicyCommitDiff(ctx, w, sha)
}

func (d *Fake) RevertPolicyCommit(ctx context.Context, w Sandbox, sha string) (uint32, error) {
	return d.policies(w).RevertPolicyCommit(ctx, w, sha)
}

func (d *Fake) ForgetPolicyStore(name string) error {
	d.seedMu.Lock()
	defer d.seedMu.Unlock()
	delete(d.seeded, name)
	return d.native.ForgetPolicyStore(name)
}

func (d *Fake) ReplacePolicyRules(ctx context.Context, w Sandbox, version uint32, rules map[string]policy.Rule) (PolicyChange, error) {
	return d.policies(w).ReplacePolicyRules(ctx, w, version, rules)
}

// ApplyPolicyChange merges as the gateway does.
func (d *Fake) ApplyPolicyChange(ctx context.Context, w Sandbox, ops []policy.MergeOperation) (uint32, error) {
	return d.policies(w).ApplyPolicyChange(ctx, w, ops)
}

func (d *Fake) SetProviderEndpoints(ctx context.Context, w Sandbox, provider string, want map[string]policy.Rule) (PolicyChange, error) {
	return d.policies(w).SetProviderEndpoints(ctx, w, provider, want)
}

func (d *Fake) AddProviderRules(ctx context.Context, w Sandbox, provider string, rules map[string]policy.Rule) (PolicyChange, error) {
	return d.policies(w).AddProviderRules(ctx, w, provider, rules)
}

func (d *Fake) RemoveProvider(ctx context.Context, w Sandbox, provider string) (PolicyChange, error) {
	return d.policies(w).RemoveProvider(ctx, w, provider)
}

func (d *Fake) SetBinding(ctx context.Context, w Sandbox, b PolicyBinding) (PolicyChange, error) {
	return d.policies(w).SetBinding(ctx, w, b)
}

func (d *Fake) EditPolicy(ctx context.Context, w Sandbox, edit PolicyEdit) (PolicyChange, error) {
	return d.policies(w).EditPolicy(ctx, w, edit)
}

func (d *Fake) PolicyHistory(ctx context.Context, w Sandbox) ([]PolicyRevision, error) {
	return d.policies(w).PolicyHistory(ctx, w)
}

func (d *Fake) PolicyAt(ctx context.Context, w Sandbox, version uint32) (*CurrentPolicy, error) {
	return d.policies(w).PolicyAt(ctx, w, version)
}

// PolicyRules is nil before the sandbox is made.
func (d *Fake) PolicyRules(ctx context.Context, w Sandbox) (map[string]policy.Rule, error) {
	if !d.created(w) {
		return nil, nil
	}
	return d.policies(w).PolicyRules(ctx, w)
}

// fakePreset is the fake's owner preset (a folder of its own each run).
const fakePreset = `# An owner's preset (the fake's): one repository of an in-house git
# server that takes no credential.
id: mirror
label: 社内のミラーに書き込む
note: git.example.com の 1 つのリポジトリへの git push
params:
  - { name: repo, label: リポジトリ, placeholder: OWNER/REPO, pattern: '[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}' }
network_policies:
  mirror_${repo}:
    endpoints:
      - host: git.example.com
        port: 443
        path: "/${repo}/**"
        protocol: rest
        enforcement: enforce
        rules:
          - allow: { method: GET, path: "/${repo}/**" }
          - allow: { method: POST, path: "/${repo}/git-receive-pack" }
    binaries: [/usr/bin/git]
`

// seedFakePresets gives the fake a folder of the owner's presets.
func seedFakePresets() {
	dir, err := os.MkdirTemp("", "iwato-fake-presets-")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "mirror.yaml"), []byte(fakePreset), 0o644)
	setUserPresetDir(dir)
}
