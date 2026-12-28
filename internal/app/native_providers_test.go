package app

import (
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"iwato/internal/netd"
)

func (f *fakeNetd) attached(t *testing.T, n *Native, sandbox string) []netd.AttachmentState {
	t.Helper()
	id, err := n.rec.of(sandbox)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range f.state.Sandboxes {
		if s.ID == id.ID {
			return s.Attachments
		}
	}
	return nil
}

// made is what the first start of a sandbox does.
func made(t *testing.T, n *Native, sandbox string) {
	t.Helper()
	if _, err := n.rec.of(sandbox); err != nil {
		t.Fatal(err)
	}
	if err := n.rec.change(func(k *kept) error {
		id := k.Sandboxes[sandbox]
		id.Attached = map[string]string{}
		k.Sandboxes[sandbox] = id
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestNativeProviders: a provider's values go to netd, and its sandboxes get
// handles.
func TestNativeProviders(t *testing.T) {
	n, f := newNative(t)
	ctx := t.Context()
	if err := n.CreateProvider(ctx, "gh", githubProfileID, map[string]string{"GH_TOKEN": "value-1", "GITHUB_TOKEN": "value-1"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := n.CreateProvider(ctx, "gh", githubProfileID, nil, nil); !isAlreadyExists(err) {
		t.Error(err)
	}
	if ok, _, err := n.AttachProvider(ctx, "dev", "gh"); ok || err != nil {
		t.Error("attached to a sandbox that has not been made:", err)
	}
	made(t, n, "dev")
	f.running = true
	if _, _, err := n.AttachProvider(ctx, "dev", "none"); err == nil {
		t.Error("attached what there is not")
	}
	if ok, _, err := n.AttachProvider(ctx, "dev", "gh"); !ok || err != nil {
		t.Fatal(err)
	}
	as := f.attached(t, n, "dev")
	if len(as) != 1 || as[0].Provider != "gh" || as[0].Secrets["token"] != "value-1" || len(f.attached(t, n, "other")) != 0 {
		t.Fatalf("%+v", as)
	}
	env := maps.Clone(f.env)
	if h := env["GH_TOKEN"]; h == "" || h != env["GITHUB_TOKEN"] || strings.Contains(h, "value") {
		t.Error(env)
	}
	list, attached, err := n.ListProviders(ctx)
	if _, listed := attached["other"]; err != nil || len(list) != 1 || !slices.Equal(list[0].Keys, []string{"GH_TOKEN", "GITHUB_TOKEN"}) || !slices.Equal(attached["dev"], []string{"gh"}) || listed {
		t.Errorf("%+v %v %v", list, attached, err)
	}

	// A new value keeps the handles; attaching anew does not.
	if err := n.UpdateProvider(ctx, "gh", map[string]string{"GH_TOKEN": "value-2", "GITHUB_TOKEN": "value-2"}, nil); err != nil {
		t.Fatal(err)
	}
	if a := f.attached(t, n, "dev")[0]; a.ID != as[0].ID || a.Secrets["token"] != "value-2" {
		t.Errorf("%+v", a)
	}
	f.fail = errors.New("no netd")
	if err := n.UpdateProvider(ctx, "gh", map[string]string{"GH_TOKEN": "value-3"}, nil); err == nil {
		t.Error("the failure is not told")
	}
	f.fail = nil
	if k, _ := n.rec.get(); k.Providers["gh"].Values["GH_TOKEN"] != "value-2" {
		t.Error("kept what netd did not take")
	}
	if err := n.DeleteProvider(ctx, "gh"); err == nil {
		t.Error("deleted an attached provider")
	}
	if _, _, err := n.DetachProvider(ctx, "dev", "gh"); err != nil || len(f.attached(t, n, "dev")) != 0 || len(f.env) != 0 {
		t.Error(err, f.env)
	}
	f.noEnv = errors.New("not reached")
	if _, _, err := n.AttachProvider(ctx, "dev", "gh"); err != nil || len(f.env) != 0 {
		t.Error(err, f.env)
	}
	f.noEnv = nil
	if err := n.Sync(ctx, false); err != nil || f.env["GH_TOKEN"] == "" || f.env["GH_TOKEN"] == env["GH_TOKEN"] {
		t.Error("no handle, or the one from before the detach:", err)
	}
	if err := n.CreateProvider(ctx, "odd", "no-such-profile", nil, nil); err == nil {
		t.Error("made a provider that gives nothing")
	}
	if again, err := (&records{path: n.rec.path}).get(); err != nil || again.Providers["gh"].Values["GH_TOKEN"] != "value-2" || again.Sandboxes["dev"].Attached["gh"] == "" {
		t.Error("not kept:", err)
	}
	if fi, err := os.Stat(n.rec.path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Error(fi, err)
	}
}

// TestNativeGrants: an OAuth grant is netd's once it is handed over.
func TestNativeGrants(t *testing.T) {
	n, f := newNative(t)
	ctx, key := t.Context(), claudeOAuthCredentialKey
	connect := func(token string) {
		t.Helper()
		if err := n.ConfigureRefresh(ctx, "claude", key, map[string]string{"client_id": "c", "refresh_token": "refresh-" + token}, nil, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.CreateProvider(ctx, "claude", claudeSubscriptionProfileID, map[string]string{key: "access-1"}, nil); err != nil {
		t.Fatal(err)
	}
	made(t, n, "dev")
	if _, _, err := n.AttachProvider(ctx, "dev", "claude"); err != nil {
		t.Fatal(err)
	}
	if i, err := n.RefreshStatus(ctx, "claude", key); err != nil || i.Status != "not_configured" {
		t.Error(i, err)
	}
	connect("1")
	first := f.attached(t, n, "dev")[0]
	id := first.Grants["access_token"]
	if g := f.grants[id]; g.AccessToken != "access-1" || g.RefreshToken != "refresh-1" || !strings.HasPrefix(g.TokenURL, "https://") || g.RefreshBefore != 300 || !strings.Contains(g.Form["scope"], "user:inference") {
		t.Errorf("%+v", g)
	}
	k, _ := n.rec.get()
	if p := k.Providers["claude"]; len(p.Values) != 0 || len(first.Secrets) != 0 {
		t.Errorf("a token is left in Iwato: %+v", p)
	}
	if i, err := n.RotateRefresh(ctx, "claude", key); err != nil || i.Status != "refreshed" {
		t.Error(i, err)
	}

	// Connected again: a new grant and new handles, and the old grant is gone.
	if err := n.DeleteRefresh(ctx, "claude", key); err != nil || len(f.grants) != 0 {
		t.Error(err, f.grants)
	}
	if err := n.UpdateProvider(ctx, "claude", map[string]string{key: "access-2"}, nil); err != nil {
		t.Fatal(err)
	}
	connect("2")
	connect("3")
	second := f.attached(t, n, "dev")[0]
	if second.ID == first.ID || len(f.grants) != 1 || f.grants[second.Grants["access_token"]].RefreshToken != "refresh-3" {
		t.Errorf("%+v %d", second, len(f.grants))
	}

	// Grants of no provider go, and one that netd lost is to be authorized again.
	f.grants["left"] = netd.Grant{ID: "left"}
	if err := n.Sync(ctx, true); err != nil || len(f.grants) != 1 {
		t.Error(err, len(f.grants))
	}
	clear(f.grants)
	if i, err := n.RefreshStatus(ctx, "claude", key); err != nil || i.Status != "reauthorization_required" || i.Recovery != "reauthorize" {
		t.Error(i, err)
	}
	if _, _, err := n.DetachProvider(ctx, "dev", "claude"); err != nil {
		t.Fatal(err)
	}
	f.locked = true
	if i, err := n.RefreshStatus(ctx, "claude", key); err == nil {
		t.Error("a locked netd has no grants to tell of:", i)
	}
	f.locked = false

	// A grant that cannot be deleted now is deleted later.
	connect("4")
	f.kept = errors.New("no netd")
	if err := n.DeleteProvider(ctx, "claude"); err != nil || len(f.grants) != 1 {
		t.Error(err, len(f.grants))
	}
	f.kept = nil
	if err := n.Sync(ctx, false); err != nil || len(f.grants) != 0 {
		t.Error(err, len(f.grants))
	}
}

// The destinations of the owner's own profile are allowed while a provider of it
// is attached, with its credential.
func TestNativeProfileEndpoints(t *testing.T) {
	_, p, err := parseCustomProfile([]byte(`id: acme
display_name: Acme
credentials:
  - name: key
    env_vars: [ACME_KEY]
    auth_style: bearer
    header_name: authorization
endpoints:
  - host: api.acme.example
    port: 443
    protocol: rest
    access: full
    enforcement: enforce
binaries:
  - path: /usr/bin/curl
`))
	if err != nil {
		t.Fatal(err)
	}
	registerProfile(p)
	t.Cleanup(func() { unregisterProfile(p.ID) })
	n, f := newNative(t)
	ctx := t.Context()
	made(t, n, "dev")
	if err := n.CreateProvider(ctx, "My acme", p.ID, map[string]string{"ACME_KEY": "value"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.AttachProvider(ctx, "dev", "My acme"); err != nil {
		t.Fatal(err)
	}
	r := f.rules(t, n, "dev")["_provider_my_acme"]
	if len(r.Endpoints) != 1 || !forEveryProgram(r) || r.Endpoints[0].Host != "api.acme.example" || r.Endpoints[0].CredentialBinding.Provider != "My acme" {
		t.Errorf("%+v", r)
	}
	v, err := n.Proposals(ctx, newSandbox("dev"))
	if err != nil || len(v.Policy.Rules) != 1 || v.Policy.Rules[0].Source != "provider" || len(v.Dropped) != 0 {
		t.Errorf("%+v %v", v.Policy, err)
	}
	if _, _, err := n.DetachProvider(ctx, "dev", "My acme"); err != nil || len(f.rules(t, n, "dev")) != 0 {
		t.Error(f.rules(t, n, "dev"), err)
	}
}
