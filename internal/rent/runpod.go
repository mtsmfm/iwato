package rent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// RunPod rents pods (https://docs.runpod.io/api-reference-v2). They are
// containers at a fixed price. A pod whose program ends deletes itself, and
// stopAt stops one whose program does not end.
type RunPod struct{ api }

func NewRunPod(key string) *RunPod {
	return &RunPod{api{base: "https://api.runpod.io/v2", key: key}}
}

// runPodDisk is the price of a GB of container disk an hour ($0.10 a month).
const runPodDisk = 0.10 / 720

func (p *RunPod) Offers(ctx context.Context, n Need) ([]Offer, error) {
	disk := n.disk()
	available := url.Values{"include": {"AVAILABILITY"}, "product": {"POD"}}
	var out []Offer
	if !n.WantsGPU() {
		var l struct {
			CPUs []struct {
				ID, Name  string
				VCPU      struct{ Min, Max int }
				RAM       float64        `json:"ramGbPerVcpu"`
				Disk      int            `json:"maxContainerDiskGbPerVcpu"`
				Available string         `json:"availability"`
				Centers   []runPodCenter `json:"dataCenters"`
				Price     struct {
					Secure float64 `json:"securePerVcpu"`
				}
			}
		}
		if err := p.do(ctx, "GET", "/catalog/cpus", available, nil, nil, &l); err != nil {
			return nil, err
		}
		for _, c := range l.CPUs {
			if !stocked(c.Available) || c.Price.Secure <= 0 {
				continue
			}
			for v := 2; v <= c.VCPU.Max; v *= 2 {
				if v < max(c.VCPU.Min, n.CPUs) || float64(v)*c.RAM < float64(n.MemoryGiB) || v*c.Disk < disk {
					continue
				}
				out = append(out, byCountry(c.Centers, Offer{ID: "cpu/" + c.ID, Rate: Dollars(c.Price.Secure*float64(v) + runPodDisk*float64(disk)), CPUs: v, MemoryGiB: int(float64(v) * c.RAM), DiskGiB: disk, Known: Known{Tier: RunPodSecure, CPUModel: c.Name, Stock: strings.ToLower(c.Available)}})...)
				break
			}
		}
		return cheapest(n, out), nil
	}
	count := max(n.GPUs, 1)
	available.Set("count", strconv.Itoa(count))
	available.Set("minCudaVersion", MinCUDA)
	available.Set("minRamPerGpu", strconv.Itoa(each(n.MemoryGiB, count)))
	available.Set("minVcpuCountPerGpu", strconv.Itoa(each(n.CPUs, count)))
	for _, cloud := range []string{"COMMUNITY", "SECURE"} { // the stock is told for one at a time
		available.Set("cloud", cloud)
		var l struct {
			GPUs []struct {
				ID, Name, Manufacturer string
				// The least of the machines that have it, for all GPUs together. Rent
				// asks for a whole number for each.
				CPUs      int `json:"minVcpuCount"`
				RAM       int `json:"minRam"`
				Memory    int
				Available string         `json:"availability"`
				Centers   []runPodCenter `json:"dataCenters"`
				Price     struct{ Secure, Community float64 }
			}
		}
		if err := p.do(ctx, "GET", "/catalog/gpus", available, nil, nil, &l); err != nil {
			return nil, err
		}
		for _, g := range l.GPUs {
			price := g.Price.Secure
			if cloud == "COMMUNITY" {
				price = g.Price.Community
			}
			if price > 0 && g.Manufacturer == "NVIDIA" && stocked(g.Available) && g.Memory >= n.GPUMemory && isModel(g.Name, n.GPUModel) {
				out = append(out, byCountry(g.Centers, Offer{ID: cloud + "/" + g.ID, Rate: Dollars(price*float64(count) + runPodDisk*float64(disk)),
					CPUs: max(n.CPUs, g.CPUs/count*count), MemoryGiB: max(n.MemoryGiB, g.RAM/count*count), DiskGiB: disk, GPUs: count, GPUMemory: g.Memory, GPUModel: g.Name, Known: Known{Tier: "runpod/" + strings.ToLower(cloud), Stock: strings.ToLower(g.Available)}})...)
			}
		}
	}
	return cheapest(n, out), nil
}

var stocks = []string{"", "low", "medium", "high"}

type runPodCenter struct {
	ID        string
	Available string `json:"availability"`
}

// country reads the ids: US-KS-2, CA-MTL-1, but EU-RO-1 and AP-JP-1.
func (c runPodCenter) country() string {
	parts := strings.Split(c.ID, "-")
	if slices.Contains([]string{"EU", "EUR", "AP", "OC", "SEA", "SA", "AF", "ME"}, parts[0]) && len(parts) > 1 {
		parts = parts[1:]
	}
	if isCountry(parts[0]) {
		return parts[0]
	}
	return ""
}

// byCountry is the offer in each country that has it, or o where none is told.
func byCountry(centers []runPodCenter, o Offer) (out []Offer) {
	o.Kind = true
	for _, c := range centers {
		if !stocked(c.Available) || c.country() == "" {
			continue
		}
		i := slices.IndexFunc(out, func(o Offer) bool { return o.Country == c.country() })
		if i < 0 {
			i = len(out)
			o.Country, o.Known.Stock = c.country(), ""
			out = append(out, o)
		}
		if s := strings.ToLower(c.Available); slices.Index(stocks, s) > slices.Index(stocks, out[i].Known.Stock) {
			out[i].Known.Stock = s
		}
		out[i].Places = append(out[i].Places, c.ID)
	}
	if len(out) == 0 {
		return []Offer{o}
	}
	return out
}

// each is what one of the GPUs' share must be.
func each(n, gpus int) int { return max(1, (n+gpus-1)/gpus) }

func stocked(s string) bool { return s != "" && s != "NONE" }

func (p *RunPod) Rent(ctx context.Context, o Order) (string, error) {
	cloud, id, _ := strings.Cut(o.Offer.ID, "/")
	q := map[string]any{
		"name": o.Tag, "image": o.Image, "cmd": o.Args, "env": o.Env, "disk": o.Offer.DiskGiB,
		"ports":    []string{fmt.Sprintf("%d/tcp", o.Port)},
		"stopAt":   o.Lease.UTC().Format(time.RFC3339),
		"restarts": map[string]any{"policy": "NEVER", "terminateOnExit": true},
	}
	if len(o.Offer.Places) > 0 {
		q["dataCenterIds"] = o.Offer.Places
	}
	if cloud == "cpu" {
		q["cpu"] = map[string]any{"id": id, "vcpuCount": o.Offer.CPUs}
	} else {
		q["cloud"] = cloud
		q["gpu"] = map[string]any{"id": id, "count": o.Offer.GPUs, "minCudaVersion": MinCUDA, "minRamPerGpu": each(o.Offer.MemoryGiB, o.Offer.GPUs), "minVcpuCountPerGpu": each(o.Offer.CPUs, o.Offer.GPUs)}
	}
	var pod struct{ ID string }
	// The same key makes no second pod for a day.
	if err := p.do(ctx, "POST", "/pods", nil, http.Header{"Idempotency-Key": {o.Tag}}, q, &pod); err != nil {
		return "", err
	}
	if pod.ID == "" {
		return "", errors.New("the answer has no pod")
	}
	return pod.ID, nil
}

func (p *RunPod) List(ctx context.Context, prefix string) ([]Machine, error) {
	var out []Machine
	for cursor := ""; ; {
		q := url.Values{}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var l struct {
			Pods []struct {
				ID, Name, Status string
				Cost             float64
			}
			Pagination struct{ NextCursor string }
		}
		if err := p.do(ctx, "GET", "/pods", q, nil, nil, &l); err != nil {
			return nil, err
		}
		for _, d := range l.Pods {
			if !strings.HasPrefix(d.Name, prefix) || d.Status == "TERMINATED" {
				continue
			}
			m := Machine{ID: d.ID, Tag: d.Name, Rate: Dollars(d.Cost), State: Stopped}
			switch d.Status {
			case "PROVISIONING", "STARTING":
				m.State = Preparing
			case "RUNNING":
				m.State = Running
			}
			if m.State == Running {
				m.Address = p.address(ctx, d.ID)
			}
			out = append(out, m)
		}
		if cursor = l.Pagination.NextCursor; cursor == "" {
			return out, nil
		}
	}
}

// address is a pod's published port, which the list leaves out: none while it
// is not known. The next list asks again.
func (p *RunPod) address(ctx context.Context, id string) (a netip.AddrPort) {
	var pod struct {
		Runtime *struct {
			Ports []struct {
				Public *uint16
				Type   string
				IP     *string
			}
		}
	}
	if err := p.do(ctx, "GET", "/pods/"+url.PathEscape(id), nil, nil, nil, &pod); err != nil || pod.Runtime == nil {
		return a
	}
	for _, t := range pod.Runtime.Ports {
		if t.Type == "tcp" && t.Public != nil && t.IP != nil {
			a = address(*t.IP, *t.Public)
		}
	}
	return a
}

// address is the published port, when it is on a public address.
func address(ip string, port uint16) netip.AddrPort {
	a, err := netip.ParseAddr(ip)
	a = a.Unmap()
	if err != nil || port == 0 || !a.IsGlobalUnicast() || a.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(a) {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(a, port)
}

func (p *RunPod) Keep(ctx context.Context, id string, until time.Time) error {
	return p.do(ctx, "PATCH", "/pods/"+url.PathEscape(id), nil, nil, map[string]string{"stopAt": until.UTC().Format(time.RFC3339)}, nil)
}

func (p *RunPod) End(ctx context.Context, id string) error {
	if err := p.do(ctx, "DELETE", "/pods/"+url.PathEscape(id), nil, nil, nil, nil); err != nil && !gone(err) {
		return err
	}
	return nil
}
