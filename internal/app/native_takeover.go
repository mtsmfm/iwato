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
	if err := n.takeProviders(); err != nil {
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
func (n *Native) takeProviders() error {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(n.dir), providerListFile))
	if errors.Is(err, os.ErrNotExist) {
		dir := filepath.Dir(n.dir)
		return errCodeEn("takeover_no_providers", map[string]any{"file": providerListFile, "folder": dir},
			"更新の前に、OpenShell を使う最後の版の Iwato を 1 回起動してください。プロバイダーの一覧を "+dir+" の "+providerListFile+" に書き出します (プロバイダーを引き継がないなら、中身が [] のこのファイルを作ってください)",
			"first start the last version of Iwato that uses OpenShell once: it writes the list of the providers to "+providerListFile+" in "+dir+" (to go on without the providers, make this file with [] in it)", nil)
	}
	var list []ProviderInfo
	if err == nil {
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
