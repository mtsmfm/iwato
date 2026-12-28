package app

import (
	"cmp"
	"fmt"
	"iwato/internal/policy"
	"slices"
	"strings"
)

// ChunkLink is the approved proposal a rule came from. ID is its request ID; Drops
// are the rule's endpoints from elsewhere, which undoing it takes out too.
type ChunkLink struct {
	ID        string   `json:"id"`
	Intent    string   `json:"intent,omitempty"`
	DecidedAt int64    `json:"decidedAt"`
	Drops     []string `json:"drops,omitempty"`
}

// everyProgram is the program an approval's rule names (approvedRule).
const everyProgram = "/**"

// linked says whether an approved proposal's rule is in rules. No other proposal's
// rule has its name (ownRuleName).
func linked(c policy.Chunk, rules map[string]policy.Rule) bool {
	_, ok := rules[c.RuleName]
	return ok
}

// endpointLabel is host:ports.
func endpointLabel(host string, ports []uint32) string {
	ps := make([]string, len(ports))
	for i, p := range ports {
		ps[i] = fmt.Sprint(p)
	}
	if host == "" {
		host = "すべてのホスト"
	}
	return host + ":" + strings.Join(ps, ",")
}

// drops are the rule's endpoints that did not come from c.
func drops(rule policy.Rule, c policy.Chunk) []string {
	var out []string
	for _, e := range rule.Endpoints {
		from := c.ProposedRule != nil && slices.ContainsFunc(c.ProposedRule.Endpoints, func(x policy.Endpoint) bool {
			return strings.EqualFold(x.Host, e.Host) && slices.Equal(endpointPorts(x), endpointPorts(e))
		})
		if !from {
			out = append(out, endpointLabel(e.Host, endpointPorts(e)))
		}
	}
	return out
}

// linkChunks marks the policy's rules with the approved proposals they came from,
// and returns those whose rule is gone.
func linkChunks(p *CurrentPolicy, chunks []policy.Chunk) []UnlinkedProposal {
	unlinked := []UnlinkedProposal{}
	for _, c := range chunks {
		if c.Status != "approved" {
			continue
		}
		i := slices.IndexFunc(p.Rules, func(r PolicyRuleView) bool { return r.Name == c.RuleName })
		if i < 0 {
			u := UnlinkedProposal{PendingProposal: pendingProposal(requestID(c.ID), c), DecidedAt: unixOrZero(c.DecidedAt)}
			u.State = "approved"
			unlinked = append(unlinked, u)
			continue
		}
		p.Rules[i].Source = "proposal"
		p.Rules[i].Chunk = &ChunkLink{ID: requestID(c.ID), Intent: c.Rationale, DecidedAt: unixOrZero(c.DecidedAt), Drops: drops(p.stored[c.RuleName], c)}
	}
	slices.SortStableFunc(unlinked, func(a, b UnlinkedProposal) int { return cmp.Compare(a.DecidedAt, b.DecidedAt) })
	return unlinked
}
