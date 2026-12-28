package app

import (
	"fmt"
	"iwato/internal/policy"
	"slices"
	"sort"
	"strings"
)

// The policy tab's lists come from OpenShell: an approved proposal (chunk)
// added its rule under its rule name (approveChunk), so a rule "comes from"
// the approved chunks of its name whose program it still holds.

// ChunkLink is an approved proposal a rule came from. ID is its request ID.
// Binary is the program that asked; Binaries the ones approved. Undoing it
// takes out Binary and the approved ones no other approved proposal of the
// rule holds.
// RemovesRule says the rule goes with them. Drops are the endpoints that
// then go too without having come from this proposal.
type ChunkLink struct {
	ID          string   `json:"id"`
	Binary      string   `json:"binary"`
	Binaries    []string `json:"binaries"`
	Source      string   `json:"source"`
	Intent      string   `json:"intent,omitempty"`
	DecidedAt   int64    `json:"decidedAt"`
	RemovesRule bool     `json:"removesRule"`
	Drops       []string `json:"drops,omitempty"`
}

// chunkBinaries are the programs an approved chunk put into its rule: its
// (edited) proposed rule's, or the one that asked when it names none.
func chunkBinaries(c policy.Chunk) []string {
	var out []string
	if c.ProposedRule != nil {
		for _, b := range c.ProposedRule.Binaries {
			if b.Path != "" && !slices.Contains(out, b.Path) {
				out = append(out, b.Path)
			}
		}
	}
	if len(out) == 0 && c.Binary != "" {
		out = append(out, c.Binary)
	}
	return out
}

func ruleHasBinary(rule policy.Rule, path string) bool {
	return slices.ContainsFunc(rule.Binaries, func(b policy.Binary) bool { return b.Path == path })
}

// everyProgram is the program an approval's rule names (approvedRule).
const everyProgram = "/**"

// ruleBinaries are the programs approved chunk c put into rule: its own
// (chunkBinaries), and every program when the rule names it, as the rule
// Iwato writes for an approval does whatever the chunk proposed (a
// rejected chunk approved as proposed keeps its program).
func ruleBinaries(c policy.Chunk, rule policy.Rule) []string {
	out := chunkBinaries(c)
	if ruleHasBinary(rule, everyProgram) && !slices.Contains(out, everyProgram) {
		out = append(out, everyProgram)
	}
	return out
}

// linked says whether an approved chunk's rule is in rules: the rule of its
// name still holds one of its programs.
func linked(c policy.Chunk, rules map[string]policy.Rule) bool {
	rule, ok := rules[c.RuleName]
	if !ok || c.RuleName == "" || isProviderRule(c.RuleName) {
		return false
	}
	if ruleHasBinary(rule, c.Binary) {
		return true
	}
	return slices.ContainsFunc(ruleBinaries(c, rule), func(b string) bool { return ruleHasBinary(rule, b) })
}

// undoPlan is what undoing approved chunk c does to its rule: c.Binary goes
// out; leftovers are the other programs c put in that no other approved
// chunk of the rule holds (every program, for an approval). removesRule says
// no program is left, so the rule goes with its endpoints.
func undoPlan(rule policy.Rule, c policy.Chunk, approved []policy.Chunk) (leftovers []string, removesRule bool) {
	claimed := map[string]bool{}
	for _, o := range approved {
		if o.ID == c.ID || o.RuleName != c.RuleName {
			continue
		}
		claimed[o.Binary] = true
		for _, b := range ruleBinaries(o, rule) {
			claimed[b] = true
		}
	}
	for _, b := range ruleBinaries(c, rule) {
		if b != c.Binary && !claimed[b] && ruleHasBinary(rule, b) && !slices.Contains(leftovers, b) {
			leftovers = append(leftovers, b)
		}
	}
	left := 0
	for _, b := range rule.Binaries {
		if b.Path != c.Binary && !slices.Contains(leftovers, b.Path) {
			left++
		}
	}
	return leftovers, len(rule.Binaries) > 0 && left == 0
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

// rulesOf turns the view's rules back into what linking needs (programs and
// endpoints).
func rulesOf(p *CurrentPolicy) map[string]policy.Rule {
	out := map[string]policy.Rule{}
	for _, r := range p.Rules {
		rule := policy.Rule{Name: r.Name}
		for _, b := range r.Binaries {
			rule.Binaries = append(rule.Binaries, policy.Binary{Path: b})
		}
		for _, e := range r.Endpoints {
			ports := slices.Clone(e.Ports)
			first := uint32(0)
			if len(ports) > 0 {
				first = ports[0]
			}
			rule.Endpoints = append(rule.Endpoints, policy.Endpoint{Host: e.Host, Port: first, Ports: ports})
		}
		out[r.Name] = rule
	}
	return out
}

// linkChunks marks the policy's rules with the approved chunks they came
// from, and answers the approved chunks whose rule is gone.
func linkChunks(p *CurrentPolicy, chunks []policy.Chunk) []UnlinkedProposal {
	rules := rulesOf(p)
	var approved []policy.Chunk
	for _, c := range chunks {
		if c.Status == "approved" {
			approved = append(approved, c)
		}
	}
	sort.SliceStable(approved, func(i, j int) bool { return approved[i].DecidedAt.Before(approved[j].DecidedAt) })
	unlinked := []UnlinkedProposal{}
	for _, c := range approved {
		if !linked(c, rules) {
			_, exists := rules[c.RuleName]
			u := UnlinkedProposal{PendingProposal: pendingProposal(requestID(c.ID), c), DecidedAt: unixOrZero(c.DecidedAt), RuleExists: exists}
			u.State = "approved"
			unlinked = append(unlinked, u)
			continue
		}
		rule := rules[c.RuleName]
		_, removes := undoPlan(rule, c, approved)
		view := pendingProposal("", c)
		link := ChunkLink{ID: requestID(c.ID), Binary: c.Binary, Binaries: chunkBinaries(c), Source: view.Source, Intent: view.Intent, DecidedAt: unixOrZero(c.DecidedAt), RemovesRule: removes}
		if removes {
			link.Drops = drops(rule, c)
		}
		for i := range p.Rules {
			if p.Rules[i].Name == c.RuleName {
				p.Rules[i].Chunks = append(p.Rules[i].Chunks, link)
				p.Rules[i].Source = "proposal"
			}
		}
	}
	return unlinked
}
