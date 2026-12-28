package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestKeepProviderList(t *testing.T) {
	dir := t.TempDir()
	o := &OpenShell{dir: filepath.Join(dir, "openshell")}
	file := filepath.Join(dir, providerListFile)
	list := []ProviderInfo{{Name: "gh", Profile: githubProfileID, Keys: []string{"GH_TOKEN"}, Config: map[string]string{"a": "b"}, CreatedAt: time.Unix(1, 0).UTC()}}
	for _, want := range [][]ProviderInfo{list, append(list, ProviderInfo{Name: "x"}), nil} {
		o.keepProviderList(want)
		b, err := os.ReadFile(file)
		var got []ProviderInfo
		if err != nil || json.Unmarshal(b, &got) != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%v %s", err, b)
		}
	}
	before, _ := os.Stat(file)
	o.keepProviderList(nil)
	if after, _ := os.Stat(file); !os.SameFile(before, after) {
		t.Error("written again without a change")
	}
}
