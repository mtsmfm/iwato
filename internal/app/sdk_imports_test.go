package app

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// legacySDKGoAppFiles are the non-test files in internal/app that still import
// github.com/ai-openshell/sdk-go directly while Phase 1-3 of ADR 0052 replaces
// OpenShell. This list may only shrink: remove entries as files move to
// internal/policy or are deleted with OpenShell.
var legacySDKGoAppFiles = []string{
	"internal/app/credential_conflicts.go",
	"internal/app/endpoint_ambiguity.go",
	"internal/app/fake.go",
	"internal/app/fake_policy.go",
	"internal/app/fake_providers.go",
	"internal/app/open_network.go",
	"internal/app/openshell.go",
	"internal/app/openshell_audit.go",
	"internal/app/openshell_draft.go",
	"internal/app/openshell_policy.go",
	"internal/app/openshell_policy_lists.go",
	"internal/app/openshell_policy_store.go",
	"internal/app/openshell_proposals.go",
	"internal/app/openshell_providers.go",
	"internal/app/policy_prediction.go",
	"internal/app/policy_reads.go",
	"internal/app/policy_yaml.go",
	"internal/app/presets_apply.go",
	"internal/app/proposal_guard.go",
	"internal/app/providers.go",
	"internal/app/providers_custom.go",
	"internal/app/providers_names.go",
	"internal/app/providers_profiles.go",
	"internal/app/providers_registry.go",
	"internal/app/providers_yaml.go",
	"internal/app/recreate.go",
	"internal/app/term_env.go",
}

func TestSDKGoImportRatchet(t *testing.T) {
	const sdkPrefix = "github.com/ai-openshell/sdk-go"
	root := repoRoot()
	fset := token.NewFileSet()
	allowed := map[string]bool{}
	for _, f := range legacySDKGoAppFiles {
		allowed[f] = true
	}
	seen := map[string]bool{}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch rel {
			case ".git", "dist", "web":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		if strings.HasPrefix(rel, "internal/openshell/") || rel == "internal/policy/types.go" {
			return nil
		}
		af, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		importsSDK := false
		for _, imp := range af.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err == nil && (p == sdkPrefix || strings.HasPrefix(p, sdkPrefix+"/")) {
				importsSDK = true
				break
			}
		}
		if importsSDK {
			seen[rel] = true
			if !allowed[rel] {
				t.Errorf("%s imports %s; use iwato/internal/policy instead (ADR 0052)", rel, sdkPrefix)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var stale []string
	for _, f := range legacySDKGoAppFiles {
		if !seen[f] {
			stale = append(stale, f)
		}
	}
	if len(stale) > 0 {
		slices.Sort(stale)
		t.Errorf("remove migrated files from legacySDKGoAppFiles: %s", strings.Join(stale, ", "))
	}
}
