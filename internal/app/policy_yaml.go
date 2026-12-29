package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iwato/internal/policy"
	"log"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// The policy tab's YAML editor: a sandbox's network policy as YAML.
//
//	GET  /api/sandboxes/NAME/policy/yaml   {version, yaml}
//	POST /api/sandboxes/NAME/policy/yaml   {version, yaml, apply}
//
// A save names the version it was loaded at and is refused once the policy
// moved on. Every rule added or changed is checked as an edit is, and a
// binding as POST policy/binding checks it. Without apply the answer is the
// difference, which the page shows before applying.
//
// Sandbox.Presets keeps the presets (taking one out later removes only its
// rules that are still as it made them), and an approved proposal whose rule
// is gone is listed to put back.

// policyYAMLLimit is the largest YAML a save takes.
const policyYAMLLimit = 256 << 10

// policyYAMLDoc is the editable part of a policy, as YAML.
type policyYAMLDoc struct {
	NetworkPolicies map[string]presetRuleDoc `yaml:"network_policies"`
}

// PolicyYAMLRule is a rule in the difference a save makes.
type PolicyYAMLRule struct {
	Name  string   `json:"name"`
	Hosts []string `json:"hosts"`
}

// PolicyYAMLDiff is what a save changes. Bound and Unbound are the
// credentials (credential_binding) it adds to and takes from endpoints: a
// YAML without a binding removes it, so the owner sees where a token stops
// and starts going.
type PolicyYAMLDiff struct {
	Added   []PolicyYAMLRule    `json:"added"`
	Removed []PolicyYAMLRule    `json:"removed"`
	Changed []PolicyYAMLRule    `json:"changed"`
	Bound   []PolicyYAMLBinding `json:"bound"`
	Unbound []PolicyYAMLBinding `json:"unbound"`
}

// PolicyYAMLBinding is a credential binding in the difference a save makes.
type PolicyYAMLBinding struct {
	Rule     string `json:"rule"`
	Host     string `json:"host"`
	Path     string `json:"path,omitempty"`
	Provider string `json:"provider"`
}

func (d PolicyYAMLDiff) empty() bool {
	return len(d.Added)+len(d.Removed)+len(d.Changed) == 0
}

// touched names the rules added and changed.
func (d PolicyYAMLDiff) touched() []string {
	var out []string
	for _, r := range append(slices.Clone(d.Added), d.Changed...) {
		out = append(out, r.Name)
	}
	return out
}

func encodeYAML(v any) (string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// policyRulesYAML renders a revision's rules as the editor shows them.
func policyRulesYAML(rules map[string]policy.Rule) (string, error) {
	doc := policyYAMLDoc{NetworkPolicies: map[string]presetRuleDoc{}}
	for name, r := range rules {
		d := presetRuleDoc{Endpoints: []boundEndpointDoc{}, Binaries: []binaryDoc{}}
		for _, e := range r.Endpoints {
			d.Endpoints = append(d.Endpoints, boundEndpointDocOf(e))
		}
		for _, b := range r.Binaries {
			d.Binaries = append(d.Binaries, binaryDoc{Path: b.Path})
		}
		doc.NetworkPolicies[name] = d
	}
	return encodeYAML(doc)
}

// parsePolicyYAML reads the editor's YAML: one document with
// network_policies. Unknown fields are errors. The rules' contents are
// checked by checkPolicyYAMLRule (the changed ones).
func parsePolicyYAML(b []byte) (map[string]policy.Rule, error) {
	bad := func(err error) error {
		return errCode("policy_yaml_invalid", map[string]any{"detail": err.Error()}, "YAML を読めません: "+err.Error())
	}
	if len(b) > policyYAMLLimit {
		return nil, errCode("policy_yaml_too_large", nil, "256 KiB を超えています")
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var doc policyYAMLDoc
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, bad(errors.New("network_policies がありません"))
		}
		return nil, bad(err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, bad(errors.New("YAML 文書は 1 つだけにしてください"))
	}
	if len(doc.NetworkPolicies) > 500 {
		return nil, bad(errors.New("規則は 500 個までです"))
	}
	rules := map[string]policy.Rule{}
	for key, d := range doc.NetworkPolicies {
		if d.Name != "" && d.Name != key {
			return nil, bad(fmt.Errorf("規則 %s: name は書かないか、キーと同じにしてください", key))
		}
		rule := policy.Rule{Name: key}
		for _, b := range d.Binaries {
			rule.Binaries = append(rule.Binaries, policy.Binary{Path: b.Path})
		}
		for i, e := range d.Endpoints {
			if e.CredentialBinding != nil && e.CredentialBinding.Provider == "" {
				return nil, bad(fmt.Errorf("規則 %s endpoints[%d]: credential_binding に provider がありません", key, i))
			}
			x, err := e.endpoint()
			if err != nil {
				return nil, bad(fmt.Errorf("規則 %s endpoints[%d]: %w", key, i, err))
			}
			rule.Endpoints = append(rule.Endpoints, x)
		}
		rules[key] = rule
	}
	return rules, nil
}

// checkPolicyYAMLRule checks an added or changed rule's shape, as a
// preset's rules are checked.
func checkPolicyYAMLRule(name string, r policy.Rule) error {
	bad := func(msg string) error {
		return errCode("policy_yaml_rule_invalid", map[string]any{"rule": name, "detail": msg}, "規則 "+name+": "+msg)
	}
	if !ruleNamePattern.MatchString(name) {
		return bad("規則名は英数字と _ . - で 100 文字までにしてください")
	}
	if len(r.Endpoints) == 0 || len(r.Binaries) == 0 {
		return bad("endpoints と binaries が要ります (すべてのプログラムなら \"/**\")")
	}
	for _, b := range r.Binaries {
		if !strings.HasPrefix(b.Path, "/") || !printable(b.Path, 512) {
			return bad(fmt.Sprintf("プログラム %q は / で始まる絶対パスにしてください", b.Path))
		}
	}
	if isOpenNetworkRule(name) && !isCanonicalOpenNetworkRule(name, r) {
		return bad("規則 iwato_open_network は原則許可モードの予約名です。中身を変えずに残すか、削除してください")
	}
	for _, e := range r.Endpoints {
		if e.Host == "" {
			if !isCanonicalOpenNetworkRule(name, r) {
				return bad("ホストが必要です")
			}
		} else if !hostPattern.MatchString(e.Host) {
			return bad(fmt.Sprintf("ホスト %q は使えません", e.Host))
		}
		ports := endpointPorts(e)
		if len(ports) == 0 || len(ports) > 16 {
			return bad(e.Host + ": port を 1 個から 16 個書いてください")
		}
		for _, p := range ports {
			if p > 65535 {
				return bad(fmt.Sprintf("ポート %d は使えません", p))
			}
		}
	}
	return nil
}

// canonEndpoint compares endpoints apart from their binding: without the
// markers and with the ports as a set. MCP's flags are compared
// as written (unset means true, which prunedJSON would not
// tell from false).
func canonEndpoint(e policy.Endpoint) string {
	e.Ports, e.Port = effectivePorts(e), 0
	e.AdvisorProposed, e.CredentialBinding = false, nil
	flag := func(b *bool) string {
		if b == nil {
			return "unset"
		}
		return fmt.Sprint(*b)
	}
	mcp := ""
	if m := e.Mcp; m != nil {
		mcp = flag(m.StrictToolNames) + "/" + flag(m.AllowAllKnownMcpMethods)
	}
	b, _ := json.Marshal(prunedJSON(e))
	return string(b) + mcp
}

// sameYAMLRule: the rule reads the same in the editor (samePresetRule,
// with the endpoints compared as canonEndpoint does too).
func sameYAMLRule(a, b policy.Rule) bool {
	// sameYAMLRuleJSON is slow over a whole policy.
	return reflect.DeepEqual(yamlNorm(a), yamlNorm(b)) || sameYAMLRuleJSON(a, b)
}

func sameYAMLRuleJSON(a, b policy.Rule) bool {
	canon := func(r policy.Rule) []string {
		var out []string
		for _, e := range r.Endpoints {
			out = append(out, canonEndpoint(e))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return samePresetRule(a, b) && slices.Equal(canon(a), canon(b))
}

// yamlNorm takes out of a rule what sameYAMLRule ignores, in the same way,
// but keeps the order: rules equal after it read the same.
func yamlNorm(r policy.Rule) policy.Rule {
	r = cloneRule(r)
	r.Name = ""
	slices.SortFunc(r.Binaries, func(x, y policy.Binary) int { return strings.Compare(x.Path, y.Path) })
	r.Binaries = slices.CompactFunc(r.Binaries, func(x, y policy.Binary) bool { return x.Path == y.Path })
	for i := range r.Endpoints {
		e := &r.Endpoints[i]
		e.Ports, e.Port = effectivePorts(*e), 0
		e.AdvisorProposed = false
	}
	return r
}

// sameEndpointPlace: the same host, ports and path (where a credential
// goes, whatever else of the endpoint changes).
func sameEndpointPlace(a, b policy.Endpoint) bool {
	pa, pb := slices.Sorted(slices.Values(effectivePorts(a))), slices.Sorted(slices.Values(effectivePorts(b)))
	return strings.EqualFold(a.Host, b.Host) && a.Path == b.Path && slices.Equal(slices.Compact(pa), slices.Compact(pb))
}

// policyYAMLPlan is the policy a save makes from the YAML's rules: the
// rules left as they were stay as they are; a changed
// rule keeps the markers on the endpoints it did not change.
// Bindings are the YAML's.
func policyYAMLPlan(old, edited map[string]policy.Rule) (map[string]policy.Rule, PolicyYAMLDiff) {
	out := map[string]policy.Rule{}
	diff := PolicyYAMLDiff{Added: []PolicyYAMLRule{}, Removed: []PolicyYAMLRule{}, Changed: []PolicyYAMLRule{}, Bound: []PolicyYAMLBinding{}, Unbound: []PolicyYAMLBinding{}}
	view := func(name string, r policy.Rule) PolicyYAMLRule {
		v := PolicyYAMLRule{Name: name, Hosts: []string{}}
		for _, e := range r.Endpoints {
			h := e.Host + ":" + joinPorts(endpointPorts(e))
			if !slices.Contains(v.Hosts, h) {
				v.Hosts = append(v.Hosts, h)
			}
		}
		return v
	}
	for _, name := range slices.Sorted(maps.Keys(edited)) {
		r := edited[name]
		was, ok := old[name]
		switch {
		case !ok:
			diff.Added = append(diff.Added, view(name, r))
		case sameYAMLRule(was, r):
			out[name] = was
			continue
		default:
			diff.Changed = append(diff.Changed, view(name, r))
			r = cloneRule(r)
			for i, e := range r.Endpoints {
				if j := slices.IndexFunc(was.Endpoints, func(x policy.Endpoint) bool { return canonEndpoint(x) == canonEndpoint(e) }); j >= 0 {
					r.Endpoints[i].AdvisorProposed = was.Endpoints[j].AdvisorProposed
				}
			}
		}
		out[name] = r
	}
	// The bindings of rule in from that against does not have.
	gone := func(rule string, from, against []policy.Endpoint) []PolicyYAMLBinding {
		var list []PolicyYAMLBinding
		for _, e := range from {
			if e.CredentialBinding != nil && !slices.ContainsFunc(against, func(x policy.Endpoint) bool {
				return bindingProvider(x) == bindingProvider(e) && sameEndpointPlace(x, e)
			}) {
				list = append(list, PolicyYAMLBinding{Rule: rule, Host: endpointLabel(e.Host, endpointPorts(e)), Path: e.Path, Provider: bindingProvider(e)})
			}
		}
		return list
	}
	for _, name := range slices.Sorted(maps.Keys(old)) {
		if _, ok := edited[name]; !ok {
			diff.Removed = append(diff.Removed, view(name, old[name]))
		}
		diff.Unbound = append(diff.Unbound, gone(name, old[name].Endpoints, out[name].Endpoints)...)
	}
	for _, name := range slices.Sorted(maps.Keys(out)) {
		diff.Bound = append(diff.Bound, gone(name, out[name].Endpoints, old[name].Endpoints)...)
	}
	return out, diff
}

// checkYAMLBindings refuses what POST policy/binding refuses, for the
// bound endpoints a save adds or changes (touched names their rules).
func (s *Server) checkYAMLBindings(ctx context.Context, sb Sandbox, old, rules map[string]policy.Rule, touched []string) error {
	for _, name := range touched {
		for _, e := range rules[name].Endpoints {
			if e.CredentialBinding == nil || slices.ContainsFunc(old[name].Endpoints, func(x policy.Endpoint) bool {
				return bindingProvider(x) == bindingProvider(e) && canonEndpoint(x) == canonEndpoint(e)
			}) {
				continue
			}
			if !bindable(e) {
				return errCode("policy_yaml_binding_not_inspected", map[string]any{"rule": name, "host": e.Host}, "規則 "+name+": "+e.Host+" は要求を検査しないので credential_binding を付けられません")
			}
			if err := s.bindingRefusal(ctx, sb, e.CredentialBinding.Provider); err != nil {
				return err
			}
		}
	}
	return nil
}

// policyYAMLRuntime reads and replaces a sandbox's network policy as a
// whole. Native and Fake implement it.
type policyYAMLRuntime interface {
	// LatestPolicy is the latest revision, with its policy.
	LatestPolicy(context.Context, Sandbox) (version uint32, rules map[string]policy.Rule, err error)
	// ReplacePolicyRules makes a revision of the latest one with rules as
	// its network_policies, unless the latest is no longer version.
	ReplacePolicyRules(ctx context.Context, sb Sandbox, version uint32, rules map[string]policy.Rule) (PolicyChange, error)
}

// errPolicyStale: the policy moved on since the YAML was loaded.
func errPolicyStale(loaded, now uint32) error {
	return errCode("policy_yaml_stale", map[string]any{"loaded": loaded, "version": now},
		fmt.Sprintf("読み込んだ後でポリシーが変わりました (版 %d → 版 %d)。読み込み直してください。", loaded, now))
}

// yamlNote is a YAML save's commit message.
func yamlNote(d PolicyYAMLDiff) string {
	lines := []string{"Edit the policy as YAML", ""}
	for _, x := range []struct {
		verb  string
		rules []PolicyYAMLRule
	}{{"Add", d.Added}, {"Change", d.Changed}, {"Remove", d.Removed}} {
		for _, r := range x.rules {
			lines = append(lines, fmt.Sprintf("%s rule %s (%s)", x.verb, r.Name, strings.Join(r.Hosts, ", ")))
		}
	}
	return strings.Join(lines, "\n")
}

// handlePolicyYAML serves the editor (GET) and checks or applies a save
// (POST).
func (s *Server) handlePolicyYAML(w http.ResponseWriter, r *http.Request, parts []string) {
	sb, ok := s.sandboxFor(w, parts, 3)
	if !ok || !s.require(w, r, r.Method != http.MethodGet) {
		return
	}
	rt, ok := s.rt.(policyYAMLRuntime)
	if !ok {
		fail(w, 409, "policy unavailable")
		return
	}
	if r.Method == http.MethodGet {
		ctx, cancel := timeout(r.Context(), 20*time.Second)
		defer cancel()
		version, rules, err := rt.LatestPolicy(ctx, sb)
		if err != nil {
			fail(w, 409, safeCLIError(err))
			return
		}
		doc, err := policyRulesYAML(rules)
		if err == nil {
			jsonResponse(w, 200, map[string]any{"version": version, "yaml": doc})
			return
		}
		failErr(w, 500, err)
		return
	}
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var body struct {
		Version uint32 `json:"version"`
		YAML    string `json:"yaml"`
		Apply   bool   `json:"apply"`
	}
	if decodeLimit(w, r, &body, policyYAMLLimit+(16<<10)) != nil || body.Version == 0 {
		fail(w, 400, "invalid policy")
		return
	}
	edited, err := parsePolicyYAML([]byte(body.YAML))
	if err != nil {
		failErr(w, 400, err)
		return
	}
	defer s.lockPolicy(sb.Name)()
	ctx, cancel := timeout(s.ctx, 30*time.Second)
	defer cancel()
	version, old, err := rt.LatestPolicy(ctx, sb)
	if err != nil {
		fail(w, 409, safeCLIError(err))
		return
	}
	if version != body.Version {
		failErr(w, 409, errPolicyStale(body.Version, version))
		return
	}
	rules, diff := policyYAMLPlan(old, edited)
	if diff.empty() {
		failCode(w, 409, "policy_yaml_unchanged", nil, "変更がありません")
		return
	}
	touched := diff.touched()
	changed := map[string]policy.Rule{}
	for _, name := range touched {
		if err := checkPolicyYAMLRule(name, rules[name]); err != nil {
			failErr(w, 400, err)
			return
		}
		if r, ok := rules[name]; ok {
			changed[name] = r
		}
	}
	if err := s.iwatoPortRefusal(changed); err != nil {
		failErr(w, 400, err)
		return
	}
	if err := s.checkYAMLBindings(ctx, sb, old, rules, touched); err != nil {
		failErr(w, 409, err)
		return
	}
	// Ambiguous endpoints, with the providers' rules.
	if _, ok, err := s.policyRules(ctx, sb); ok {
		if err != nil {
			failCode(w, 409, "policy_unverifiable", map[string]any{"detail": safeCLIError(err)}, "ポリシーを確かめられません: "+safeCLIError(err))
			return
		}
		after := rules
		if list := newAmbiguities(old, after); len(list) > 0 {
			views := ambiguityViews(list, touched, rules, nil)
			failCheck(w, errRefused("ambiguous_yaml", nil, ambiguityMessage("この YAML は使えません", views, editFix(views)), views, nil))
			return
		}
	}
	if !body.Apply {
		// Rules that reach the host's loopback, for the confirmation.
		jsonResponse(w, 200, map[string]any{"diff": diff, "gateways": gatewayRules(changed)})
		return
	}
	change, err := rt.ReplacePolicyRules(withPolicyNote(ctx, "yaml", yamlNote(diff)), sb, body.Version, rules)
	if err != nil {
		failPolicy(w, err)
		return
	}
	if len(touched) > 0 {
		change.Rule = touched[0]
	}
	s.recordPolicyChange(sb.Name, change)
	if err := s.setSandboxOpenNetwork(sb.Name, hasOpenNetworkRule(rules)); err != nil {
		log.Printf("sandbox %s: save open network config after YAML apply: %v", sb.Name, err)
	}
	jsonResponse(w, 200, map[string]any{"ok": true, "version": change.Version, "diff": diff})
}
