package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The terminals write Codex's auth.json with the shell's token and the
// account itself, again when they change, never over the owner's own
// sign-in, and send Codex's own refresh nowhere, also without the account
// (left as it is). The account comes only from an attached Codex sign-in
// provider, and only in an id's form.
func TestCodexAuthLines(t *testing.T) {
	home := t.TempDir()
	run := func(account, access string) string {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", codexAuthLines(account)+`printf %s "${CODEX_REFRESH_TOKEN_URL_OVERRIDE-}"`)
		cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), codexOAuthCredentialKey + "=" + access}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	f := filepath.Join(home, ".codex", "auth.json")
	read := func() map[string]any {
		t.Helper()
		b, err := os.ReadFile(f)
		var m map[string]any
		if err != nil || json.Unmarshal(b, &m) != nil {
			t.Fatal(err, string(b))
		}
		return m
	}
	if out := run("acct-1", "ph-1"); out != "http://127.0.0.1:9/" {
		t.Fatalf("override %q", out)
	}
	m := read()
	tokens, _ := m["tokens"].(map[string]any)
	if m["auth_mode"] != "chatgpt" || m["OPENAI_API_KEY"] != nil || tokens["access_token"] != "ph-1" || tokens["account_id"] != "acct-1" || tokens["refresh_token"] != codexAuthMarker {
		t.Fatalf("%v", m)
	}
	parts := strings.Split(tokens["id_token"].(string), ".")
	if _, err := base64.RawURLEncoding.DecodeString(parts[1]); len(parts) != 3 || parts[2] == "" || err != nil {
		t.Fatal("id token", parts)
	}
	if st, _ := os.Stat(f); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	run("acct-1", "ph-2")
	if read()["tokens"].(map[string]any)["access_token"] != "ph-2" {
		t.Fatal("not written again")
	}
	own := []byte(`{"tokens":{"refresh_token":"mine"}}`)
	os.WriteFile(f, own, 0o600)
	if out := run("acct-1", "ph-3"); out != "" {
		t.Fatalf("override over the owner's sign-in: %q", out)
	}
	if b, _ := os.ReadFile(f); string(b) != string(own) {
		t.Fatal("the owner's auth.json was replaced")
	}
	iwato := []byte(`{"tokens":{"refresh_token":"` + codexAuthMarker + `"}}`)
	os.WriteFile(f, iwato, 0o600)
	if out := run("", "ph-4"); out != "http://127.0.0.1:9/" {
		t.Fatalf("override without the account: %q", out)
	}
	if b, _ := os.ReadFile(f); string(b) != string(iwato) {
		t.Fatal("written without the account")
	}

	list := []ProviderInfo{
		{Name: "gh", Profile: githubProfileID, Config: map[string]string{codexAccountConfigKey: "acct-gh"}},
		{Name: "quote", Profile: codexSubscriptionProfileID, Config: map[string]string{codexAccountConfigKey: `a"b`}},
		{Name: "codex", Profile: codexSubscriptionProfileID, Config: map[string]string{codexAccountConfigKey: "acct-1"}},
	}
	if a, b := codexAccountOf(list, []string{"gh", "quote"}), codexAccountOf(list, []string{"codex"}); a != "" || b != "acct-1" {
		t.Fatal(a, b)
	}
}
