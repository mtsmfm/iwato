//go:build uitest

package app

import (
	"context"
	"fmt"
	"time"

	"iwato/internal/netd"
)

// fakeMCPURL is where the seeded MCP servers are, as the page shows them.
const fakeMCPURL = "https://mcp.atlassian.com/v2/mcp?tools=all"

// fakeMCPServers are the seeded MCP servers' records (iwato.json), at url.
func fakeMCPServers(url string) []MCPServer {
	resource, host, _, _ := parseMCPURL(url)
	var out []MCPServer
	for _, name := range []string{"atlassian-oss", "atlassian-work"} {
		out = append(out, MCPServer{Provider: name, URL: url, Resource: resource, TokenURL: "https://" + host + "/token",
			ReadTools: []string{"getJiraIssue", "searchJiraIssuesUsingJql"}, OtherTools: []string{"createJiraIssue"}, Scope: "offline_access read:jira-work"})
	}
	return out
}

func (d *Fake) seedProviders() {
	at := time.Now().AddDate(0, 0, -20).UTC()
	for _, m := range fakeMCPServers(fakeMCPURL) {
		_, _ = registerMCPServer(m)
	}
	for _, p := range []ProviderInfo{
		{Name: "github-personal", Profile: "iwato-github", CreatedAt: at},
		{Name: "github-work", Profile: githubProfileID, CreatedAt: at.AddDate(0, 0, 3)},
		{Name: "claude", Profile: claudeSubscriptionProfileID, CreatedAt: at.AddDate(0, 0, 5)},
		// MCP servers connected by their URL (fakeMCPServers).
		{Name: "atlassian-work", Profile: mcpProfileID("atlassian-work"), CreatedAt: at.AddDate(0, 0, 8)},
		{Name: "atlassian-oss", Profile: mcpProfileID("atlassian-oss"), CreatedAt: at.AddDate(0, 0, 9)},
		{Name: "huggingface", Profile: "iwato-huggingface", CreatedAt: at.AddDate(0, 0, 10)},
		{Name: "openrouter", Profile: "iwato-openrouter", CreatedAt: at.AddDate(0, 0, 10)},
		{Name: "grok-subscription", Profile: grokSubscriptionProfileID, CreatedAt: at.AddDate(0, 0, 11)},
		{Name: "runpod", Profile: "iwato-runpod", CreatedAt: at.AddDate(0, 0, 11)},
	} {
		if err := d.native.rec.change(func(k *kept) error {
			values := map[string]string{}
			for _, v := range providerKeys(p) {
				values[v] = "x"
			}
			k.Providers[p.Name] = keptProvider{Profile: p.Profile, Values: values, CreatedAt: p.CreatedAt}
			return nil
		}); err != nil {
			panic(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	for name, g := range map[string]netd.GrantStatus{
		"claude":            {RefreshedAt: now.Add(-10 * time.Minute), ExpiresAt: now.Add(50 * time.Minute)},
		"atlassian-work":    {RefreshedAt: now.Add(-20 * time.Minute), ExpiresAt: now.Add(40 * time.Minute)},
		"grok-subscription": {RefreshedAt: now.Add(-5 * time.Minute), ExpiresAt: now.Add(10 * time.Minute)},
		// The owner revoked it at Atlassian.
		"atlassian-oss": {RefreshedAt: now.Add(-26 * time.Hour), ExpiresAt: now.Add(-25 * time.Hour), Reauthorize: true, Failure: "invalid_grant"},
	} {
		d.setGrant(name, g)
	}
}

// setGrant gives the provider's OAuth credential a grant in this state.
func (d *Fake) setGrant(name string, g netd.GrantStatus) {
	if err := d.native.rec.change(func(k *kept) error {
		p := k.Providers[name]
		p.Grants = map[string]string{oauthCredentialKey(p.Profile): "grant-" + name}
		p.Values = nil
		k.Providers[name] = p
		return nil
	}); err != nil {
		panic(err)
	}
	d.netd.mu.Lock()
	defer d.netd.mu.Unlock()
	d.netd.grants["grant-"+name] = g
}

func (d *Fake) ConfigureRefresh(ctx context.Context, provider, key string, material map[string]string, secrets []string, expiresAt time.Time) error {
	return d.native.ConfigureRefresh(ctx, provider, key, material, secrets, expiresAt)
}

func (d *Fake) DeleteRefresh(ctx context.Context, provider, key string) error {
	return d.native.DeleteRefresh(ctx, provider, key)
}

func (d *Fake) RotateRefresh(ctx context.Context, provider, key string) (RefreshInfo, error) {
	return d.native.RotateRefresh(ctx, provider, key)
}

func (d *Fake) RefreshStatus(ctx context.Context, provider, key string) (RefreshInfo, error) {
	return d.native.RefreshStatus(ctx, provider, key)
}

func (d *Fake) ListProviders(ctx context.Context) ([]ProviderInfo, map[string][]string, error) {
	return d.native.ListProviders(ctx)
}

func (d *Fake) CreateProvider(ctx context.Context, name, profile string, credentials, config map[string]string) error {
	return d.native.CreateProvider(ctx, name, profile, credentials, config)
}

func (d *Fake) UpdateProvider(ctx context.Context, name string, credentials, config map[string]string) error {
	return d.native.UpdateProvider(ctx, name, credentials, config)
}

func (d *Fake) DeleteProvider(ctx context.Context, name string) error {
	return d.native.DeleteProvider(ctx, name)
}

func (d *Fake) AttachProvider(ctx context.Context, sandbox, provider string) (bool, string, error) {
	return d.native.AttachProvider(ctx, sandbox, provider)
}

func (d *Fake) DetachProvider(ctx context.Context, sandbox, provider string) (bool, string, error) {
	return d.native.DetachProvider(ctx, sandbox, provider)
}

func (d *Fake) ProviderReadiness(ctx context.Context, sandbox, provider, receipt string) (string, string, error) {
	return d.native.ProviderReadiness(ctx, sandbox, provider, receipt)
}

// TerminalStarted tells when the fake terminal started.
func (d *Fake) TerminalStarted(w Sandbox, name string) (time.Time, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	at, ok := d.termStarted[w.Name+"/"+name]
	return at, ok
}

// PutProviderProfile refuses a profile with the description "fake: reject".
func (d *Fake) PutProviderProfile(ctx context.Context, p providerProfile) error {
	if p.proto().Description == "fake: reject" {
		return fmt.Errorf("endpoints: update would leave static provider credentials without an authorized endpoint on sandbox 'dev'")
	}
	return d.native.PutProviderProfile(ctx, p)
}

func (d *Fake) DeleteProviderProfile(context.Context, string) error { return nil }
