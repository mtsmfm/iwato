//go:build linux

package netd

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

var testKey = []byte(strings.Repeat("v", 32))

func testVault() *vault {
	v, err := newVault(testKey)
	if err != nil {
		panic(err)
	}
	return v
}

func TestVault(t *testing.T) {
	v := testVault()
	sealed := v.seal("a", []byte("secret"))
	if b, err := v.open("a", sealed); err != nil || string(b) != "secret" || bytes.Contains(sealed, []byte("secret")) {
		t.Error(string(b), err)
	}
	if _, err := v.open("b", sealed); err == nil {
		t.Error("opens as another file")
	}
	sealed[len(sealed)-1]++
	for _, b := range [][]byte{sealed, nil} {
		if _, err := v.open("a", b); err == nil {
			t.Error("opens what is damaged")
		}
	}
}

// TestUnlockFresh: what the key does not open is refused, or deleted when Iwato
// says so, and the rest is kept.
func TestUnlockFresh(t *testing.T) {
	dir := t.TempDir()
	open := func() *admin {
		return &admin{server: NewServer(), opened: make(chan struct{}), file: dir + "/state", grants: newGrants(dir)}
	}
	a := open()
	if err := a.unlock(testKey, false); err != nil {
		t.Fatal(err)
	}
	a.grants.setOwner(true)
	if err := a.grants.add(Grant{ID: "good", TokenURL: "https://a.example", ClientID: "c", RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{a.file, a.grants.path("bad")} {
		if err := os.WriteFile(f, []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a = open()
	if err := a.unlock(testKey, false); err == nil || !a.locked() {
		t.Error("unlocked", err)
	}
	if err := a.unlock(testKey, true); err != nil || a.locked() {
		t.Fatal(err)
	}
	if all := a.grants.list(); len(all) != 1 || all["good"].RefreshToken != "r" {
		t.Error(all)
	}
	if err := a.set(State{}); err != nil {
		t.Error(err)
	}
}
