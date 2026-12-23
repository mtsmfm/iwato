package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The agents' logos (docs/adr/0048): Iwato ships none, only its own marks.
// When the owner asks, it takes the icon each agent's site shows in a
// browser's tab and keeps it, unchanged, in the config folder.

// agentLogoURLs are the icons by program (web/agents.js); one of a page
// (a path ending in "/") is the SVG icon the page links on its own host.
var agentLogoURLs = map[string]string{
	"claude": "https://claude.ai/favicon.svg",
	"codex":  "https://chatgpt.com/",
	"agy":    "https://antigravity.google/favicon.svg",
	"grok":   "https://grok.com/images/favicon.svg",
}

const (
	agentLogoLimit     = 64 << 10
	agentLogoPageLimit = 4 << 20
	agentLogoTimeout   = 20 * time.Second
)

var (
	linkTag  = regexp.MustCompile(`<link\b[^>]*>`)
	iconRel  = regexp.MustCompile(`\brel="(?:shortcut )?icon"`)
	iconHref = regexp.MustCompile(`\bhref="([^"]+\.svg)"`)
)

type agentLogos struct {
	path  string // "" keeps them in memory
	fetch func(ctx context.Context, address string) ([]byte, error)
	mu    sync.Mutex
	logos map[string]string // data: URLs by program
}

func newAgentLogos(path string) *agentLogos {
	a := &agentLogos{path: path, fetch: fetchAgentLogo, logos: map[string]string{}}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			var kept map[string]string
			if err := json.Unmarshal(b, &kept); err != nil {
				log.Printf("agent logos: %v", err)
			}
			for name, logo := range kept {
				if _, known := agentLogoURLs[name]; known {
					a.logos[name] = logo
				}
			}
		}
	}
	return a
}

func fetchAgentLogo(ctx context.Context, address string) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(u.Path, "/") {
		page, err := getSameHost(ctx, u, agentLogoPageLimit)
		if err != nil {
			return nil, err
		}
		href := ""
		for _, tag := range linkTag.FindAll(page, -1) {
			if m := iconHref.FindSubmatch(tag); m != nil && iconRel.Match(tag) {
				href = string(m[1])
				break
			}
		}
		icon, err := u.Parse(href)
		if href == "" || err != nil || icon.Scheme != u.Scheme || icon.Host != u.Host {
			return nil, errors.New("the page links no SVG icon of its own")
		}
		u = icon
	}
	b, err := getSameHost(ctx, u, agentLogoLimit)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(b), "<svg") {
		return nil, errors.New("not an SVG image")
	}
	return b, nil
}

func getSameHost(ctx context.Context, u *url.URL, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Iwato")
	c := &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Scheme != u.Scheme || r.URL.Host != u.Host {
			return errors.New("redirected elsewhere")
		}
		return nil
	}}
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s answered %s", u.Host, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("too large")
	}
	return b, err
}

// update fetches every logo; those that fail keep what was there. It
// returns why each failed.
func (a *agentLogos) update(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, agentLogoTimeout)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	got, failed := map[string]string{}, map[string]string{}
	for name, address := range agentLogoURLs {
		wg.Go(func() {
			b, err := a.fetch(ctx, address)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed[name] = err.Error()
				log.Printf("agent logo of %s: %v", name, err)
				return
			}
			got[name] = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(b)
		})
	}
	wg.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	next := map[string]string{}
	for name := range agentLogoURLs {
		if logo := got[name]; logo != "" {
			next[name] = logo
		} else if logo := a.logos[name]; logo != "" {
			next[name] = logo
		}
	}
	return failed, a.keep(next)
}

func (a *agentLogos) clear() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.path != "" {
		if err := os.Remove(a.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	a.logos = map[string]string{}
	return nil
}

// keep saves and takes next; a.mu is held.
func (a *agentLogos) keep(next map[string]string) error {
	if a.path != "" {
		b, err := json.Marshal(next)
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(a.path), ".agent-logos-*.json")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(b)
		if err = errors.Join(err, tmp.Close()); err != nil {
			return err
		}
		if err := os.Rename(tmp.Name(), a.path); err != nil {
			return err
		}
	}
	a.logos = next
	return nil
}

// handleAgentLogos: GET gives the logos the owner fetched, as data: URLs by
// program; POST fetches them, DELETE forgets them.
func (s *Server) handleAgentLogos(w http.ResponseWriter, r *http.Request) {
	failed := map[string]string{}
	var err error
	switch r.Method {
	case http.MethodGet:
		if !s.require(w, r, false) {
			return
		}
	case http.MethodPost, http.MethodDelete:
		if !s.require(w, r, true) {
			return
		}
		if r.Method == http.MethodPost {
			failed, err = s.agentLogos.update(r.Context())
		} else {
			err = s.agentLogos.clear()
		}
	default:
		fail(w, 405, "method not allowed")
		return
	}
	if err != nil {
		failCode(w, 500, "agent_logos_failed", map[string]any{"detail": err.Error()}, "ロゴを保存できません: "+err.Error())
		return
	}
	s.agentLogos.mu.Lock()
	logos := s.agentLogos.logos
	s.agentLogos.mu.Unlock()
	jsonResponse(w, 200, map[string]any{"logos": logos, "failed": failed})
}
