package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"

	"iwato/internal/policy"
)

func TestTakeOver(t *testing.T) {
	dir := t.TempDir()
	c := testConfig()
	driver := func(namespace string) map[string]string {
		return map[string]string{"openshell.ai/managed-by": "openshell", "openshell.ai/sandbox-namespace": namespace}
	}
	home := persistVolume(c, c.Sandboxes[0], homeDir)
	w := &fakeWorld{t: t, objs: map[string]map[string]map[string]any{}}
	w.add("volume", home, map[string]string{ownerKey: c.Instance}, nil)
	w.add("volume", "iwato-personal-state", nil, nil)
	w.add("volume", "openshell-dev-channel", driver(c.Namespace), nil)
	w.add("volume", "openshell-other-channel", driver("work"), nil)
	w.add("container", "iwato-personal-gateway", map[string]string{"iwato.gateway.image": "iwato-personal-gateway:old"}, nil)
	w.add("container", "openshell-dev", driver(c.Namespace), nil)
	w.add("container", "openshell-other", driver("work"), nil)
	w.add("network", "iwato-personal", nil, nil)
	w.add("network", "bridge", nil, nil)
	w.add("image", "iwato-personal-gateway:old", nil, nil)
	busy, gateway := true, map[string]string{}
	e := &Engine{config: c, run: func(_ context.Context, a ...string) ([]byte, error) {
		if busy && a[0] == "network" && a[1] == "remove" {
			return nil, errors.New("busy")
		}
		if a[0] == "container" && a[1] == "exec" {
			if out, ok := gateway[strings.Join(a[4:len(a)-2], " ")]; ok {
				return []byte(out), nil
			}
			return nil, errors.New("does not answer")
		}
		return w.run(a...)
	}}
	n := NewNative(e, dir, func() []Sandbox {
		return []Sandbox{newSandbox("same"), newSandbox("changed"), newSandbox("never"), newSandbox("unmade")}
	}, nil)
	rule := func(host string, proposed bool) map[string]policy.Rule {
		return map[string]policy.Rule{"r": {Name: "r", Binaries: []policy.Binary{{Path: everyProgram}}, Endpoints: []policy.Endpoint{{Host: host, Port: 443, AdvisorProposed: proposed}}}}
	}
	for _, name := range []string{"same", "changed"} {
		repo, err := n.store.open(name, true)
		if err != nil {
			t.Fatal(err)
		}
		content, err := encodeStorePolicy(&policy.SandboxPolicy{Version: 1, NetworkPolicies: rule("10.0.0.1", false)})
		if err != nil {
			t.Fatal(err)
		}
		c, err := n.store.write(repo, content, plumbing.ZeroHash, "first")
		if err == nil {
			err = n.store.advance(repo, plumbing.ZeroHash, c)
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := n.takeOver(t.Context()); err != nil || len(w.names("container")) != 3 {
		t.Fatal("a new installation has nothing to take over:", err, w.names("container"))
	}
	old := filepath.Join(dir, "openshell")
	if err := os.MkdirAll(filepath.Join(old, "gateway-tls"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := n.takeOver(t.Context()); err == nil || len(w.names("container")) != 3 {
		t.Error("taken over without reading OpenShell:", err)
	}
	w.objs["container"]["iwato-personal-gateway"]["State"] = map[string]any{"Running": true}
	revision := `{"revisions":[{"version":3}]}`
	latest := func(host string) string {
		return `{"version":3,"policy":{"version":1,"network_policies":{"r":{"name":"r","endpoints":[{"host":"` + host + `","port":443}],"binaries":[{"path":"/**"}]}}}}`
	}
	gateway = map[string]string{ // as v0.1.14's CLI answers
		"sandbox list":                      `{"next_page_token":"","sandboxes":[{"name":"same"},{"name":"changed"},{"name":"never"},{"name":"else"}]}`,
		"policy list same --page-size 1":    revision,
		"policy list changed --page-size 1": revision,
		"policy list never --page-size 1":   revision,
		"policy get same --rev 3 --base":    latest("10.0.0.1"),
		"policy get changed --rev 3 --base": latest("10.0.0.2"),
		"policy get never --rev 3 --base":   latest("10.0.0.3"),
		"provider list":                     `{"next_page_token":"x","providers":[{"credential_keys":["GITHUB_TOKEN"],"id":"1","name":"gh","resource_version":1,"type":"iwato-github","workspace":"default"}]}`,
		"provider list --page-token x":      `{"next_page_token":"","providers":[{"credential_keys":["K"],"id":"2","name":"mine","resource_version":1,"type":"iwato-claude-for-mine","workspace":"default"}]}`,
	}
	started := func(at string) {
		w.objs["container"]["iwato-personal-gateway"]["State"] = map[string]any{"Running": true, "StartedAt": at}
	}
	started("1")
	answers := gateway
	waits := func(when string) {
		t.Helper()
		if err := n.takeOver(t.Context()); !errors.Is(err, errTakeOver) || len(w.names("container")) != 3 {
			t.Errorf("%s: %v %v", when, err, w.names("container"))
		}
		if p, err := n.stored("changed"); err != nil || p.version != 1 {
			t.Errorf("%s: the policy changed: %+v %v", when, p, err)
		}
	}
	waits("not agreed")
	gateway = nil
	waits("the gateway ended")
	started("2")
	if err := n.takeOver(t.Context()); err == nil || errors.Is(err, errTakeOver) {
		t.Error("what an older gateway had is taken:", err)
	}
	gateway = answers
	waits("the older version ran again")
	if err := os.WriteFile(filepath.Join(old, gatewayFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	waits("the record was cut short")
	// The older version changed a policy after the reading.
	p, err := n.stored("same")
	if err != nil {
		t.Fatal(err)
	}
	content, err := encodeStorePolicy(&policy.SandboxPolicy{Version: 1, NetworkPolicies: rule("10.0.0.9", false)})
	if err != nil {
		t.Fatal(err)
	}
	newer, err := n.store.write(p.repo, content, p.head, "newer")
	if err == nil {
		err = n.store.advance(p.repo, p.head, newer)
	}
	if err != nil {
		t.Fatal(err)
	}
	gateway = nil
	n.agreed = true
	if err := n.takeOver(t.Context()); err == nil {
		t.Error("what is left is not told")
	}
	busy = false
	if err := n.takeOver(t.Context()); err != nil { // the next start goes on
		t.Fatal(err)
	}
	for kind, want := range map[string][]string{"container": {"openshell-other"}, "volume": {home, "openshell-other-channel"}, "network": {"bridge"}, "image": nil} {
		slices.Sort(want)
		if got := w.names(kind); !slices.Equal(got, want) {
			t.Errorf("%ss: %v, want %v", kind, got, want)
		}
	}
	for name, want := range map[string]struct {
		host     string
		proposed bool
		version  uint32
	}{"same": {"10.0.0.9", false, 2}, "changed": {"10.0.0.2", true, 2}, "never": {"10.0.0.3", true, 1}} {
		p, err := n.stored(name)
		if err != nil {
			t.Fatal(name, err)
		}
		if got := rulesKey(p.rules); got != rulesKey(rule(want.host, want.proposed)) || p.version != want.version {
			t.Errorf("%s: version %d\n%s", name, p.version, got)
		}
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("OpenShell's folder is left:", err)
	}
	k, err := n.rec.get()
	if err != nil {
		t.Fatal(err)
	}
	if p := k.Providers["gh"]; p.Profile != "iwato-github" || p.CreatedAt.IsZero() || len(p.Values) != 0 {
		t.Errorf("%+v", p)
	}
	if p := k.Providers["mine"]; p.Profile != "iwato-claude" {
		t.Errorf("%+v", p)
	}
	// Nothing is left to read when OpenShell never ran or was removed by hand.
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := n.takeOver(t.Context()); err != nil {
		t.Error("OpenShell's folder alone:", err)
	}
}
