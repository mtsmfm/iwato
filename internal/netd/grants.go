//go:build linux

package netd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sys/unix"
)

const (
	refreshWait     = 20 * time.Second
	refreshEvery    = 30 * time.Second // looks for those that are due: timers stand still while the PC sleeps
	refreshRetry    = 30 * time.Second // doubled with each failure
	refreshRetryMax = 10 * time.Minute
	defaultLifetime = time.Hour
	maxTokenAnswer  = 1 << 20
)

// Grant is an OAuth authorization that netd keeps refreshed. Iwato hands it
// over once, with an ID it uses for no other, and keeps no copy.
type Grant struct {
	ID           string            `json:"id"`
	TokenURL     string            `json:"token_url"`
	ClientID     string            `json:"client_id"`
	ClientSecret string            `json:"client_secret,omitempty"`
	BasicAuth    bool              `json:"basic_auth,omitempty"` // client_secret_basic, not client_secret_post
	Form         map[string]string `json:"form,omitempty"`       // more of the request, such as resource

	RefreshToken  string    `json:"refresh_token"`
	AccessToken   string    `json:"access_token"`
	ExpiresAt     time.Time `json:"expires_at"`
	RefreshBefore int       `json:"refresh_before,omitempty"` // seconds
	MaxLifetime   int       `json:"max_lifetime,omitempty"`   // seconds
}

// GrantStatus is a grant's state without its values.
type GrantStatus struct {
	ExpiresAt   time.Time `json:"expires_at"`
	RefreshedAt time.Time `json:"refreshed_at"`
	RetryAt     time.Time `json:"retry_at"`
	Failure     string    `json:"failure,omitempty"` // of the last try
	Failures    int       `json:"failures,omitempty"`
	Reauthorize bool      `json:"reauthorize,omitempty"` // the server takes the grant no more
}

type keptGrant struct {
	Grant
	IssuedAt    time.Time `json:"issued_at"`
	RefreshedAt time.Time `json:"refreshed_at"`
	RetryAt     time.Time `json:"retry_at"`
	Failure     string    `json:"failure,omitempty"`
	Failures    int       `json:"failures,omitempty"`
	Reauthorize bool      `json:"reauthorize,omitempty"`
}

// due: servers may take a refresh token only once, so a grant is not refreshed
// more often than half its access token's life.
func (g keptGrant) due(now time.Time) bool {
	early := min(time.Duration(g.RefreshBefore)*time.Second, g.ExpiresAt.Sub(g.IssuedAt)/2)
	return !g.Reauthorize && !now.Before(g.RetryAt) && !now.Before(g.ExpiresAt.Add(-early))
}

// grants are kept in a file of their own that all netds running share: a
// change is made under its lock and from what it has then, so that a refresh
// token is used once.
type grants struct {
	file   string
	client *http.Client
	now    func() time.Time

	changing sync.Mutex // before the lock, which takes a thread while waiting

	mu      sync.Mutex
	byID    map[string]keptGrant // replaced, not changed
	read    fs.FileInfo          // the file byID is from
	unsaved bool
}

func newGrants(file string) *grants {
	return &grants{file: file, now: time.Now, client: &http.Client{
		Timeout:       refreshWait,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{}, ForceAttemptHTTP2: true, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// current is the grants as the file has them.
func (g *grants) current() (map[string]keptGrant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	info, err := os.Stat(g.file)
	if errors.Is(err, fs.ErrNotExist) && g.read == nil {
		return g.byID, nil
	}
	if err != nil {
		return g.byID, err
	}
	if g.read != nil && os.SameFile(info, g.read) && info.ModTime().Equal(g.read.ModTime()) {
		return g.byID, nil
	}
	b, err := os.ReadFile(g.file)
	if err != nil {
		return g.byID, err
	}
	var byID map[string]keptGrant
	if err := json.Unmarshal(b, &byID); err != nil {
		return g.byID, fmt.Errorf("%s is damaged", g.file) // the error could quote it
	}
	g.byID, g.read, g.unsaved = byID, info, false
	return byID, nil
}

// change lets f change a copy of the grants and keeps that when f says so.
func (g *grants) change(f func(map[string]keptGrant) bool) error {
	g.changing.Lock()
	defer g.changing.Unlock()
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(g.file), "grants.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	for err = unix.EINTR; err == unix.EINTR; {
		err = unix.Flock(int(lock.Fd()), unix.LOCK_EX)
	}
	if err != nil {
		return err
	}
	byID, err := g.current()
	if err != nil {
		return err
	}
	if byID = maps.Clone(byID); byID == nil {
		byID = map[string]keptGrant{}
	}
	changed := f(byID)
	g.mu.Lock()
	defer g.mu.Unlock()
	if !changed && !g.unsaved {
		return nil
	}
	// Used even when it cannot be saved: the server may have ended the old ones.
	g.byID, g.unsaved = byID, true
	b, err := json.Marshal(byID)
	if err != nil {
		return err
	}
	if err := save(g.file, b); err != nil {
		return err
	}
	info, err := os.Stat(g.file)
	if err != nil {
		return err
	}
	g.read, g.unsaved = info, false
	return nil
}

// add keeps a new grant. One it has already may have been refreshed since.
func (g *grants) add(n Grant) error {
	u, err := url.Parse(n.TokenURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return errors.New("the grant's token URL is not an https one")
	}
	if n.ID == "" || n.ClientID == "" || !isToken(n.RefreshToken) || n.AccessToken != "" && !isToken(n.AccessToken) {
		return errors.New("the grant is not complete")
	}
	return g.change(func(all map[string]keptGrant) bool {
		if _, ok := all[n.ID]; ok {
			return false
		}
		k := keptGrant{Grant: n, IssuedAt: g.now()}
		if n.AccessToken == "" || n.ExpiresAt.IsZero() {
			k.ExpiresAt = k.IssuedAt
		}
		all[n.ID] = k
		return true
	})
}

func (g *grants) forget(id string) error {
	return g.change(func(all map[string]keptGrant) bool {
		_, ok := all[id]
		delete(all, id)
		return ok
	})
}

// refresh gets a grant new tokens when it is due, or in any case.
func (g *grants) refresh(id string, anyway bool) error {
	var failed error
	err := g.change(func(all map[string]keptGrant) bool {
		k, ok := all[id]
		if !ok {
			failed = errors.New("no such grant")
			return false
		}
		if !anyway && !k.due(g.now()) {
			return false
		}
		if failed = g.renew(&k); failed != nil {
			k.Failure = failed.Error()
			k.Failures++
			k.RetryAt = g.now().Add(min(refreshRetry<<min(k.Failures-1, 10), refreshRetryMax))
			log.Printf("refreshing grant %s: %v", id, failed)
		}
		all[id] = k
		return true
	})
	return errors.Join(failed, err)
}

func (g *grants) renew(k *keptGrant) error {
	form := url.Values{}
	for name, v := range k.Form {
		form.Set(name, v)
	}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", k.RefreshToken)
	if !k.BasicAuth {
		form.Set("client_id", k.ClientID)
		if k.ClientSecret != "" {
			form.Set("client_secret", k.ClientSecret)
		}
	}
	r, err := http.NewRequest(http.MethodPost, k.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("the token URL is not valid")
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	if k.BasicAuth {
		r.SetBasicAuth(url.QueryEscape(k.ClientID), url.QueryEscape(k.ClientSecret))
	}
	res, err := g.client.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var t struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		ExpiresIn    float64 `json:"expires_in"`
		Error        any     `json:"error"`
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxTokenAnswer))
	if err != nil {
		return err
	}
	bad := json.Unmarshal(b, &t)
	if code, _ := t.Error.(string); res.StatusCode != http.StatusOK || code != "" {
		if strings.Trim(code, "abcdefghijklmnopqrstuvwxyz_") != "" || len(code) > 64 {
			code = ""
		}
		k.Reauthorize = code == "invalid_grant"
		return errors.New(strings.TrimSpace(fmt.Sprintf("HTTP %d %s", res.StatusCode, code)))
	}
	if bad != nil || !isToken(t.AccessToken) || t.RefreshToken != "" && !isToken(t.RefreshToken) {
		return errors.New("the token server's answer is not usable")
	}
	k.AccessToken = t.AccessToken
	if t.RefreshToken != "" {
		k.RefreshToken = t.RefreshToken
	}
	life := defaultLifetime
	if t.ExpiresIn >= 1 {
		life = time.Duration(min(t.ExpiresIn, 1e8)) * time.Second
	}
	if k.MaxLifetime > 0 {
		life = min(life, time.Duration(k.MaxLifetime)*time.Second)
	}
	k.IssuedAt = g.now()
	k.RefreshedAt, k.ExpiresAt = k.IssuedAt, k.IssuedAt.Add(life)
	k.RetryAt, k.Failure, k.Failures, k.Reauthorize = time.Time{}, "", 0, false
	return nil
}

func isToken(s string) bool { return s != "" && !strings.ContainsFunc(s, unicode.IsControl) }

// token is a grant's access token. One that has expired, as after the PC
// slept, is refreshed first.
func (g *grants) token(id string) string {
	all, err := g.current()
	if k, ok := all[id]; ok && !g.now().Before(k.ExpiresAt) && k.due(g.now()) {
		_ = g.refresh(id, false)
		all, err = g.current()
	}
	if err != nil {
		log.Printf("the grants: %v", err)
	}
	return all[id].AccessToken
}

func (g *grants) status() map[string]GrantStatus {
	all, _ := g.current()
	out := map[string]GrantStatus{}
	for id, k := range all {
		out[id] = GrantStatus{ExpiresAt: k.ExpiresAt, RefreshedAt: k.RefreshedAt, RetryAt: k.RetryAt, Failure: k.Failure, Failures: k.Failures, Reauthorize: k.Reauthorize}
	}
	return out
}

// keep refreshes the grants that are due until ctx ends.
func (g *grants) keep(ctx context.Context) {
	for {
		all, err := g.current()
		if err != nil {
			log.Printf("the grants: %v", err)
		}
		for id, k := range all {
			if ctx.Err() == nil && k.due(g.now()) {
				_ = g.refresh(id, false)
			}
		}
		g.mu.Lock()
		unsaved := g.unsaved
		g.mu.Unlock()
		if unsaved {
			if err := g.change(func(map[string]keptGrant) bool { return false }); err != nil {
				log.Printf("saving the grants: %v", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(refreshEvery):
		}
	}
}
