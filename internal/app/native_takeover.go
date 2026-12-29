package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"iwato/internal/policy"
)

func (n *Native) openShellDir() string { return filepath.Join(filepath.Dir(n.dir), "openshell") }

// takenOverFile, in OpenShell's folder, says that nothing more is to be read from
// OpenShell: an interrupted takeover goes on without it, as does an owner who
// makes the file.
const takenOverFile = "taken-over"

// takeOver replaces OpenShell, which earlier versions of Iwato ran the sandboxes
// with (ADR 0052): its containers go, and with them what the sandboxes had
// outside their homes. The homes, the policies and the settings stay. OpenShell's
// folder is there until all of it is done.
func (n *Native) takeOver(ctx context.Context) error {
	old := n.openShellDir()
	if _, err := os.Stat(old); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	n.report("native_replacing", nil, "OpenShell のコンテナを片付けています…")
	if err := n.takeRecords(ctx); err != nil {
		return err
	}
	if err := n.removeOpenShell(ctx); err != nil {
		return err
	}
	log.Print("OpenShell was replaced: each sandbox is made again with its home at its next start, and the providers need their values or sign-ins again")
	return os.RemoveAll(old)
}

// takeRecords takes over what only OpenShell's gateway can have: the providers,
// without their secrets, and the rules that Iwato's repositories do not have.
func (n *Native) takeRecords(ctx context.Context) error {
	taken := filepath.Join(n.openShellDir(), takenOverFile)
	_, err := os.Stat(taken)
	done := err == nil
	file := filepath.Join(filepath.Dir(n.dir), providerListFile)
	var list []ProviderInfo
	b, err := os.ReadFile(file)
	listed := err == nil
	if listed {
		err = json.Unmarshal(b, &list)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", providerListFile, err)
	}
	if !done {
		found, err := n.readGateway(ctx, !listed)
		if err != nil {
			return errCodeEn("takeover_unread", map[string]any{"file": takenOverFile, "folder": n.openShellDir()},
				"OpenShell からプロバイダーとポリシーを読めませんでした。前の版の Iwato を起動し、準備が終わったら閉じて、すぐにこの版を起動してください (読まずに進めるなら、空のファイル "+takenOverFile+" を "+n.openShellDir()+" に作ってください)",
				"could not read the providers and the policies from OpenShell: start the version of Iwato before this one, close it once it is ready, and start this one right after (to go on without them, make an empty file "+takenOverFile+" in "+n.openShellDir()+")", err)
		}
		list = append(list, found...)
	}
	if err := n.rec.change(func(k *kept) error {
		for _, p := range list {
			if _, ok := k.Providers[p.Name]; !ok {
				k.Providers[p.Name] = keptProvider{Profile: cmp.Or(legacyBase(p), p.Profile), Config: p.Config, CreatedAt: p.CreatedAt}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return os.WriteFile(taken, nil, 0o600)
}

// readGateway reads the policies into the repositories, and answers the providers
// when asked to. A stopped gateway is started first; with WSLc that fails, as it
// waits for the driver that only the earlier versions run.
func (n *Native) readGateway(ctx context.Context, providers bool) (list []ProviderInfo, err error) {
	prefix := n.e.config.prefix()
	d, err := n.e.inspect(ctx, "container", prefix+"-gateway")
	if err != nil {
		return nil, err
	}
	if d == nil {
		if state, err := n.e.inspect(ctx, "volume", prefix+"-state"); err != nil || state == nil {
			return nil, err // it never ran, or its data is gone too
		}
		return nil, fmt.Errorf("no container %s-gateway", prefix)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	g := gatewayCLI{e: n.e, container: prefix + "-gateway"}
	if running, _ := obj(d["State"])["Running"].(bool); !running {
		if _, err := n.e.run(ctx, "container", "start", g.container); err != nil {
			return nil, err
		}
		g.starting = time.Now().Add(time.Minute)
	}
	var sandboxes []string
	if err := g.pages(ctx, func(page gatewayPage) {
		for _, x := range page.Sandboxes {
			sandboxes = append(sandboxes, x.Name)
		}
	}, "sandbox", "list"); err != nil {
		return nil, err
	}
	for _, sb := range n.sandboxes() {
		if !slices.Contains(sandboxes, sb.Name) {
			continue // not made yet
		}
		if err := n.takePolicy(ctx, g, sb.Name); err != nil {
			return nil, fmt.Errorf("the policy of %s: %w", sb.Name, err)
		}
	}
	if providers {
		err = g.pages(ctx, func(page gatewayPage) {
			for _, p := range page.Providers {
				list = append(list, ProviderInfo{Name: p.Name, Profile: p.Type, CreatedAt: time.Now()})
			}
		}, "provider", "list")
	}
	return list, err
}

// takePolicy commits the sandbox's rules in OpenShell when its repository has
// other ones: they were changed with OpenShell's CLI, or before Iwato had
// repositories.
func (n *Native) takePolicy(ctx context.Context, g gatewayCLI, name string) error {
	var latest struct {
		Revisions []struct{ Version uint32 }
	}
	if err := g.ask(ctx, &latest, "policy", "list", name, "--page-size", "1"); err != nil {
		return err
	}
	if len(latest.Revisions) == 0 {
		return nil
	}
	var rev struct {
		Provenance map[string]string
		Policy     json.RawMessage
	}
	if err := g.ask(ctx, &rev, "policy", "get", name, "--rev", fmt.Sprint(latest.Revisions[0].Version), "--base"); err != nil {
		return err
	}
	cur, err := n.stored(name)
	if err != nil {
		return err
	}
	if cur.version > 0 && rev.Provenance["iwato/commit"] == cur.head.String() {
		return nil
	}
	rules, err := decodeStoreRules(rev.Policy)
	if err != nil {
		return err
	}
	// The CLI does not say which ones are approved proposals, whose private
	// addresses stay closed.
	marked := func(r policy.Rule) policy.Rule {
		r = cloneRule(r)
		for i := range r.Endpoints {
			r.Endpoints[i].AdvisorProposed = true
		}
		return r
	}
	same := cur.version > 0 && len(rules) == len(cur.rules)
	for k, r := range rules {
		had, ok := cur.rules[k]
		if ok && rulesKey(map[string]policy.Rule{k: marked(had)}) == rulesKey(map[string]policy.Rule{k: marked(r)}) {
			rules[k] = had
			continue
		}
		rules[k], same = marked(r), false
	}
	if same {
		return nil
	}
	if cur.repo == nil {
		if cur.repo, err = n.store.open(name, true); err != nil {
			return err
		}
	}
	content, err := encodeStorePolicy(&policy.SandboxPolicy{Version: 1, NetworkPolicies: rules})
	if err != nil {
		return err
	}
	c, err := n.store.write(cur.repo, content, cur.head, commitMessage("import", "Import the policy from OpenShell"))
	if err != nil {
		return err
	}
	return n.store.advance(cur.repo, cur.head, c)
}

// gatewayCLI is OpenShell's CLI in the gateway's container.
type gatewayCLI struct {
	e         *Engine
	container string
	starting  time.Time // until when the gateway may not answer yet
}

type gatewayPage struct {
	Providers []struct{ Name, Type string }
	Sandboxes []struct{ Name string }
	Next      string `json:"next_page_token"`
}

func (g gatewayCLI) ask(ctx context.Context, v any, args ...string) error {
	a := append([]string{"container", "exec", g.container, "openshell"}, append(args, "--output", "json")...)
	out, err := g.e.run(ctx, a...)
	for err != nil && time.Now().Before(g.starting) && sleepCtx(ctx, time.Second) {
		out, err = g.e.run(ctx, a...)
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(out, v)
}

func (g gatewayCLI) pages(ctx context.Context, f func(gatewayPage), args ...string) error {
	for token := ""; ; {
		a := args
		if token != "" {
			a = append(slices.Clone(args), "--page-token", token)
		}
		var page gatewayPage
		if err := g.ask(ctx, &page, a...); err != nil {
			return err
		}
		f(page)
		if token = page.Next; token == "" {
			return nil
		}
	}
}

func (n *Native) removeOpenShell(ctx context.Context) error {
	prefix := n.e.config.prefix()
	// The gateway first: it starts the sandboxes' containers.
	gateway := prefix + "-gateway"
	d, err := n.e.inspect(ctx, "container", gateway)
	if err != nil {
		return err
	}
	image := ""
	if d != nil {
		for _, l := range []map[string]any{obj(d["Labels"]), obj(obj(d["Config"])["Labels"])} {
			if v := val(l["iwato.gateway.image"]); v != "" {
				image = v
			}
		}
		if image == "" {
			return fmt.Errorf("the container %s is not Iwato's", gateway)
		}
		if _, err := n.e.run(ctx, "container", "remove", "--force", gateway); err != nil {
			return err
		}
		if _, err := n.e.run(ctx, "image", "remove", image); err != nil {
			log.Printf("OpenShell's gateway image is left: %v", english(err))
		}
	}
	filters := []string{"--filter", "label=openshell.ai/managed-by=openshell", "--filter", "label=openshell.ai/sandbox-namespace=" + n.e.config.Namespace}
	for _, kind := range [][]string{{"container", "list", "--all", "--quiet", "--no-trunc"}, {"volume", "list", "--quiet"}} {
		out, err := n.e.run(ctx, append(kind, filters...)...)
		if err != nil {
			return err
		}
		for _, id := range strings.Fields(string(out)) {
			a := []string{kind[0], "remove", id}
			if kind[0] == "container" {
				a = []string{kind[0], "remove", "--force", id}
			}
			if _, err := n.e.run(ctx, a...); err != nil {
				if left, ierr := n.e.inspect(ctx, kind[0], id); left != nil || ierr != nil {
					return err
				}
			}
		}
	}
	for _, r := range [][2]string{{"volume", prefix + "-state"}, {"network", prefix}} {
		found, err := n.e.inspect(ctx, r[0], r[1])
		if err == nil && found != nil {
			_, err = n.e.run(ctx, r[0], "remove", r[1])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ownAddresses are where this Iwato listens: no sandbox reaches it, whatever its
// policy allows.
func (s *Server) ownAddresses() []netip.AddrPort {
	own, err := netip.ParseAddrPort(s.host)
	if err != nil {
		return nil
	}
	out := []netip.AddrPort{own}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil {
			out = append(out, netip.AddrPortFrom(p.Addr().Unmap(), own.Port()))
		}
	}
	for _, g := range hostGateways {
		if a, err := netip.ParseAddr(g); err == nil {
			out = append(out, netip.AddrPortFrom(a, own.Port()))
		}
	}
	return out
}
