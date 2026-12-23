package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchAgentLogo(t *testing.T) {
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"/>`
	page := ""
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(page)) })
	mux.HandleFunc("/a/icon.svg", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(svg)) })
	mux.HandleFunc("/html.svg", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) })
	mux.HandleFunc("/big.svg", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(svg + strings.Repeat(" ", agentLogoLimit)))
	})
	mux.Handle("/away.svg", http.RedirectHandler("http://example.invalid/a.svg", http.StatusFound))
	ts := httptest.NewServer(mux)
	defer ts.Close()
	for _, c := range []struct {
		path, page string
		ok         bool
	}{
		{"/a/icon.svg", "", true},
		{"/", `<link rel="stylesheet" href="/x.svg"/><link rel="icon" href="/a/icon.svg" type="image/svg+xml"/>`, true},
		{"/", `<link rel="icon" href="https://example.invalid/icon.svg"/>`, false},
		{"/", `<link rel="icon" href="/icon.png"/>`, false},
		{"/html.svg", "", false},
		{"/big.svg", "", false},
		{"/away.svg", "", false},
	} {
		page = c.page
		b, err := fetchAgentLogo(context.Background(), ts.URL+c.path)
		if (err == nil) != c.ok || c.ok && string(b) != svg {
			t.Errorf("%s %s: %q %v", c.path, c.page, b, err)
		}
	}
}

func TestAgentLogosKeepWhatFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-logos.json")
	a := newAgentLogos(path)
	a.fetch = func(context.Context, string) ([]byte, error) { return []byte("<svg/>"), nil }
	if failed, err := a.update(context.Background()); err != nil || len(failed) != 0 {
		t.Fatal(failed, err)
	}
	a = newAgentLogos(path)
	a.fetch = func(context.Context, string) ([]byte, error) { return nil, errors.New("offline") }
	failed, err := a.update(context.Background())
	if err != nil || len(failed) != len(agentLogoURLs) || len(newAgentLogos(path).logos) != len(agentLogoURLs) {
		t.Fatal(failed, err, a.logos)
	}
	if err := a.clear(); err != nil || len(newAgentLogos(path).logos) != 0 {
		t.Fatal(err)
	}
}
