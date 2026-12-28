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
	"slices"
	"strconv"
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

// grants keeps each grant in a file of its own that all netds running share: a
// change is made under the grant's lock and from what the file has then, so
// that a refresh token is used once.
type grants struct {
	dir    string
	client *http.Client
	now    func() time.Time

	mu  sync.Mutex
	all map[string]*heldGrant
}

type heldGrant struct {
	changing sync.Mutex // before the file's lock, which takes a thread while waiting

	// Under grants.mu:
	k       *keptGrant  // nil: none; replaced, not changed
	read    fs.FileInfo // of the file k is from
	unsaved bool
}

func newGrants(dir string) *grants {
	return &grants{dir: dir, all: map[string]*heldGrant{},
		now: func() time.Time { return time.Now().Round(0) }, // the monotonic clock stands still while the PC sleeps
		client: &http.Client{
			Timeout:       refreshWait,
			Transport:     &http.Transport{TLSClientConfig: &tls.Config{}, ForceAttemptHTTP2: true, DisableKeepAlives: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}}
}

func (g *grants) path(id string) string { return filepath.Join(g.dir, id+".json") }

func (g *grants) held(id string) *heldGrant {
	g.mu.Lock()
	defer g.mu.Unlock()
	h := g.all[id]
	if h == nil {
		h = &heldGrant{}
		g.all[id] = h
	}
	return h
}

// current is a grant as its file has it, nil when there is none.
func (g *grants) current(id string) (*keptGrant, error) {
	h := g.held(id)
	g.mu.Lock()
	defer g.mu.Unlock()
	info, err := os.Stat(g.path(id))
	if errors.Is(err, fs.ErrNotExist) && (h.read != nil || !h.unsaved) {
		h.k, h.read, h.unsaved = nil, nil, false // another netd may have deleted it
		return nil, nil
	}
	if h.unsaved || err == nil && h.read != nil && os.SameFile(info, h.read) && info.ModTime().Equal(h.read.ModTime()) {
		return h.k, nil
	}
	if err != nil {
		return h.k, err
	}
	b, err := os.ReadFile(g.path(id))
	if err != nil {
		return h.k, err
	}
	var k keptGrant
	if err := json.Unmarshal(b, &k); err != nil {
		return h.k, fmt.Errorf("the file of grant %s is damaged", id) // the error could quote it
	}
	h.k, h.read = &k, info
	return h.k, nil
}

// change keeps what f makes of a grant; nil deletes it, and the same leaves it.
func (g *grants) change(id string, f func(*keptGrant) *keptGrant) error {
	h := g.held(id)
	h.changing.Lock()
	defer h.changing.Unlock()
	lock, err := os.OpenFile(filepath.Join(g.dir, id+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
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
	was, err := g.current(id)
	if err != nil {
		return err
	}
	k := f(was)
	g.mu.Lock()
	defer g.mu.Unlock()
	if k == nil {
		err := os.Remove(g.path(id))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		h.k, h.read, h.unsaved = nil, nil, false
		_ = os.Remove(lock.Name()) // whoever waits for it finds no grant
		return nil
	}
	if k == was && !h.unsaved {
		return nil
	}
	// Used even when it cannot be saved: the server may have ended the old one.
	h.k, h.unsaved = k, true
	b, err := json.Marshal(k)
	if err != nil {
		return err
	}
	if err := save(g.path(id), b); err != nil {
		return err
	}
	info, err := os.Stat(g.path(id))
	if err != nil {
		return err
	}
	h.read, h.unsaved = info, false
	return nil
}

func isGrantID(s string) bool {
	return s != "" && len(s) <= 64 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") == ""
}

// add keeps a new grant. One it has already may have been refreshed since.
func (g *grants) add(n Grant) error {
	u, err := url.Parse(n.TokenURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return errors.New("the grant's token URL is not an https one")
	}
	if !isGrantID(n.ID) || n.ClientID == "" || !isToken(n.RefreshToken) || n.AccessToken != "" && !isToken(n.AccessToken) {
		return errors.New("the grant is not complete")
	}
	return g.change(n.ID, func(k *keptGrant) *keptGrant {
		if k == nil {
			k = &keptGrant{Grant: n, IssuedAt: g.now()}
			if n.AccessToken == "" || n.ExpiresAt.IsZero() {
				k.ExpiresAt = k.IssuedAt
			}
		}
		return k
	})
}

func (g *grants) forget(id string) error {
	if !isGrantID(id) {
		return errors.New("no such grant")
	}
	return g.change(id, func(*keptGrant) *keptGrant { return nil })
}

// refresh gets a grant new tokens when it is due, or in any case.
func (g *grants) refresh(id string, anyway bool) error {
	if !isGrantID(id) {
		return errors.New("no such grant")
	}
	var failed error
	err := g.change(id, func(was *keptGrant) *keptGrant {
		if was == nil {
			failed = errors.New("no such grant")
			return nil
		}
		if !anyway && !was.due(g.now()) {
			return was
		}
		k := *was
		if failed = g.renew(&k); failed != nil {
			k.Failure = failed.Error()
			k.Failures++
			k.RetryAt = g.now().Add(min(refreshRetry<<min(k.Failures-1, 10), refreshRetryMax))
			log.Printf("refreshing grant %s: %v", id, failed)
		}
		return &k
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
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    any    `json:"expires_in"` // some servers send a string
		Error        any    `json:"error"`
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
	if n, err := strconv.ParseFloat(fmt.Sprint(t.ExpiresIn), 64); err == nil && n >= 1 {
		life = time.Duration(min(n, 1e8)) * time.Second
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
	if !isGrantID(id) {
		return ""
	}
	k, err := g.current(id)
	if k != nil && !g.now().Before(k.ExpiresAt) && k.due(g.now()) {
		_ = g.refresh(id, false)
		k, err = g.current(id)
	}
	if err != nil {
		log.Printf("the grants: %v", err)
	}
	if k == nil {
		return ""
	}
	return k.AccessToken
}

// list is all grants there are.
func (g *grants) list() map[string]keptGrant {
	files, _ := filepath.Glob(g.path("*"))
	out := map[string]keptGrant{}
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		k, err := g.current(id)
		if err != nil {
			log.Printf("the grants: %v", err)
		}
		if k != nil {
			out[id] = *k
		}
	}
	return out
}

func (g *grants) status() map[string]GrantStatus {
	out := map[string]GrantStatus{}
	for id, k := range g.list() {
		out[id] = GrantStatus{ExpiresAt: k.ExpiresAt, RefreshedAt: k.RefreshedAt, RetryAt: k.RetryAt, Failure: k.Failure, Failures: k.Failures, Reauthorize: k.Reauthorize}
	}
	return out
}

// keep refreshes the grants that are due until ctx ends.
func (g *grants) keep(ctx context.Context) {
	for ctx.Err() == nil {
		var wg sync.WaitGroup // a server that does not answer holds up its own grants only
		for id, k := range g.list() {
			if k.due(g.now()) {
				wg.Go(func() { _ = g.refresh(id, false) })
			}
		}
		wg.Wait()
		g.settle()
		select {
		case <-ctx.Done():
		case <-time.After(refreshEvery):
		}
	}
}

// settle waits for the changes being made and saves what could not be.
func (g *grants) settle() {
	g.mu.Lock()
	ids := slices.Collect(maps.Keys(g.all))
	g.mu.Unlock()
	for _, id := range ids {
		h := g.held(id)
		h.changing.Lock()
		g.mu.Lock()
		unsaved := h.unsaved
		g.mu.Unlock()
		h.changing.Unlock()
		if unsaved {
			if err := g.change(id, func(k *keptGrant) *keptGrant { return k }); err != nil {
				log.Printf("saving grant %s: %v", id, err)
			}
		}
	}
}
