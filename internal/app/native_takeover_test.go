package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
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
	busy := true
	e := &Engine{config: c, run: func(_ context.Context, a ...string) ([]byte, error) {
		if busy && a[0] == "network" && a[1] == "remove" {
			return nil, errors.New("busy")
		}
		return w.run(a...)
	}}
	n := NewNative(e, dir, nil, nil)

	if err := n.takeOver(t.Context()); err != nil || len(w.names("container")) != 3 {
		t.Fatal("a new installation has nothing to take over:", err, w.names("container"))
	}
	old := filepath.Join(dir, "openshell")
	if err := os.MkdirAll(filepath.Join(old, "gateway-tls"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := n.takeOver(t.Context()); err == nil || len(w.names("container")) != 3 {
		t.Error("taken over without the providers:", err)
	}
	list := `[{"Name":"gh","Profile":"iwato-github","Config":{"a":"b"},"CreatedAt":"2026-01-02T03:04:05Z"},{"Name":"mine","Profile":"iwato-claude-for-mine"}]`
	if err := os.WriteFile(filepath.Join(dir, providerListFile), []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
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
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("OpenShell's folder is left:", err)
	}
	k, err := n.rec.get()
	if err != nil {
		t.Fatal(err)
	}
	if p := k.Providers["gh"]; p.Profile != "iwato-github" || p.Config["a"] != "b" || p.CreatedAt.IsZero() || len(p.Values) != 0 {
		t.Errorf("%+v", p)
	}
	if p := k.Providers["mine"]; p.Profile != "iwato-claude" {
		t.Errorf("%+v", p)
	}
}
