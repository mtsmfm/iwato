//go:build linux

package netd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// tokenServer takes each refresh token once.
type tokenServer struct {
	*httptest.Server
	mu    sync.Mutex
	n     int // the refresh token it takes next
	form  url.Values
	basic string
	fail  string // answered instead
}

func newTokenServer(t *testing.T) *tokenServer {
	ts := &tokenServer{}
	ts.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		ts.mu.Lock()
		defer ts.mu.Unlock()
		ts.form = r.PostForm
		u, p, _ := r.BasicAuth()
		ts.basic = u + ":" + p
		switch {
		case ts.fail != "":
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, ts.fail)
		case r.PostForm.Get("refresh_token") != fmt.Sprintf("refresh-%d", ts.n):
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
		default:
			ts.n++
			fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","expires_in":3600}`, ts.n, ts.n)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestGrants(t *testing.T) {
	ts := newTokenServer(t)
	at := &clock{t: time.Now()}
	file := filepath.Join(t.TempDir(), "grants.json")
	open := func() *grants { // a netd's
		g := newGrants(file)
		g.client, g.now = ts.Client(), at.now
		return g
	}
	a, b := open(), open()
	first := Grant{ID: "g", TokenURL: ts.URL, ClientID: "c", RefreshToken: "refresh-0", AccessToken: "access-0", ExpiresAt: at.now().Add(time.Hour), RefreshBefore: 300, MaxLifetime: 7200, Form: map[string]string{"resource": "r"}}
	if err := a.add(first); err != nil {
		t.Fatal(err)
	}
	if got := b.token("g"); got != "access-0" || ts.n != 0 {
		t.Fatal(got, ts.n)
	}

	// Expired while the PC slept: whoever needs it first refreshes, once.
	at.pass(3 * time.Hour)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if got := []*grants{a, b}[i%2].token("g"); got != "access-1" {
				t.Error(got)
			}
		})
	}
	wg.Wait()
	if want := (url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"refresh-0"}, "client_id": {"c"}, "resource": {"r"}}); ts.n != 1 || ts.form.Encode() != want.Encode() {
		t.Error(ts.n, ts.form)
	}

	// Handing it over again does not bring the used token back, nor does a restart.
	if err := b.add(first); err != nil {
		t.Fatal(err)
	}
	if err := open().refresh("g", true); err != nil || a.token("g") != "access-2" || b.token("g") != "access-2" {
		t.Error(err, a.token("g"), b.token("g"))
	}

	// A server that is down is asked less and less often, and the token stays.
	ts.fail = `{"error":"no: refresh-2"}`
	at.pass(2 * time.Hour)
	if got := a.token("g"); got != "access-2" {
		t.Error(got)
	}
	st := b.status()["g"]
	if st.Failures != 1 || st.Failure != "HTTP 503" || st.Reauthorize || !st.RetryAt.Equal(at.now().Add(refreshRetry)) {
		t.Errorf("%+v", st)
	}
	ts.fail = ""
	if got := b.token("g"); got != "access-2" {
		t.Error("tried again at once:", got)
	}
	at.pass(refreshRetry)
	if got := b.token("g"); got != "access-3" || a.status()["g"].Failures != 0 {
		t.Error(got, a.status())
	}

	// The new tokens are used when they cannot be saved, and saved later.
	dir := filepath.Dir(file)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := a.refresh("g", true); err == nil || a.token("g") != "access-4" {
		t.Error(err, a.token("g"))
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.change(func(map[string]keptGrant) bool { return false }); err != nil || b.token("g") != "access-4" {
		t.Error(err, b.token("g"))
	}

	// Ended by the owner at the service.
	ts.n = 100
	if err := a.refresh("g", true); err == nil || !b.status()["g"].Reauthorize {
		t.Error(err, b.status())
	}
	at.pass(24 * time.Hour)
	ts.form = nil
	if a.token("g"); ts.form != nil {
		t.Error("an ended grant is tried again")
	}
	if j, _ := json.Marshal(a.status()); strings.Contains(string(j), "access-") || strings.Contains(string(j), "refresh-") {
		t.Error("the status has values:", string(j))
	}
	if err := a.forget("g"); err != nil || len(b.status()) != 0 || b.token("g") != "" {
		t.Error(err, b.status())
	}
}

func TestGrantClientSecret(t *testing.T) {
	for _, basic := range []bool{false, true} {
		ts := newTokenServer(t)
		g := newGrants(filepath.Join(t.TempDir(), "grants.json"))
		g.client = ts.Client()
		if err := g.add(Grant{ID: "g", TokenURL: ts.URL, ClientID: "c", ClientSecret: "s:/", BasicAuth: basic, RefreshToken: "refresh-0"}); err != nil {
			t.Fatal(err)
		}
		if got := g.token("g"); got != "access-1" {
			t.Fatal(got)
		}
		if basic != (ts.basic == "c:s%3A%2F") || basic == ts.form.Has("client_secret") || basic == ts.form.Has("client_id") {
			t.Error(basic, ts.basic, ts.form)
		}
	}
	if err := newGrants(filepath.Join(t.TempDir(), "g")).add(Grant{ID: "g", TokenURL: "http://a.example", ClientID: "c", RefreshToken: "r"}); err == nil {
		t.Error("a token URL without TLS")
	}
}
