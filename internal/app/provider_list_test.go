package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestWriteProviderList(t *testing.T) {
	dir := t.TempDir()
	want := []ProviderInfo{{Name: "gh", Profile: githubProfileID, Keys: []string{"GH_TOKEN"}, Config: map[string]string{"a": "b"}, CreatedAt: time.Unix(1, 0).UTC()}, {Name: "x"}}
	if err := writeProviderList(dir, want); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, providerListFile))
	var got []ProviderInfo
	if err != nil || json.Unmarshal(b, &got) != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %s", err, b)
	}
}
