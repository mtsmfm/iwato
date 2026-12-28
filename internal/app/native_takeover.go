package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (n *Native) openShellDir() string { return filepath.Join(filepath.Dir(n.dir), "openshell") }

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
	if err := n.takeProviders(ctx); err != nil {
		return err
	}
	if err := n.removeOpenShell(ctx); err != nil {
		return err
	}
	log.Print("OpenShell was replaced: each sandbox is made again with its home at its next start, and the providers need their values or sign-ins again")
	return os.RemoveAll(old)
}

// takeProviders takes the providers over without their secrets, which only
// OpenShell's gateway had.
func (n *Native) takeProviders(ctx context.Context) error {
	dir := filepath.Dir(n.dir)
	file := filepath.Join(dir, providerListFile)
	b, err := os.ReadFile(file)
	var list []ProviderInfo
	switch {
	case errors.Is(err, os.ErrNotExist):
		// The version with OpenShell before this one did not write it yet.
		if list, err = n.gatewayProviders(ctx); err != nil {
			return errCodeEn("takeover_no_providers", map[string]any{"file": providerListFile, "folder": dir},
				"OpenShell からプロバイダーの一覧を読めませんでした。前の版の Iwato を起動し、準備が終わったら閉じて、すぐにこの版を起動してください (プロバイダーを引き継がないなら、中身が [] の "+providerListFile+" を "+dir+" に作ってください)",
				"could not read the list of the providers from OpenShell: start the version of Iwato before this one, close it once it is ready, and start this one right after (to go on without the providers, make "+providerListFile+" with [] in it in "+dir+")", err)
		}
		// An interrupted takeover goes on without the gateway.
		if b, err = json.Marshal(list); err == nil {
			err = writeProfileFile(file, b)
		}
	case err == nil:
		err = json.Unmarshal(b, &list)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", providerListFile, err)
	}
	return n.rec.change(func(k *kept) error {
		for _, p := range list {
			if _, ok := k.Providers[p.Name]; !ok {
				k.Providers[p.Name] = keptProvider{Profile: providerBase(p), Config: p.Config, CreatedAt: p.CreatedAt}
			}
		}
		return nil
	})
}

// gatewayProviders asks OpenShell's CLI in the gateway's container. A stopped
// gateway is started first; with WSLc that fails, as it waits for the driver that
// only the earlier versions run.
func (n *Native) gatewayProviders(ctx context.Context) ([]ProviderInfo, error) {
	gateway := n.e.config.prefix() + "-gateway"
	d, err := n.e.inspect(ctx, "container", gateway)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, fmt.Errorf("no container %s", gateway)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	started := false
	if running, _ := obj(d["State"])["Running"].(bool); !running {
		if _, err := n.e.run(ctx, "container", "start", gateway); err != nil {
			return nil, err
		}
		started = true
	}
	list, token := []ProviderInfo{}, ""
	for {
		a := []string{"container", "exec", gateway, "openshell", "provider", "list", "--output", "json"}
		if token != "" {
			a = append(a, "--page-token", token)
		}
		out, err := n.e.run(ctx, a...)
		if err != nil && started && sleepCtx(ctx, time.Second) {
			continue
		}
		var page struct {
			Providers []struct{ Name, Type string }
			Next      string `json:"next_page_token"`
		}
		if err == nil {
			err = json.Unmarshal(out, &page)
		}
		if err != nil {
			return nil, err
		}
		for _, p := range page.Providers {
			list = append(list, ProviderInfo{Name: p.Name, Profile: p.Type, CreatedAt: time.Now()})
		}
		if token = page.Next; token == "" {
			return list, nil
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
