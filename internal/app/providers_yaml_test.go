package app

import (
	"strings"
	"testing"
)

// The Go constants match the YAML profiles: the token endpoints the flows
// check against and the variables the page reads.
func TestProfilesYAMLMatchConstants(t *testing.T) {
	// The page's metadata stays out of the YAML; the variables come from it.
	gh, _ := profileByID("iwato-github")
	if gh.Credentials[0].Label != "トークン" || strings.Join(gh.Credentials[0].Env, ",") != "GITHUB_TOKEN,GH_TOKEN" || strings.Contains(string(gh.yaml), "トークン") {
		t.Fatalf("%+v", gh.Credentials)
	}
	gk, _ := profileByID(grokSubscriptionProfileID)
	if gk.Credentials[0].Env[0] != grokOAuthCredentialKey || gk.profile().Credentials[0].Refresh.TokenURL != xaiTokenURL {
		t.Fatal("the Grok constants and the YAML differ")
	}
}
