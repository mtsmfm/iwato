package app

import (
	"fmt"
	"iwato/internal/policy"
	"slices"
	"sort"
	"strings"
	"sync"

	"context"
)

// githubProfileID is Iwato's GitHub profile.
const githubProfileID = "iwato-github"

const maxProfileYAML = 64 << 10

// inspectedProtocols are the protocols whose requests are inspected.
var inspectedProtocols = []string{"rest", "graphql", "websocket", "mcp", "json-rpc", "jsonrpc"}

// checkProfile is Iwato's check of a profile before it takes it: a valid id, the credentials only on inspected traffic
// (credential_conflicts.go), and no endpoints of its rule that are
// ambiguous (endpoint_ambiguity.go).
func checkProfile(m *policy.Profile) error {
	if !validProfileID(m.ID) {
		return errCode("profile_id_invalid", map[string]any{"id": fmt.Sprintf("%q", truncate(m.ID, 80))}, fmt.Sprintf("id は英小文字・数字をハイフンでつないだものにしてください: %q", truncate(m.ID, 80)))
	}
	for i, e := range m.Endpoints {
		if len(m.Credentials) == 0 {
			break
		}
		if !slices.Contains(inspectedProtocols, strings.ToLower(e.Protocol)) || e.TLS == policy.TLSModeSkip || e.AllowUninspectedCredentials {
			return errCode("profile_uninspected", map[string]any{"index": i, "host": e.Host}, fmt.Sprintf("endpoints[%d] (%s): 認証情報が検査されない通信に乗ります。protocol を rest などにし、tls: skip と allow_uninspected_credentials は使わないでください", i, e.Host))
		}
	}
	rules := map[string]policy.Rule{"provider_check": profileRule(m, "provider_check")}
	if a := findEndpointAmbiguities(rules); len(a) > 0 {
		params := map[string]any{"left": a[0].LeftIndex, "leftWhere": a[0].LeftSelector, "right": a[0].RightIndex, "rightWhere": a[0].RightSelector, "detail": strings.Join(a[0].Conflicts, "; ")}
		return errCode("profile_ambiguous", params, fmt.Sprintf("宛先どうしの設定が食い違います: endpoints[%d] (%s) と endpoints[%d] (%s): %s",
			a[0].LeftIndex, a[0].LeftSelector, a[0].RightIndex, a[0].RightSelector, strings.Join(a[0].Conflicts, "; ")))
	}
	return nil
}

// validProfileID is the format's rule for ids:
// lowercase letters and digits in parts joined by single hyphens.
func validProfileID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, part := range strings.Split(id, "-") {
		if part == "" {
			return false
		}
		for i := 0; i < len(part); i++ {
			if c := part[i]; !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
				return false
			}
		}
	}
	return true
}

// The owner's custom profiles (providers_custom.go), besides the built-in
// ones. profileByID finds them too.
var extraProfiles = struct {
	sync.RWMutex
	m map[string]providerProfile
}{m: map[string]providerProfile{}}

func registerProfile(p providerProfile) {
	extraProfiles.Lock()
	defer extraProfiles.Unlock()
	extraProfiles.m[p.ID] = p
}

func unregisterProfile(id string) {
	extraProfiles.Lock()
	defer extraProfiles.Unlock()
	delete(extraProfiles.m, id)
}

// customProfiles are the owner's custom profiles, by id.
func customProfiles() []providerProfile {
	extraProfiles.RLock()
	defer extraProfiles.RUnlock()
	var out []providerProfile
	for _, p := range extraProfiles.m {
		if p.Custom {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// profileStore writes profiles into the runtime: the custom ones.
// Native and Fake implement it.
type profileStore interface {
	// PutProviderProfile stores the profile or replaces it.
	PutProviderProfile(ctx context.Context, p providerProfile) error
	// DeleteProviderProfile deletes it (a missing one is fine).
	DeleteProviderProfile(ctx context.Context, id string) error
}
