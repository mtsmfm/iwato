//go:build linux

package netd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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
	dir := t.TempDir()
	open := func() *grants { // a netd's
		g := testGrants(dir)
		g.client, g.now = ts.Client(), at.now
		return g
	}
	if n := testGrants(dir).now(); n != n.Round(0) {
		t.Error("the clock stands still while the PC sleeps")
	}
	a, b := open(), open() // b only reads
	a.setOwner(true)
	first := Grant{ID: "g", TokenURL: ts.URL, ClientID: "c", RefreshToken: "refresh-0", AccessToken: "access-0", ExpiresAt: at.now().Add(time.Hour), RefreshBefore: 300, MaxLifetime: 7200, Form: map[string]string{"resource": "r"}}
	if err := a.add(first); err != nil {
		t.Fatal(err)
	}
	if got := b.token("g"); got != "access-0" || ts.n != 0 {
		t.Fatal(got, ts.n)
	}

	// Expired while the PC slept: the first that needs it refreshes, once.
	at.pass(3 * time.Hour)
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if got := a.token("g"); got != "access-1" {
				t.Error(got)
			}
		})
	}
	wg.Wait()
	if want := (url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"refresh-0"}, "client_id": {"c"}, "resource": {"r"}}); ts.n != 1 || ts.form.Encode() != want.Encode() {
		t.Error(ts.n, ts.form)
	}

	// Handing it over again does not bring the used token back.
	if err := a.add(first); err != nil {
		t.Fatal(err)
	}
	if err := a.refresh("g", true); err != nil || a.token("g") != "access-2" || b.token("g") != "access-2" {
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
	if got := a.token("g"); got != "access-2" {
		t.Error("tried again at once:", got)
	}
	at.pass(refreshRetry)
	if got := a.token("g"); got != "access-3" || b.status()["g"].Failures != 0 {
		t.Error(got, b.status())
	}

	// The new tokens are used when they cannot be saved, and saved later.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := a.refresh("g", true); err == nil || a.token("g") != "access-4" {
		t.Error(err, a.token("g"))
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{b.refresh("g", true), b.add(first), b.forget("g")} {
		if !errors.Is(err, errNotOwner) || a.token("g") != "access-4" {
			t.Error(err, a.token("g"))
		}
	}
	if a.settle(false); b.token("g") != "access-4" {
		t.Error(b.token("g"))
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

// TestGrantsHandedOver: a token server that does not answer holds up its own
// grant only, and the next netd takes over once the answer is saved.
func TestGrantsHandedOver(t *testing.T) {
	asked, answer := make(chan bool), make(chan bool)
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- true
		<-answer
		fmt.Fprint(w, `{"access_token":"late","refresh_token":"new","expires_in":"3600"}`)
	}))
	defer slow.Close()
	ts := newTokenServer(t)
	dir := t.TempDir()
	begin := func() (g *grants, stop func()) {
		g = testGrants(dir)
		g.client = ts.Client() // httptest's servers share their certificate
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan bool)
		go func() {
			defer close(done)
			g.keep(ctx)
		}()
		return g, func() {
			cancel()
			<-done
		}
	}
	owns := func(g *grants) bool {
		for range 100 {
			if g.isOwner() {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	old, stopOld := begin()
	if !owns(old) {
		t.Fatal("the first is not the owner")
	}
	for id, u := range map[string]string{"slow": slow.URL, "g": ts.URL} {
		if err := old.add(Grant{ID: id, TokenURL: u, ClientID: "c", RefreshToken: "refresh-0"}); err != nil {
			t.Fatal(err)
		}
	}
	go old.token("slow")
	<-asked
	if got := old.token("g"); got != "access-1" {
		t.Error(got)
	}
	next, stopNext := begin()
	stopped := make(chan bool)
	go func() {
		stopOld()
		close(stopped)
	}()
	time.Sleep(300 * time.Millisecond)
	if next.isOwner() || next.token("g") != "access-1" {
		t.Error("took over too early, or cannot read")
	}
	answer <- true
	<-stopped
	if !owns(next) || !errors.Is(old.refresh("g", true), errNotOwner) {
		t.Error("did not take over")
	}
	if k, err := next.current("slow"); err != nil || k.RefreshToken != "new" || k.ExpiresAt.Sub(k.IssuedAt) != time.Hour {
		t.Error(k, err)
	}
	if err := next.refresh("g", true); err != nil || old.token("g") != "access-2" {
		t.Error(err, old.token("g"))
	}
	stopNext()
}

// TestGrantsBadDisk: a grant that is not saved is not taken for kept however
// often it is sent, and the lock is taken once it can be.
func TestGrantsBadDisk(t *testing.T) {
	dir := t.TempDir()
	mode := func(m os.FileMode) {
		t.Helper()
		if err := os.Chmod(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	mode(0o500)
	g := testGrants(dir)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan bool)
	go func() {
		defer close(done)
		g.keep(ctx)
	}()
	time.Sleep(50 * time.Millisecond)
	mode(0o700)
	for range 200 {
		if g.isOwner() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mode(0o500)
	n := Grant{ID: "g", TokenURL: "https://a.example", ClientID: "c", RefreshToken: "r", AccessToken: "a", ExpiresAt: g.now().Add(time.Hour)}
	for range 2 {
		if err := g.add(n); err == nil || errors.Is(err, errNotOwner) {
			t.Error("not saved:", err)
		}
	}
	mode(0o700)
	if err := g.add(n); err != nil {
		t.Error(err)
	}
	if k, err := testGrants(dir).current("g"); err != nil || k == nil || k.RefreshToken != "r" {
		t.Error(k, err)
	}
	stop()
	<-done
}

func TestGrantClientSecret(t *testing.T) {
	for _, basic := range []bool{false, true} {
		ts := newTokenServer(t)
		g := testGrants(t.TempDir())
		g.client = ts.Client()
		g.setOwner(true)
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
	if err := testGrants(t.TempDir()).add(Grant{ID: "g", TokenURL: "http://a.example", ClientID: "c", RefreshToken: "r"}); err == nil || errors.Is(err, errNotOwner) {
		t.Error("a token URL without TLS")
	}
}

func testGrants(dir string) *grants {
	g := newGrants(dir)
	g.vault = testVault()
	return g
}

// TestGrantsSealed: a volume shows no token, and says so when the key is another.
func TestGrantsSealed(t *testing.T) {
	g := testGrants(t.TempDir())
	g.setOwner(true)
	if err := g.add(Grant{ID: "g", TokenURL: "https://a.example", ClientID: "c", RefreshToken: "long-lived"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(g.path("g")); err != nil || strings.Contains(string(b), "long-lived") {
		t.Errorf("%s %v", b, err)
	}
	other := newGrants(g.dir)
	other.vault, _ = newVault([]byte(strings.Repeat("w", 32)))
	if k, err := other.current("g"); k != nil || err == nil {
		t.Error(k, err)
	}
	other.setOwner(true)
	if err := other.forget("g"); err != nil {
		t.Error("what cannot be read cannot be deleted:", err)
	}
	if k, err := other.current("g"); k != nil || err != nil {
		t.Error(k, err)
	}
}
