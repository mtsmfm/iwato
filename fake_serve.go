//go:build uitest

package main

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"os"
	"strings"
	"time"
)

func init() {
	fakeHooks = &fakeBackend{
		flags: fakeFlags,
		routes: func(s *Server, mux *http.ServeMux) {
			mux.HandleFunc("/fake/mcp/authorize", s.handleFakeAuthorize)
			mux.HandleFunc("/fake/xai/device", s.handleFakeDevice)
			mux.HandleFunc("/fake/codex/device", s.handleFakeDevice)
			mux.HandleFunc("/fake/claude/authorize", s.handleFakeCode)
			mux.HandleFunc("/fake/claude/code", s.handleFakeCode)
		},
		oauth:  func(_ *Server, origin string) oauthBackend { return fakeOAuth{origin: origin} },
		claude: func(_ *Server, origin string) codeBackend { return fakeCodeOAuth{origin: origin, service: "claude"} },
		xai: func(s *Server, origin string) deviceBackend {
			return fakeXAIBackend{d: s.fakeDevices(), origin: origin, service: "xai"}
		},
		codex: func(s *Server, origin string) deviceBackend {
			return fakeXAIBackend{d: s.fakeDevices(), origin: origin, service: "codex"}
		},
	}
}

func fakeFlags(f *flag.FlagSet) func() (*fakeRun, error) {
	fake := f.Bool("fake", false, "fake UI backend for the browser checks: does not run commands or sandboxes")
	engineDown := f.Bool("fake-engine-down", false, "with -fake: the engine check fails until the page checks again")
	latency := f.Duration("fake-latency", 0, "with -fake: added to the terminals' round trip")
	policy := f.String("fake-policy", "", "with -fake: a YAML file with network_policies, dev's current rules")
	gatewayLatency := f.Duration("fake-gateway-latency", 0, "with -fake: added to each gateway call")
	demo := f.Bool("fake-demo", false, "with -fake: for demo videos, without the fake's banner and greeting, proposals, update, outdated sandbox or Tailscale offer")
	agents := f.Bool("fake-agents", false, "with -fake: several sandboxes whose terminals run made-up agents (fake_agents.go)")
	return func() (*fakeRun, error) {
		if *engineDown && !*fake {
			return nil, errors.New("-fake-engine-down needs -fake")
		}
		if !*fake {
			return nil, nil
		}
		c := defaultConfig()
		dev := newSandbox("dev")
		dev.LegacyPersist = []string{"/sandbox/work"} // made before the image convention
		dev.Providers = []string{"github-personal"}   // fake_providers.go
		// With a GitHub provider made before ADR 0022 (its own profile).
		exp := newSandbox("experiment")
		exp.Providers = []string{"github-work"}
		exp.GPU = true // the resources show its GPU (fake_resources.go)
		c.Sandboxes = []Sandbox{dev, exp}
		c.MCPServers = fakeMCPServers(fakeMCPURL)
		d := NewFake()
		d.latency = *latency
		d.gatewayLatency = *gatewayLatency
		if *policy != "" {
			b, err := os.ReadFile(*policy)
			if err != nil {
				return nil, err
			}
			if d.seedPolicy, err = parsePolicyYAML(b); err != nil {
				return nil, err
			}
		}
		d.demo = *demo
		if *demo {
			// Tailscale set up (secret below): the page offers it otherwise.
			c.Ingress = &IngressConfig{Provider: providerTailscale, Tailscale: &TailscaleIngressConfig{Owners: []string{"me@github"}}}
		} else {
			d.oldRuntime, d.oldImage = map[string]bool{"dev": true}, map[string]bool{"dev": true}
		}
		if *agents {
			seedAgentSandboxes(&c)
		}
		d.seedVolumes(c)
		d.seedProviders()
		// A provider of a profile Iwato no longer offers (retiredProfiles).
		_ = d.CreateProvider(context.Background(), "antigravity-subscription", "iwato-antigravity-subscription", map[string]string{"ANTIGRAVITY_OAUTH_TOKEN": "x"}, nil)
		if *agents {
			d.startAgents()
		}
		return &fakeRun{config: c, rt: d, setup: func(s *Server) {
			// With -fake-engine-down the engine check fails until the
			// page checks again (fake_checks.go).
			s.checks = newFakeChecks(*engineDown)
			s.ingress.newProvider = newFakeIngressProvider
			s.hostChecks = newHostChecker(fakeHostLookups{})
			seedFakePresets()
			s.imageUpdates = &imageUpdates{src: newFakeImages()}
			s.update = newFakeUpdate()
			s.demo = *demo
			if *demo {
				s.update.current.Commit = strings.Repeat("2", 7) // edge's
				_ = s.ingress.setSecret("tskey" + "-client-fakedemo00000000")
			}
			go s.update.loop(s.ctx)
			s.autostart = &memoryAutostart{}
			s.agentLogos.fetch = func(_ context.Context, address string) ([]byte, error) {
				if strings.Contains(address, "grok") {
					return nil, errors.New("grok.com answered 403 Forbidden")
				}
				return []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="11" fill="#fff"/></svg>`), nil
			}
			// The subscriptions' usage as read: Claude and Gemini now, Codex an
			// older reading (no running sandbox has it signed in since).
			now := time.Now().UTC()
			s.usage.reports = map[string]usageReport{
				"claude": {Service: "claude", At: now.Add(-2 * time.Minute), Sandbox: "dev", Windows: []usageWindow{
					{Kind: "5h", Used: 62, ResetsAt: now.Add(108 * time.Minute)}, {Kind: "7d", Used: 24, ResetsAt: now.Add(75 * time.Hour)}, {Kind: "7d-model", Model: "Fable", Used: 41, ResetsAt: now.Add(75 * time.Hour)}}},
				"codex": {Service: "codex", At: now.Add(-40 * time.Minute), Sandbox: "dev", Code: "usage_no_cli", Windows: []usageWindow{
					{Kind: "5h", Used: 3, ResetsAt: now.Add(252 * time.Minute)}, {Kind: "7d", Used: 88, ResetsAt: now.Add(100 * time.Hour)}}},
				"gemini": {Service: "gemini", At: now.Add(-time.Minute), Sandbox: "dev", Windows: []usageWindow{
					{Kind: "5h", Used: 21, ResetsAt: now.Add(100 * time.Minute)}, {Kind: "7d", Used: 15, ResetsAt: now.Add(150 * time.Hour)},
					{Kind: "5h-model", Model: "Claude", Used: 30, ResetsAt: now.Add(4 * time.Hour)}, {Kind: "7d-model", Model: "Claude", Used: 8, ResetsAt: now.Add(140 * time.Hour)}}},
			}
			seedFakeUsageHistory(s, now)
		}}, nil
	}
}

// seedFakeUsageHistory makes up hourly readings for the seeded windows,
// from each window's start (and the week before it) to the reading, busier
// in the day.
func seedFakeUsageHistory(s *Server, now time.Time) {
	for _, r := range s.usage.reports {
		for _, w := range r.Windows {
			hours := windowHours(w.Kind)
			if hours == 0 || w.ResetsAt.IsZero() {
				continue
			}
			start := w.ResetsAt.Add(-time.Duration(hours) * time.Hour)
			run := func(from, to time.Time, end float64) {
				var steps []float64
				sum := 0.0
				for t := from; t.Before(to); t = t.Add(time.Hour) {
					v := 0.2
					if h := t.In(time.FixedZone("JST", 9*3600)).Hour(); h >= 9 && h < 21 {
						v = float64(1 + len(steps)*7%5)
					}
					steps, sum = append(steps, v), sum+v
				}
				acc := 0.0
				for i, v := range steps {
					acc += v / sum * end
					at := from.Add(time.Duration(i+1) * time.Hour)
					if at.After(to) {
						at = to
					}
					s.usage.history.add(usageReport{Service: r.Service, At: at, Windows: []usageWindow{{Kind: w.Kind, Model: w.Model, Used: acc, ResetsAt: from.Add(time.Duration(hours) * time.Hour)}}})
				}
			}
			if hours >= 24 {
				run(start.Add(-time.Duration(hours)*time.Hour), start, 70)
			}
			run(start, r.At, w.Used)
		}
	}
}
