package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"iwato/internal/netd"
	"iwato/internal/policy"
)

// BlockedRequest is what netd refused: a connection, or a request when it has a
// method.
type BlockedRequest struct {
	Host   string `json:"host"`
	Port   uint16 `json:"port"`
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
	Last   int64  `json:"last"` // Unix ms
}

// asked are the sandbox's proposals, as chunks, and what was blocked.
func (n *Native) asked(ctx context.Context, w Sandbox) ([]policy.Chunk, []netd.Blocked, error) {
	id, err := n.rec.of(w.Name)
	if err != nil {
		return nil, nil, err
	}
	a, err := n.rt.Ask(ctx, netd.Request{Asked: id.ID})
	if err != nil {
		return nil, nil, err
	}
	var chunks []policy.Chunk
	for _, p := range a.Proposals {
		if isProviderRule(p.Name) { // no name of a stored rule
			p.Name = "proposed" + p.Name
		}
		rule := cloneRule(p.Rule)
		rule.Name = p.Name
		chunks = append(chunks, policy.Chunk{ID: p.ID, Status: p.Status, RuleName: p.Name, ProposedRule: &rule, Rationale: p.Intent, CreatedAt: p.CreatedAt, DecidedAt: p.DecidedAt, RejectionReason: p.Reason})
	}
	return chunks, a.Blocked, nil
}

func findChunk(chunks []policy.Chunk, request string) *policy.Chunk {
	i := slices.IndexFunc(chunks, func(c policy.Chunk) bool { return requestID(c.ID) == request })
	if i < 0 {
		return nil
	}
	return &chunks[i]
}

// waiting is the proposal of a decision, which has to be the one the owner saw.
func waiting(chunks []policy.Chunk, request, digest string) (*policy.Chunk, error) {
	c := findChunk(chunks, request)
	switch {
	case c == nil:
		return nil, errCode("request_not_found", nil, "この依頼は見つかりません")
	case c.Status == "approved":
		return nil, errCode("request_decided", nil, "この依頼は決定済みです")
	case digest != proposalDigest(*c):
		return nil, errProposalChanged()
	}
	return c, nil
}

func (n *Native) PendingProposals(ctx context.Context, w Sandbox) ([]PendingProposal, error) {
	chunks, _, err := n.asked(ctx, w)
	out := []PendingProposal{}
	for _, c := range chunks {
		if c.Status == "pending" {
			out = append(out, pendingProposal(requestID(c.ID), c))
		}
	}
	return out, err
}

func (n *Native) Proposals(ctx context.Context, w Sandbox) (ProposalView, error) {
	v := ProposalView{Pending: []PendingProposal{}, Rejected: []RejectedProposal{}, Unlinked: []UnlinkedProposal{}, Limits: proposalLimits, HostGateways: hostGateways}
	p, err := n.stored(w.Name)
	if err != nil {
		return v, err
	}
	chunks, blocked, err := n.asked(ctx, w)
	if err != nil {
		return v, err
	}
	v.Available = true
	for _, c := range chunks {
		plan := inheritShadowed(approvedRule(c.RuleName, *c.ProposedRule), p.rules, nil)
		switch c.Status {
		case "pending":
			x := pendingProposal(requestID(c.ID), c)
			x.Attach, x.plan = approvalAttach(plan, p.rules), &plan
			v.Pending = append(v.Pending, x)
		case "rejected":
			x := rejectedProposal(c)
			x.Attach, x.plan = approvalAttach(plan, p.rules), &plan
			v.Rejected = append(v.Rejected, x)
		}
	}
	slices.SortStableFunc(v.Pending, func(a, b PendingProposal) int { return cmp.Compare(a.CreatedAt, b.CreatedAt) })
	slices.SortStableFunc(v.Rejected, func(a, b RejectedProposal) int { return cmp.Compare(b.DecidedAt, a.DecidedAt) })
	k, err := n.rec.get()
	if err != nil {
		return v, err
	}
	rules := k.composed(p.rules, k.Sandboxes[w.Name])
	v.Policy = policyView(p.status(), rules)
	v.Policy.base, v.Policy.effective = p.rules, rules
	v.Unlinked = linkChunks(v.Policy, chunks)
	v.Blocked = showBlocked(v.Policy, p.at, blocked)
	v.Dropped = droppedParts(rules)
	return v, nil
}

// showBlocked puts the refused requests on the endpoints they went to, and
// returns the others. Those from before the policy (since) that would pass now
// are left out.
func showBlocked(p *CurrentPolicy, since time.Time, blocked []netd.Blocked) []BlockedRequest {
	var rest []BlockedRequest
	for _, b := range blocked {
		port, last := uint32(b.Port), b.Last.UnixMilli()
		before := b.Last.Before(since.Add(2 * time.Second)) // a commit's time has whole seconds
		if b.Method != "" {
			d := ObservedRequest{Method: b.Method, Path: b.Path, Count: b.Count, Last: last, Reason: b.Reason}
			if before && allowedNow(p, b.Host, port, d) {
				continue
			}
			found := false
			for i, r := range p.Rules {
				if j := endpointFor(r, b.Host, port, b.Path, hostMatches); j >= 0 && r.Endpoints[j].Inspect != "" {
					e := &p.Rules[i].Endpoints[j]
					if found = true; len(e.Denied) < maxObserved {
						e.Denied = append(e.Denied, d)
					}
				}
			}
			if found {
				continue
			}
		} else if before && slices.ContainsFunc(p.Rules, func(r PolicyRuleView) bool { return endpointFor(r, b.Host, port, "", hostMatches) >= 0 }) {
			continue // allowed since
		}
		rest = append(rest, BlockedRequest{Host: b.Host, Port: b.Port, Method: b.Method, Path: b.Path, Reason: b.Reason, Count: b.Count, Last: last})
	}
	return rest
}

func (n *Native) ProposedRule(ctx context.Context, w Sandbox, request string) (*policy.Rule, string, error) {
	chunks, _, err := n.asked(ctx, w)
	if err != nil {
		return nil, "", err
	}
	c := findChunk(chunks, request)
	if c == nil {
		return nil, "", errCode("request_not_found", nil, "この依頼は見つかりません")
	}
	return c.ProposedRule, proposalDigest(*c), nil
}

func (n *Native) plan(ctx context.Context, w Sandbox, rules map[string]policy.Rule, c *policy.Chunk, scope *ProposalScope) (policy.Rule, error) {
	return planApproval(rules, rules, c, scope, func() ([]ProviderInfo, []string, error) { return n.providersOf(ctx, w) })
}

func (n *Native) providersOf(ctx context.Context, w Sandbox) ([]ProviderInfo, []string, error) {
	list, attached, err := n.ListProviders(ctx)
	return list, attached[w.Name], err
}

func (n *Native) DecideProposal(ctx context.Context, w Sandbox, action, request, digest string, scope *ProposalScope) (PolicyChange, error) {
	switch action {
	case "approve":
		b, err := n.approve(ctx, w, []ProposalApproval{{ID: request, Digest: digest, Scope: scope}}, nil, true)
		if err != nil {
			return PolicyChange{}, err
		}
		if len(b.Changes) == 0 {
			return PolicyChange{}, b.Skipped[0].cause
		}
		return b.Changes[0], nil
	case "reject":
		chunks, _, err := n.asked(ctx, w)
		if err != nil {
			return PolicyChange{}, err
		}
		c, err := waiting(chunks, request, digest)
		if err != nil {
			return PolicyChange{}, err
		}
		reason := "the owner rejected this rule in Iwato"
		if owner, _ := ctx.Value(rejectNoteKey{}).(string); owner != "" {
			reason += ": " + owner
		}
		if m := tooManyReason(proposalUnshown(*c.ProposedRule)); m != "" {
			reason += "; " + m
		}
		return PolicyChange{}, n.decide(ctx, w, netd.Decision{ID: c.ID, Reason: reason})
	}
	return PolicyChange{}, errors.New("unsupported proposal decision")
}

// ApproveProposals adds a rule for each proposal, as one version of the policy.
// One that cannot be approved is skipped.
func (n *Native) ApproveProposals(ctx context.Context, w Sandbox, items []ProposalApproval, check approvalCheck) (ApprovalBatch, error) {
	return n.approve(ctx, w, items, check, false)
}

// approve takes a rejected proposal only when rejected is set.
func (n *Native) approve(ctx context.Context, w Sandbox, items []ProposalApproval, check approvalCheck, rejected bool) (ApprovalBatch, error) {
	out := ApprovalBatch{Skipped: []ProposalSkip{}}
	chunks, _, err := n.asked(ctx, w)
	if err != nil {
		return out, err
	}
	var decisions []netd.Decision
	owned := map[string]bool{} // the names of approved proposals' rules, there or not
	for _, c := range chunks {
		owned[c.RuleName] = owned[c.RuleName] || c.Status == "approved"
	}
	approve := func(rules map[string]policy.Rule, it ProposalApproval) error {
		c, err := waiting(chunks, it.ID, it.Digest)
		if err != nil {
			return err
		}
		if c.Status == "rejected" && !rejected || slices.ContainsFunc(decisions, func(d netd.Decision) bool { return d.ID == c.ID }) {
			return errCode("request_decided", nil, "この依頼は決定済みです")
		}
		scope, err := shownScope(*c.ProposedRule, it.Scope)
		if err != nil {
			return err
		}
		if check != nil {
			if err := check(rules, *c.ProposedRule, scope); err != nil {
				return err
			}
		}
		plan, err := n.plan(ctx, w, rules, c, scope)
		if err != nil {
			return err
		}
		plan.Name = ownRuleName(rules, plan, owned)
		rules[plan.Name], owned[plan.Name] = plan, true
		change := PolicyChange{Kind: "approve", Rule: plan.Name, Summary: chunkSummary(*c), At: time.Now().Unix(), Request: it.ID, chunk: c.ID}
		if len(plan.Endpoints) > 0 {
			change.Host = plan.Endpoints[0].Host
		}
		out.Changes = append(out.Changes, change)
		decisions = append(decisions, netd.Decision{ID: c.ID, Approve: true, Name: plan.Name})
		return nil
	}
	note := PolicyNote{Kind: "approve"}
	v, err := n.changeNoted(ctx, w, &note, func(cur *storedPolicy) (map[string]policy.Rule, error) {
		rules := cloneRules(cur.rules)
		for _, it := range items {
			if err := approve(rules, it); err != nil {
				skip := proposalSkip(it.ID, err)
				skip.cause = err
				out.Skipped = append(out.Skipped, skip)
			}
		}
		if len(out.Changes) == 0 {
			return nil, errNoChange
		}
		note.Message = approvalMessage(out.Changes...)
		return rules, nil
	})
	if err != nil {
		out.Changes = nil
		return out, err
	}
	for i := range out.Changes {
		out.Changes[i].Version = v
	}
	if err := n.decide(ctx, w, decisions...); err != nil {
		return out, errCode("approval_untold", map[string]any{"detail": safeCLIError(err)}, "規則は追加しましたが、承認をサンドボックスに伝えられませんでした: "+safeCLIError(err))
	}
	return out, nil
}

// ownRuleName is a name for plan that no other approved proposal's rule has or
// had: undoing one takes its rule only. The same rule there without a proposal is
// one whose approval the sandbox was not told of.
func ownRuleName(rules map[string]policy.Rule, plan policy.Rule, owned map[string]bool) string {
	taken := maps.Clone(rules)
	for name := range owned {
		if owned[name] {
			taken[name] = policy.Rule{}
		}
	}
	key := func(r policy.Rule) string { return rulesKey(map[string]policy.Rule{"": r}) }
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		if !owned[name] && key(rules[name]) == key(plan) {
			return name
		}
	}
	return freeRuleName(taken, plan.Name)
}

func (n *Native) PreviewApproval(ctx context.Context, w Sandbox, request, digest string, scope *ProposalScope) (ApprovalPreview, error) {
	out := ApprovalPreview{Attach: []ApprovalAttach{}, Offer: []ApprovalAttach{}}
	chunks, _, err := n.asked(ctx, w)
	if err != nil {
		return out, err
	}
	c, err := waiting(chunks, request, digest)
	if err != nil {
		return out, err
	}
	if scope, err = scope.against(*c.ProposedRule); err != nil {
		return out, err
	}
	cur, err := n.stored(w.Name)
	if err != nil {
		return out, err
	}
	plan, err := n.plan(ctx, w, cur.rules, c, scope)
	if err != nil {
		return out, err
	}
	if out.YAML, err = encodeYAML(storeRules(map[string]policy.Rule{plan.Name: plan})); err != nil {
		return out, err
	}
	if scope != nil {
		plain := *scope
		plain.Attach, plain.Offer = nil, false
		scope = &plain
	}
	if plan, err = n.plan(ctx, w, cur.rules, c, scope); err != nil {
		return out, err
	}
	list, attached, err := n.providersOf(ctx, w)
	if err != nil {
		return out, err
	}
	out.Attach = append(out.Attach, approvalAttach(plan, cur.rules)...)
	out.Offer = append(out.Offer, credentialOffers(plan, list, attached)...)
	return out, nil
}

// UndoProposal takes an approved proposal's rule out of the policy, unless it is
// gone already (restore), and has the proposal wait again.
func (n *Native) UndoProposal(ctx context.Context, w Sandbox, request string, restore bool) (PolicyChange, error) {
	none := PolicyChange{}
	chunks, _, err := n.asked(ctx, w)
	if err != nil {
		return none, err
	}
	c := findChunk(chunks, request)
	switch {
	case c == nil:
		return none, errCode("proposal_not_found", nil, "この提案は見つかりません")
	case c.Status != "approved":
		return none, errCode("proposal_not_approved", nil, "この提案は承認済みではありません")
	}
	change := PolicyChange{Kind: "edit", Rule: c.RuleName, At: time.Now().Unix()}
	if len(c.ProposedRule.Endpoints) > 0 {
		change.Host = c.ProposedRule.Endpoints[0].Host
	}
	note := PolicyNote{Kind: "undo", Message: fmt.Sprintf("Undo proposal %s\n\n%s", c.ID, strings.TrimSpace(chunkSummary(*c)))}
	change.Version, err = n.changePolicy(ctx, w, note, func(cur *storedPolicy) (map[string]policy.Rule, error) {
		switch there := linked(*c, cur.rules); {
		case restore && there:
			return nil, errCode("proposal_rule_exists", nil, "この提案の規則はあります。「取り消す」を使ってください")
		case !restore && !there:
			return nil, errCode("proposal_rule_missing", nil, "この提案の規則がありません。「規則を戻して取り消す」を使ってください")
		case restore:
			return nil, errNoChange
		}
		rules := cloneRules(cur.rules)
		delete(rules, c.RuleName)
		return rules, nil
	})
	if err != nil {
		return none, err
	}
	return change, n.decide(ctx, w, netd.Decision{ID: c.ID, Undo: true})
}
