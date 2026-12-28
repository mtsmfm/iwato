//go:build linux

package netd

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"iwato/internal/netproto"
	"iwato/internal/policy"
)

// What one sandbox may leave here, and what the owner can be shown of a rule.
const (
	maxProposalBody = 256 << 10
	maxOperations   = 20
	maxPending      = 30
	maxProposals    = 100 // decided ones included
	maxRuleSize     = 16 << 10
	maxIntent       = 2000 // characters
	maxBlocked      = 200
	maxShown        = 512 // of a path

	proposalWait    = 60 * time.Second
	maxProposalWait = 300 * time.Second
)

const (
	pending  = "pending"
	approved = "approved"
	rejected = "rejected"
)

// Proposal is a rule an agent asks the owner for. It does not change but for
// the decision.
type Proposal struct {
	ID        string      `json:"id"`
	Intent    string      `json:"intent"`
	Name      string      `json:"name"`
	Rule      policy.Rule `json:"rule"`
	CreatedAt time.Time   `json:"created_at"`

	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"` // the owner's, for the agent
	DecidedAt time.Time `json:"decided_at"`
}

// Decision is the owner's. The rule of an approved proposal has to be in the
// state sent before: the agent tries again at once.
type Decision struct {
	Sandbox string `json:"sandbox"`
	ID      string `json:"id"`
	Approve bool   `json:"approve,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Blocked is what the policy refused, counted until netd ends.
type Blocked struct {
	Host   string    `json:"host"`
	Port   uint16    `json:"port"`
	Method string    `json:"method,omitempty"` // of an inspected request, without its query
	Path   string    `json:"path,omitempty"`
	Reason string    `json:"reason"` // the last one
	Count  int       `json:"count"`
	First  time.Time `json:"first"`
	Last   time.Time `json:"last"`
}

type blockedKey struct {
	host         string
	port         uint16
	method, path string
}

// advisor has the proposals of the sandboxes, a file for each, which only the
// netd that is the owner writes (see grants).
type advisor struct {
	dir string

	mu    sync.Mutex
	owner bool
	boxes map[string]*advised
}

type advised struct {
	proposals []Proposal    // replaced, not changed
	read      fs.FileInfo   // of the file they are from
	changed   chan struct{} // closed by the next change
	blocked   map[blockedKey]*Blocked
}

func newAdvisor(dir string) *advisor { return &advisor{dir: dir, boxes: map[string]*advised{}} }

// of is what is known of a sandbox, under mu.
func (a *advisor) of(box string) *advised {
	b := a.boxes[box]
	if b == nil {
		b = &advised{changed: make(chan struct{}), blocked: map[blockedKey]*Blocked{}}
		a.boxes[box] = b
	}
	return b
}

func (a *advisor) isOwner() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.owner
}

// setOwner returns once no write is going on.
func (a *advisor) setOwner(is bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.owner = is
}

func (a *advisor) path(box string) string {
	h := sha256.Sum256([]byte(box))
	return filepath.Join(a.dir, hex.EncodeToString(h[:16])+".json")
}

// load is a sandbox's proposals as its file has them, under mu.
func (a *advisor) load(box string) (*advised, error) {
	b := a.of(box)
	info, err := os.Stat(a.path(box))
	if errors.Is(err, fs.ErrNotExist) {
		b.proposals, b.read = nil, nil
		return b, nil
	}
	if err != nil || b.read != nil && os.SameFile(info, b.read) && info.ModTime().Equal(b.read.ModTime()) {
		return b, err
	}
	text, err := os.ReadFile(a.path(box))
	if err != nil {
		return b, err
	}
	var ps []Proposal
	if err := json.Unmarshal(text, &ps); err != nil {
		return b, err
	}
	b.proposals, b.read = ps, info
	return b, nil
}

// change keeps what f makes of a copy of a sandbox's proposals, when it says
// that it changed them.
func (a *advisor) change(box string, f func([]Proposal) ([]Proposal, bool, error)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.owner {
		return errNotOwner
	}
	b, err := a.load(box)
	if err != nil {
		return err
	}
	ps, changed, err := f(slices.Clone(b.proposals))
	if err != nil || !changed {
		return err
	}
	text, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	if err := save(a.path(box), text); err != nil {
		return err
	}
	b.read = nil // read again when needed
	close(b.changed)
	b.changed = make(chan struct{})
	return nil
}

func (a *advisor) remove(box string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.boxes, box)
	if a.owner {
		_ = os.Remove(a.path(box))
	}
}

// submit adds what is in ops. ids has the ID of each accepted one, that of the
// same rule when it waits already.
func (a *advisor) submit(box, intent string, ops []operation) (ids, refused []string, err error) {
	ids, refused = []string{}, []string{}
	var asked []Proposal
	for i, op := range ops {
		name, rule, err := op.rule()
		if err != nil {
			refused = append(refused, fmt.Sprintf("operation %d: %v", i, err))
			continue
		}
		asked = append(asked, Proposal{ID: strings.ToLower(rand.Text()), Intent: intent, Name: name, Rule: rule, CreatedAt: time.Now().UTC(), Status: pending})
	}
	err = a.change(box, func(ps []Proposal) ([]Proposal, bool, error) {
		changed := false
		for _, n := range asked {
			waiting, id := 0, ""
			for _, p := range ps {
				if p.Status == pending {
					waiting++
					if reflect.DeepEqual(p.Rule, n.Rule) {
						id = p.ID
					}
				}
			}
			if id == "" && waiting >= maxPending {
				refused = append(refused, fmt.Sprintf("%s: %d proposals already wait for the owner; wait for a decision", n.Name, waiting))
				continue
			}
			if id == "" {
				id, changed = n.ID, true
				ps = append(ps, n)
			}
			ids = append(ids, id)
		}
		for len(ps) > maxProposals {
			first := -1
			for i, p := range ps {
				if p.Status != pending && (first < 0 || p.DecidedAt.Before(ps[first].DecidedAt)) {
					first = i
				}
			}
			ps = slices.Delete(ps, first, first+1)
		}
		return ps, changed, nil
	})
	return ids, refused, err
}

func (a *advisor) decide(d Decision) error {
	return a.change(d.Sandbox, func(ps []Proposal) ([]Proposal, bool, error) {
		i := slices.IndexFunc(ps, func(p Proposal) bool { return p.ID == d.ID })
		if i < 0 {
			return nil, false, errors.New("no such proposal")
		}
		p := &ps[i]
		switch {
		case p.Status == approved && !d.Approve:
			return nil, false, errors.New("the proposal is approved already")
		case d.Approve:
			p.Status, p.Reason = approved, ""
		default:
			p.Status, p.Reason = rejected, plain(d.Reason, maxIntent)
		}
		p.DecidedAt = time.Now().UTC()
		return ps, true, nil
	})
}

func (a *advisor) block(box string, host string, port uint16, method, path, reason string) {
	host, method, path, reason = plain(host, 253), plain(method, 32), plain(path, maxShown), plain(reason, maxShown)
	a.mu.Lock()
	defer a.mu.Unlock()
	all := a.of(box).blocked
	k, now := blockedKey{host, port, method, path}, time.Now().UTC()
	b := all[k]
	if b == nil {
		if len(all) >= maxBlocked {
			var oldest blockedKey
			for k, o := range all {
				if all[oldest] == nil || o.Last.Before(all[oldest].Last) {
					oldest = k
				}
			}
			delete(all, oldest)
		}
		b = &Blocked{Host: host, Port: port, Method: method, Path: path, First: now}
		all[k] = b
	}
	b.Count++
	b.Last, b.Reason = now, reason
}

// denials is what was blocked, the last first.
func (a *advisor) denials(box string) []Blocked {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []Blocked{}
	for _, b := range a.of(box).blocked {
		out = append(out, *b)
	}
	slices.SortFunc(out, func(x, y Blocked) int {
		return cmp.Or(y.Last.Compare(x.Last), cmp.Compare(x.Host, y.Host), cmp.Compare(x.Path, y.Path))
	})
	return out
}

func (a *advisor) proposals(box string) ([]Proposal, <-chan struct{}, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, err := a.load(box)
	return b.proposals, b.changed, err
}

// advise is http://policy.local, in the form of OpenShell's, on one connection.
func (s *Server) advise(c *netproto.Stream, box string) {
	conn := &served{Stream: c, r: bufio.NewReader(c), done: make(chan struct{})}
	defer conn.Stream.Close()
	srv := &http.Server{Handler: s.adviceFor(box), ReadHeaderTimeout: time.Minute, IdleTimeout: time.Minute, ErrorLog: log.New(io.Discard, "", 0)}
	_ = srv.Serve(&oneConn{c: conn})
	<-conn.done
}

func (s *Server) adviceFor(box string) http.Handler {
	a := s.advisor
	answer := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		if !a.isOwner() {
			w.Header().Set("Connection", "close") // the next one goes to the netd that is
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(w http.ResponseWriter, status int, code, detail string) {
		answer(w, status, map[string]string{"error": code, "detail": detail})
	}
	unavailable := func(w http.ResponseWriter, err error) {
		if err != errNotOwner {
			log.Printf("the proposals: %v", err)
		}
		w.Header().Set("Retry-After", "5")
		refuse(w, http.StatusServiceUnavailable, "try_again", "proposals cannot be kept at the moment; try again in a few seconds")
	}
	// status answers a proposal's state, after the owner's decision when wait.
	status := func(w http.ResponseWriter, r *http.Request, wait time.Duration) {
		ctx, cancel := context.WithTimeout(r.Context(), wait)
		defer cancel()
		id := r.PathValue("id")
		for {
			ps, changed, err := a.proposals(box)
			if err != nil {
				unavailable(w, err)
				return
			}
			i := slices.IndexFunc(ps, func(p Proposal) bool { return p.ID == id })
			if i < 0 {
				refuse(w, http.StatusNotFound, "chunk_not_found", "no such proposal of this sandbox")
				return
			}
			p := ps[i]
			if p.Status != pending || ctx.Err() != nil {
				out := map[string]any{"chunk_id": p.ID, "status": p.Status, "rule_name": p.Name, "rejection_reason": p.Reason, "validation_result": ""}
				if p.Status == approved {
					out["policy_reloaded"] = true
				}
				if wait > 0 {
					out["timed_out"] = p.Status == pending
				}
				answer(w, http.StatusOK, out)
				return
			}
			select {
			case <-ctx.Done():
			case <-changed:
			case <-time.After(2 * time.Second): // another netd may have written
			}
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/policy/current", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		text := ""
		if b := s.boxes[box]; b != nil {
			text = b.PolicyYAML
		}
		s.mu.Unlock()
		answer(w, http.StatusOK, map[string]string{"format": "yaml", "policy_yaml": text})
	})
	mux.HandleFunc("GET /v1/denials", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("last"), "10"))
		if err != nil || n < 1 {
			refuse(w, http.StatusBadRequest, "invalid_query", "last is a number from 1")
			return
		}
		lines := []string{}
		for _, b := range a.denials(box) {
			if len(lines) == n {
				break
			}
			what := strings.TrimSpace(b.Method + " " + b.Host + ":" + strconv.Itoa(int(b.Port)) + b.Path)
			lines = append(lines, fmt.Sprintf("%s DENIED %s [reason:%s] [count:%d]", b.Last.Format("2006-01-02T15:04:05.000Z"), what, b.Reason, b.Count))
		}
		answer(w, http.StatusOK, map[string]any{"denials": lines, "log_available": true})
	})
	mux.HandleFunc("POST /v1/proposals", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Intent     string            `json:"intent_summary"`
			Operations []json.RawMessage `json:"operations"`
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxProposalBody))
		if err == nil {
			err = decodeSnake(b, &q)
		}
		switch {
		case err != nil:
			err = fmt.Errorf("the body: %w", err)
		case len(q.Operations) == 0:
			err = errors.New("proposal requires at least one operation")
		case len(q.Operations) > maxOperations:
			err = fmt.Errorf("at most %d operations at once", maxOperations)
		}
		if err != nil {
			refuse(w, http.StatusBadRequest, "invalid_proposal", err.Error())
			return
		}
		ops := make([]operation, len(q.Operations))
		for i, raw := range q.Operations {
			ops[i].err = decodeSnake(raw, &ops[i])
		}
		ids, refused, err := a.submit(box, plain(q.Intent, maxIntent), ops)
		if err != nil {
			unavailable(w, err)
			return
		}
		answer(w, http.StatusAccepted, map[string]any{"status": "submitted", "accepted_chunks": len(ids), "rejected_chunks": len(refused), "accepted_chunk_ids": ids, "rejection_reasons": refused})
	})
	mux.HandleFunc("GET /v1/proposals/{id}", func(w http.ResponseWriter, r *http.Request) { status(w, r, 0) })
	mux.HandleFunc("GET /v1/proposals/{id}/wait", func(w http.ResponseWriter, r *http.Request) {
		wait := proposalWait
		if t := r.URL.Query().Get("timeout"); t != "" {
			n, err := strconv.Atoi(t)
			if err != nil {
				refuse(w, http.StatusBadRequest, "invalid_query", "timeout is a number of seconds")
				return
			}
			wait = time.Duration(min(max(n, 1), int(maxProposalWait/time.Second))) * time.Second
		}
		status(w, r, wait)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		refuse(w, http.StatusNotFound, "not_found", "policy.local route not found: "+r.Method+" "+r.URL.Path)
	})
	return mux
}

// operation is one of a proposal's, as sent. Fields it does not have are
// refused: they could be a limit, or more than the owner is shown.
type operation struct {
	err     error
	AddRule *struct {
		RuleName string `json:"rule_name"`
		Rule     struct {
			Name      string `json:"name"`
			Endpoints []struct {
				Host              string      `json:"host"`
				Port              uint32      `json:"port"`
				Ports             []uint32    `json:"ports"`
				Path              string      `json:"path"`
				Protocol          string      `json:"protocol"`
				Enforcement       string      `json:"enforcement"`
				Access            string      `json:"access"`
				Rules             []sentAllow `json:"rules"`
				DenyRules         []sentMatch `json:"deny_rules"`
				AllowedIPs        []string    `json:"allowed_ips"`
				AllowEncodedSlash bool        `json:"allow_encoded_slash"`
			} `json:"endpoints"`
			Binaries []struct {
				Path string `json:"path"`
			} `json:"binaries"`
		} `json:"rule"`
	} `json:"add_rule"`
}

type sentAllow struct {
	Allow sentMatch `json:"allow"`
}

type sentMatch struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

func (o operation) rule() (name string, r policy.Rule, err error) {
	if o.err != nil {
		return "", r, o.err
	}
	if o.AddRule == nil {
		return "", r, errors.New("only addRule is supported")
	}
	sent := o.AddRule.Rule
	name = plain(cmp.Or(o.AddRule.RuleName, sent.Name, "proposal"), 128)
	if name == policy.OpenNetworkRuleName {
		return "", r, errors.New("the rule's name is reserved")
	}
	r.Name = name
	if n := len(sent.Endpoints); n == 0 || n > 20 {
		return "", r, errors.New("a rule has 1 to 20 endpoints")
	}
	if len(sent.Binaries) > 8 {
		return "", r, errors.New("a rule names at most 8 binaries")
	}
	for _, b := range sent.Binaries {
		r.Binaries = append(r.Binaries, policy.Binary{Path: plain(b.Path, maxShown)})
	}
	for _, e := range sent.Endpoints {
		if len(e.Ports) > 16 || len(e.Rules) > 128 || len(e.DenyRules) > 16 || len(e.AllowedIPs) > 32 || len(e.Path) > maxShown || len(e.Host) > 253 {
			return "", r, errors.New("too many items for the owner to be shown; combine paths with * or **, or split the rule")
		}
		out := policy.Endpoint{Host: e.Host, Port: e.Port, Ports: e.Ports, Path: e.Path, Protocol: strings.ToLower(e.Protocol), AllowedIPs: e.AllowedIPs, AllowEncodedSlash: e.AllowEncodedSlash, AdvisorProposed: true}
		if out.Host == "" || len(policy.EffectivePorts(out)) == 0 {
			return "", r, errors.New("an endpoint needs a host and a port")
		}
		shown := append([]string{e.Host, e.Path}, e.AllowedIPs...)
		for _, a := range e.Rules {
			shown = append(shown, a.Allow.Method, a.Allow.Path)
		}
		for _, d := range e.DenyRules {
			shown = append(shown, d.Method, d.Path)
		}
		// Requests have no others, and the owner could not tell some from those.
		if slices.ContainsFunc(shown, func(s string) bool {
			return strings.ContainsFunc(s, func(c rune) bool { return c <= ' ' || c > '~' })
		}) {
			return "", r, errors.New("a host, method, path or address has characters other than printable ASCII; use punycode and percent-encoding")
		}
		switch strings.ReplaceAll(strings.ToLower(e.Access), "_", "-") {
		case "":
		case "read-only":
			out.Access = policy.AccessReadOnly
		case "read-write":
			out.Access = policy.AccessReadWrite
		case "full":
			out.Access = policy.AccessFull
		default:
			return "", r, errors.New("access is read-only, read-write or full")
		}
		match := func(m sentMatch) (sentMatch, error) {
			if m.Method == "" || m.Path == "" || len(m.Method) > 10 || len(m.Path) > maxShown {
				return m, errors.New("a rule needs a method and a path, which the owner can be shown")
			}
			if m.Path[0] != '/' && m.Path[0] != '*' {
				return m, errors.New("a path starts with / or *")
			}
			return m, nil
		}
		for _, a := range e.Rules {
			m, err := match(a.Allow)
			if err != nil {
				return "", r, err
			}
			out.Rules = append(out.Rules, policy.L7Rule{Allow: &policy.L7Allow{Method: m.Method, Path: m.Path}})
		}
		for _, d := range e.DenyRules {
			m, err := match(d)
			if err != nil {
				return "", r, err
			}
			out.DenyRules = append(out.DenyRules, policy.L7DenyRule{Method: m.Method, Path: m.Path})
		}
		narrows := out.Access != policy.AccessUnspecified || len(out.Rules) > 0
		switch out.Protocol {
		case "rest", "websocket":
			if !narrows {
				return "", r, errors.New("an inspected endpoint needs rules or access")
			}
			if out.Protocol == "websocket" && len(out.Rules)+len(out.DenyRules) > 0 {
				return "", r, errors.New("a websocket endpoint has access, not rules")
			}
		case "":
			if narrows || len(out.DenyRules) > 0 || out.Path != "" {
				return "", r, errors.New("rules, access and path need protocol: rest")
			}
		default:
			return "", r, errors.New("protocol is rest, websocket, or none for what is not HTTP")
		}
		if e.Enforcement != "" && e.Enforcement != "enforce" {
			return "", r, errors.New("enforcement is enforce")
		}
		if out.Protocol != "" {
			out.Enforcement = policy.EnforcementEnforce
		}
		r.Endpoints = append(r.Endpoints, out)
	}
	if b, err := json.Marshal(r); err != nil || len(b) > maxRuleSize {
		return "", r, errors.New("the rule is too large; split it")
	}
	tried := r
	tried.Binaries = []policy.Binary{{Path: "/**"}}
	if _, dropped := policy.CompileSnapshot(map[string]policy.Rule{name: tried}, policy.SnapshotOptions{}); len(dropped) > 0 {
		return "", r, errors.New(dropped[0].Reason)
	}
	return name, r, nil
}

// decodeSnake decodes one JSON value strictly. Names may be in camel case, as in
// OpenShell's guide, or in snake case, as in a policy.
func decodeSnake(b []byte, v any) error {
	var sent any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&sent); err != nil {
		return errors.New("not JSON")
	}
	var walk func(any) (any, error)
	walk = func(x any) (any, error) {
		switch x := x.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, e := range x {
				var name strings.Builder
				for _, c := range k {
					if unicode.IsUpper(c) {
						name.WriteByte('_')
					}
					name.WriteRune(unicode.ToLower(c))
				}
				if _, ok := out[name.String()]; ok {
					return nil, fmt.Errorf("%q is there twice", name.String())
				}
				e, err := walk(e)
				if err != nil {
					return nil, err
				}
				out[name.String()] = e
			}
			return out, nil
		case []any:
			for i := range x {
				e, err := walk(x[i])
				if err != nil {
					return nil, err
				}
				x[i] = e
			}
		}
		return x, nil
	}
	snake, err := walk(sent)
	if err != nil {
		return err
	}
	if b, err = json.Marshal(snake); err != nil {
		return err
	}
	d = decoder(bytes.NewReader(b))
	if err := d.Decode(v); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "json: "))
	}
	return nil
}

// plain is s on one line, without what could hide or fake something, and cut.
func plain(s string, most int) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, "�"), func(c rune) bool { return unicode.IsSpace(c) || !unicode.IsPrint(c) }), " ")
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}
