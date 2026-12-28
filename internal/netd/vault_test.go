//go:build linux

package netd

import (
	"bytes"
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
