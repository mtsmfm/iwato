package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"iwato/internal/netd"
	"iwato/internal/policy"
)

// keptProvider is a provider with its values. An OAuth grant's tokens are
// netd's, and Iwato keeps only the grant's ID.
type keptProvider struct {
	Profile   string            `json:"profile"`
	Values    map[string]string `json:"values"` // by variable
	Config    map[string]string `json:"config,omitempty"`
	Grants    map[string]string `json:"grants,omitempty"` // by variable
	CreatedAt time.Time         `json:"created_at"`
}

func (p keptProvider) credentials() ([]policy.ProfileCredential, error) {
	prof, ok := profileByID(p.Profile)
	if !ok {
		return nil, fmt.Errorf("there is no provider profile %s", p.Profile)
	}
	parsed, err := policy.ParseProfileYAML(prof.yaml)
	if err != nil {
		return nil, fmt.Errorf("the provider profile %s: %w", p.Profile, err)
	}
	return parsed.Credentials, nil
}

// attachments are what netd replaces id's handles by.
func (k *kept) attachments(id identity) []netd.AttachmentState {
	var out []netd.AttachmentState
	for _, name := range slices.Sorted(maps.Keys(id.Attached)) {
		p, ok := k.Providers[name]
		if !ok {
			continue
		}
		creds, err := p.credentials()
		if err != nil { // it changed since the provider was attached
			log.Printf("provider %s: %v", name, err)
		}
		a := netd.AttachmentState{ID: id.Attached[name], Provider: name, Credentials: creds, Secrets: map[string]string{}, Grants: map[string]string{}}
		for _, c := range a.Credentials {
			for _, v := range c.EnvVars {
				if g := p.Grants[v]; g != "" {
					a.Grants[c.Name] = g
				} else if p.Values[v] != "" {
					a.Secrets[c.Name] = p.Values[v]
				}
			}
		}
		out = append(out, a)
	}
	return out
}

// composed are the rules netd enforces: the policy's, and one for each attached
// provider whose profile (the owner's) names destinations.
func (k *kept) composed(rules map[string]policy.Rule, id identity) map[string]policy.Rule {
	out := maps.Clone(rules)
	for _, name := range slices.Sorted(maps.Keys(id.Attached)) {
		prof, _ := profileByID(k.Providers[name].Profile)
		if !prof.Custom {
			continue
		}
		p, err := policy.ParseProfileYAML(prof.yaml)
		if err != nil {
			log.Printf("the provider profile %s: %v", prof.ID, err)
			continue
		}
		r := policy.Rule{Name: freeRuleName(out, providerRuleName(name)), Endpoints: p.Endpoints, Binaries: []policy.Binary{{Path: everyProgram}}}
		for i := range r.Endpoints {
			r.Endpoints[i].CredentialBinding = &policy.CredentialBinding{Provider: name}
		}
		if out == nil {
			out = map[string]policy.Rule{}
		}
		out[r.Name] = r
	}
	return out
}

// env are the variables the sandbox's programs get: handles of its providers'
// credentials.
func (k *kept) env(id identity) map[string]string {
	var as []policy.Attachment
	for _, a := range k.attachments(id) {
		as = append(as, policy.Attachment{AttachmentID: a.ID, Provider: a.Provider, Profile: &policy.Profile{Credentials: a.Credentials}})
	}
	_, vars := policy.BuildCredentialTable(k.HandleKey, as)
	return vars
}

// changeKept has netd take a change of what is kept before it is saved.
func (n *Native) changeKept(ctx context.Context, f func(*kept) error) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.changeLocked(ctx, f)
}

func (n *Native) changeLocked(ctx context.Context, f func(*kept) error) error {
	cur, err := n.rec.get()
	if err != nil {
		return err
	}
	next := cur.copy()
	if err := f(next); err != nil {
		return err
	}
	if err := n.send(ctx, nil, next); err != nil {
		return err
	}
	if err := n.rec.change(func(k *kept) error {
		for name, id := range next.Sandboxes {
			if id.ID != "" { // it can have got one meanwhile
				k.Sandboxes[name] = id
			}
		}
		k.Providers = next.Providers
		return nil
	}); err != nil {
		return err
	}
	n.behind = false
	return nil
}

func (k *kept) provider(name string) (keptProvider, error) {
	p, ok := k.Providers[name]
	if !ok {
		return p, fmt.Errorf("provider %s not found", name)
	}
	p.Values, p.Config, p.Grants = maps.Clone(p.Values), maps.Clone(p.Config), maps.Clone(p.Grants)
	return p, nil
}

func (n *Native) ListProviders(context.Context) ([]ProviderInfo, map[string][]string, error) {
	k, err := n.rec.get()
	if err != nil {
		return nil, nil, err
	}
	var list []ProviderInfo
	for _, name := range slices.Sorted(maps.Keys(k.Providers)) {
		p := k.Providers[name]
		keys := slices.AppendSeq(slices.Collect(maps.Keys(p.Values)), maps.Keys(p.Grants))
		slices.Sort(keys)
		list = append(list, ProviderInfo{Name: name, Profile: p.Profile, Keys: slices.Compact(keys), Config: maps.Clone(p.Config), CreatedAt: p.CreatedAt})
	}
	attached := map[string][]string{}
	for name, id := range k.Sandboxes {
		if id.Attached != nil {
			attached[name] = slices.Sorted(maps.Keys(id.Attached))
		}
	}
	return list, attached, nil
}

// PutProviderProfile checks a profile; Iwato's registry holds it.
func (n *Native) PutProviderProfile(_ context.Context, p providerProfile) error {
	_, err := policy.ParseProfileYAML(p.yaml)
	return err
}

func (n *Native) DeleteProviderProfile(context.Context, string) error { return nil }

func (n *Native) CreateProvider(ctx context.Context, name, profile string, credentials, config map[string]string) error {
	return n.changeKept(ctx, func(k *kept) error {
		if _, ok := k.Providers[name]; ok {
			return fmt.Errorf("provider %s already exists", name)
		}
		p := keptProvider{Profile: profile, Values: maps.Clone(credentials), Config: maps.Clone(config), CreatedAt: time.Now().UTC()}
		k.Providers[name] = p
		_, err := p.credentials()
		return err
	})
}

func (n *Native) UpdateProvider(ctx context.Context, name string, credentials, config map[string]string) error {
	return n.changeKept(ctx, func(k *kept) error {
		p, err := k.provider(name)
		if err != nil {
			return err
		}
		merge := func(to *map[string]string, from map[string]string) {
			if *to == nil {
				*to = map[string]string{}
			}
			maps.Copy(*to, from)
		}
		merge(&p.Values, credentials)
		merge(&p.Config, config)
		k.Providers[name] = p
		return nil
	})
}

func (n *Native) DeleteProvider(ctx context.Context, name string) error {
	var gone []string
	err := n.changeKept(ctx, func(k *kept) error {
		for sandbox, id := range k.Sandboxes {
			if id.Attached[name] != "" {
				return fmt.Errorf("provider %s is attached to %s", name, sandbox)
			}
		}
		gone = slices.Collect(maps.Values(k.Providers[name].Grants))
		delete(k.Providers, name)
		return nil
	})
	if err == nil {
		n.forgetGrants(ctx, gone)
	}
	return err
}

// forgetGrants deletes grants that no provider has. What fails is left to the
// next Sync.
func (n *Native) forgetGrants(ctx context.Context, ids []string) {
	for _, id := range ids {
		if _, err := n.insist(ctx, netd.Request{Forget: id}); err != nil {
			n.unused.Store(true)
			log.Printf("deleting a provider's grant: %v", err)
		}
	}
}

// dropGrants deletes the grants netd still has of no provider, under mu.
func (n *Native) dropGrants(ctx context.Context) {
	k, err := n.rec.get()
	if err != nil {
		return
	}
	a, err := n.rt.Ask(ctx, netd.Request{})
	if err != nil || !a.KeepsGrants {
		return
	}
	for _, p := range k.Providers {
		for _, id := range p.Grants {
			delete(a.Grants, id)
		}
	}
	n.unused.Store(false)
	n.forgetGrants(ctx, slices.Collect(maps.Keys(a.Grants)))
}

// AttachProvider and DetachProvider are in effect when they return, so they have
// no receipt. false: the sandbox has not been made yet.
func (n *Native) AttachProvider(ctx context.Context, sandbox, provider string) (bool, string, error) {
	return n.changeAttached(ctx, sandbox, func(k *kept, attached map[string]string) error {
		p, err := k.provider(provider)
		if err != nil {
			return err
		}
		if _, err := p.credentials(); err != nil {
			return err
		}
		if attached[provider] == "" {
			attached[provider] = rand.Text()
		}
		return nil
	})
}

func (n *Native) DetachProvider(ctx context.Context, sandbox, provider string) (bool, string, error) {
	return n.changeAttached(ctx, sandbox, func(_ *kept, attached map[string]string) error {
		delete(attached, provider)
		return nil
	})
}

var errNotMade = errors.New("the sandbox has not been made yet")

func (n *Native) changeAttached(ctx context.Context, sandbox string, f func(*kept, map[string]string) error) (bool, string, error) {
	err := n.changeKept(ctx, func(k *kept) error {
		id := k.Sandboxes[sandbox]
		if id.Attached == nil {
			return errNotMade
		}
		id.Attached = maps.Clone(id.Attached)
		k.Sandboxes[sandbox] = id
		return f(k, id.Attached)
	})
	if errors.Is(err, errNotMade) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	n.giveEnv(ctx, sandbox)
	return true, "", nil
}

// giveEnv gives a running sandbox's next programs its variables, or leaves it to
// the next Sync. A start gives them too.
func (n *Native) giveEnv(ctx context.Context, sandbox string) {
	defer n.giving.lock(sandbox)()
	stale := func(is bool) {
		n.envMu.Lock()
		defer n.envMu.Unlock()
		if n.envStale == nil {
			n.envStale = map[string]bool{}
		}
		if n.envStale[sandbox] = true; !is {
			delete(n.envStale, sandbox)
		}
	}
	stale(false) // before the reading: a change during it is another call's
	box, err := n.rt.Box(ctx, sandbox)
	if err == nil && !box.Running {
		return
	}
	var k *kept
	if err == nil {
		k, err = n.rec.get()
	}
	if err == nil {
		err = n.rt.SetEnv(ctx, sandbox, k.env(k.Sandboxes[sandbox]))
	}
	if err == nil {
		n.writeTermEnv(ctx, sandbox)
	}
	if err != nil {
		stale(true)
		log.Printf("sandbox %s: its providers' variables: %v", sandbox, english(err))
	}
}

func (n *Native) ProviderReadiness(context.Context, string, string, string) (string, string, error) {
	return "ready", "", nil
}

// ConfigureRefresh hands a grant to netd. Its handles are new ones: it can be of
// another account.
func (n *Native) ConfigureRefresh(ctx context.Context, provider, key string, material map[string]string, _ []string, expiresAt time.Time) error {
	var using []string
	err := func() error {
		n.mu.Lock()
		defer n.mu.Unlock()
		k, err := n.rec.get()
		if err != nil {
			return err
		}
		p, err := k.provider(provider)
		if err != nil {
			return err
		}
		creds, err := p.credentials()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(creds, func(c policy.ProfileCredential) bool { return c.Refresh != nil && slices.Contains(c.EnvVars, key) })
		if i < 0 {
			return fmt.Errorf("provider %s has no credential %s that is refreshed", provider, key)
		}
		spec := creds[i].Refresh
		g := &netd.Grant{ID: rand.Text(), TokenURL: spec.TokenURL, ClientID: material["client_id"], ClientSecret: material["client_secret"],
			BasicAuth: material["token_endpoint_auth_method"] == "client_secret_basic", Form: map[string]string{},
			RefreshToken: material["refresh_token"], AccessToken: p.Values[key], ExpiresAt: expiresAt,
			RefreshBefore: int(spec.RefreshBefore / time.Second), MaxLifetime: int(spec.MaxLifetime / time.Second)}
		if len(spec.Scopes) > 0 {
			g.Form["scope"] = strings.Join(spec.Scopes, " ")
		}
		if r := material["resource"]; r != "" {
			g.Form["resource"] = r
		}
		if _, err := n.insist(ctx, netd.Request{Grant: g}); err != nil {
			n.unused.Store(true)
			return err
		}
		old := p.Grants[key]
		err = n.changeLocked(ctx, func(k *kept) error {
			if p.Grants == nil {
				p.Grants = map[string]string{}
			}
			p.Grants[key] = g.ID
			delete(p.Values, key)
			k.Providers[provider] = p
			for name, id := range k.Sandboxes {
				if id.Attached[provider] != "" {
					id.Attached = maps.Clone(id.Attached)
					id.Attached[provider] = rand.Text()
					k.Sandboxes[name] = id
					using = append(using, name)
				}
			}
			return nil
		})
		if err != nil {
			old = g.ID
		}
		if old != "" {
			n.forgetGrants(ctx, []string{old})
		}
		return err
	}()
	if err != nil {
		return err
	}
	for _, name := range using {
		n.giveEnv(ctx, name)
	}
	return nil
}

func (n *Native) DeleteRefresh(ctx context.Context, provider, key string) error {
	gone := ""
	err := n.changeKept(ctx, func(k *kept) error {
		p, err := k.provider(provider)
		if err != nil {
			return err
		}
		gone = p.Grants[key]
		delete(p.Grants, key)
		k.Providers[provider] = p
		return nil
	})
	if err == nil && gone != "" {
		n.forgetGrants(ctx, []string{gone})
	}
	return err
}

func (n *Native) grantOf(provider, key string) (string, error) {
	k, err := n.rec.get()
	if err != nil {
		return "", err
	}
	return k.Providers[provider].Grants[key], nil
}

func (n *Native) RotateRefresh(ctx context.Context, provider, key string) (RefreshInfo, error) {
	id, err := n.grantOf(provider, key)
	if err != nil {
		return RefreshInfo{}, err
	}
	if id == "" {
		return RefreshInfo{}, errors.New("provider refresh state not found")
	}
	a, err := n.insist(ctx, netd.Request{Refresh: id})
	if err != nil {
		return RefreshInfo{}, err
	}
	return grantInfo(a, id), nil
}

func (n *Native) RefreshStatus(ctx context.Context, provider, key string) (RefreshInfo, error) {
	id, err := n.grantOf(provider, key)
	if err != nil {
		return RefreshInfo{}, err
	}
	if id == "" {
		return RefreshInfo{Status: "not_configured"}, nil
	}
	a, err := n.rt.Ask(ctx, netd.Request{})
	if err == nil && a.Locked {
		err = errors.New("iwato-netd is starting")
	}
	if err != nil {
		return RefreshInfo{}, err
	}
	return grantInfo(a, id), nil
}

// grantInfo is a grant's state in an answer. One that is missing went with netd's
// files.
func grantInfo(a netd.Answer, id string) RefreshInfo {
	g, ok := a.Grants[id]
	i := RefreshInfo{Status: "configured", ExpiresAt: g.ExpiresAt, LastRefreshAt: g.RefreshedAt, LastError: g.Failure}
	switch {
	case !ok:
		i.Status, i.Recovery, i.FailureCode = "reauthorization_required", "reauthorize", "grant_missing"
	case g.Reauthorize:
		i.Status, i.Recovery, i.FailureCode = "reauthorization_required", "reauthorize", "oauth_invalid_grant"
	case g.Failure != "":
		i.Status, i.Recovery, i.NextRefreshAt = "error", "retry", g.RetryAt
	case !g.RefreshedAt.IsZero():
		i.Status = "refreshed"
	}
	return i
}
