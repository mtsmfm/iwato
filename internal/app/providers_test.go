package app

import (
	"encoding/json"
	"path"
	"slices"
	"testing"
)

// The profiles name the binaries of Iwato's sandbox image and the hosts.
func TestProfilesMatchTheImage(t *testing.T) {
	gh, _ := profileByID("iwato-github")
	p := gh.profile()
	var paths, hosts []string
	for _, b := range p.Binaries {
		paths = append(paths, b.Path)
	}
	for _, e := range initialEndpoints(t, "iwato-github") {
		hosts = append(hosts, e.Host+e.Path)
	}
	if !slices.Equal(paths, []string{"/usr/bin/gh", "/usr/bin/git", "/usr/lib/git-core/git-remote-http", "/usr/lib/git-core/git-remote-https"}) {
		t.Fatal(paths)
	}
	if !slices.Equal(hosts, []string{"api.github.com/**", "api.github.com/graphql", "github.com/**", "uploads.github.com/**"}) {
		t.Fatal(hosts)
	}
	// Push stays a policy proposal.
	for _, r := range initialEndpoints(t, "iwato-github")[2].Rules {
		if r.Allow.Method == "POST" && r.Allow.Path != "/**/git-upload-pack" {
			t.Fatal("github.com allows", r.Allow)
		}
	}
	cl, _ := profileByID(claudeSubscriptionProfileID)
	c := cl.profile()
	if len(c.Binaries) != 2 || c.Binaries[0].Path != "/home/dev/.local/share/claude/versions/*" || initialEndpoints(t, claudeSubscriptionProfileID)[0].Host != "api.anthropic.com" || c.Credentials[0].EnvVars[0] != "CLAUDE_CODE_OAUTH_TOKEN" || c.Credentials[0].AuthStyle != "bearer" {
		t.Fatal(c)
	}
}

// The claude globs match where its executable really runs from (OpenShell
// matches /proc/PID/exe with `*` within one path component, as path.Match).
func TestClaudeBinariesMatchTheRealPaths(t *testing.T) {
	cl, _ := profileByID(claudeSubscriptionProfileID)
	match := func(p string) bool {
		for _, b := range cl.profile().Binaries {
			if ok, _ := path.Match(b.Path, p); ok {
				return true
			}
		}
		return false
	}
	for p, want := range map[string]bool{
		// Claude's installer and auto-updater.
		"/home/dev/.local/share/claude/versions/2.1.293": true,
		// mise's aqua backend.
		"/home/dev/.local/share/mise/installs/claude/2.1.287/claude": true,
		"/home/dev/.local/share/mise/shims/claude":                   false,
		"/home/dev/.local/share/claude/versions/2.1.293/other":       false,
		"/usr/bin/curl": false,
	} {
		if match(p) != want {
			t.Errorf("%s: %v", p, !want)
		}
	}
}

type providerList struct {
	Profiles  []providerProfile
	Providers []ProviderView
	Error     string
}

func listProviders(t *testing.T, do func(string, string, string) (int, string)) providerList {
	t.Helper()
	code, body := do("GET", "/api/providers", "")
	var l providerList
	if code != 200 || json.Unmarshal([]byte(body), &l) != nil {
		t.Fatal(code, body)
	}
	return l
}

func provider(l providerList, name string) (ProviderView, bool) {
	i := slices.IndexFunc(l.Providers, func(p ProviderView) bool { return p.Name == name })
	if i < 0 {
		return ProviderView{}, false
	}
	return l.Providers[i], true
}

func TestConfigValidatesProviders(t *testing.T) {
	c := testConfig()
	c.Sandboxes[0].Providers = []string{"github-personal", "github-personal"}
	if c.Validate() == nil {
		t.Fatal("a provider twice")
	}
	c.Sandboxes[0].Providers = []string{"bad name"}
	if c.Validate() == nil {
		t.Fatal("a bad name")
	}
	c.Sandboxes[0].Providers = []string{"github-personal", "claude"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
