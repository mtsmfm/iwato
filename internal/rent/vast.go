package rent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Vast rents containers on Vast.ai (https://docs.vast.ai/api-reference), whose
// machines are many people's. An interruptible one is a bid: a higher one
// stops it. Nothing there ends a machine at a time: the worker deletes its own
// with the key Vast.ai gives each instance.
type Vast struct{ api }

func NewVast(key string) *Vast { return &Vast{api{base: "https://console.vast.ai", key: key}} }

const (
	// vastReliability is the least a machine's score may be.
	vastReliability = 0.98
	// vastBid is over the lowest bid, not to be stopped by the next one.
	vastBid = 1.2
	// vastOS is the oldest Ubuntu of a host: the isolation needs Linux 5.14.
	vastOS = "22.04"
	// vastTraffic is the most a GB in or out may cost, in dollars: each host
	// sets its price, and the budget counts it only for a need that says how much.
	vastTraffic = 0.005
)

func (v *Vast) Offers(ctx context.Context, n Need) ([]Offer, error) {
	disk := n.disk()
	is := func(op string, x any) map[string]any { return map[string]any{op: x} }
	q := map[string]any{
		"limit": 2000, "type": "ondemand", "order": [][]string{{"dph_total", "asc"}}, "allocated_storage": disk,
		"verified": is("eq", true), "rentable": is("eq", true), "rented": is("eq", false), "reliability": is("gte", vastReliability),
		"direct_port_count": is("gte", 1), "cpu_arch": is("eq", "amd64"), "disk_space": is("gte", disk),
		"cpu_cores_effective": is("gte", n.CPUs), "cpu_ram": is("gte", n.MemoryGiB*1024), "os_version": is("gte", vastOS),
	}
	if n.TrafficGB == 0 {
		q["inet_up_cost"], q["inet_down_cost"] = is("lte", vastTraffic), is("lte", vastTraffic)
	}
	if n.For > 0 {
		q["duration"] = is("gte", int(n.For.Seconds()))
	}
	if len(n.Tiers) > 0 && !slices.Contains(n.Tiers, VastVerified) {
		q["datacenter"] = is("eq", true)
	}
	if n.Interruptible {
		q["type"] = "bid"
	}
	where := map[string]any{}
	if len(n.Countries) > 0 {
		where["in"] = n.Countries
	}
	if len(n.NotCountries) > 0 {
		where["notin"] = n.NotCountries
	}
	if len(where) > 0 {
		q["geolocation"] = where
	}
	if n.WantsGPU() {
		q["cuda_max_good"] = is("gte", json.Number(MinCUDA))
		q["compute_cap"] = is("gte", 750)                                                   // Turing: PyTorch for CUDA 12.8 has nothing older
		q["num_gpus"], q["gpu_ram"] = is("eq", max(n.GPUs, 1)), is("gte", n.GPUMemory*1000) // sold as 24 GB: 24564 MB
	}
	var l struct {
		Offers []struct {
			ID      int64
			Machine int64   `json:"machine_id"`
			Total   float64 `json:"dph_total"`
			MinBid  float64 `json:"min_bid"`
			Storage float64 `json:"storage_total_cost"`
			CPUs    float64 `json:"cpu_cores_effective"`
			RAM     float64 `json:"cpu_ram"`
			GPUs    int     `json:"num_gpus"`
			GPU     string  `json:"gpu_name"`
			GPURAM  float64 `json:"gpu_ram"`
			Where   string  `json:"geolocation"` // "Japan, JP"
			Up      float64 `json:"inet_up_cost"`
			Down    float64 `json:"inet_down_cost"`
			CPU     string  `json:"cpu_name"`
			Score   float64 `json:"reliability2"`
			MbpsIn  float64 `json:"inet_down"`
			MbpsOut float64 `json:"inet_up"`
			Seconds float64 `json:"duration"`
			Hosting int     `json:"hosting_type"` // 1 is what the datacenter condition gives (undocumented)
		}
	}
	if err := v.do(ctx, "POST", "/api/v0/bundles", nil, nil, q, &l); err != nil {
		return nil, err
	}
	var out []Offer
	for _, o := range l.Offers {
		if !isModel(o.GPU, n.GPUModel) {
			continue
		}
		tier := VastVerified
		if o.Hosting == 1 {
			tier = VastDataCenter
		}
		f := Offer{ID: strconv.FormatInt(o.ID, 10), Rate: Dollars(o.Total), CPUs: int(o.CPUs), MemoryGiB: int(o.RAM / 1024), DiskGiB: disk,
			GPUs: o.GPUs, GPUMemory: int(math.Round(o.GPURAM / 1024)), GPUModel: o.GPU, Interruptible: n.Interruptible, Traffic: Dollars(max(o.Up, o.Down)),
			Known: Known{Tier: tier, CPUModel: short(o.CPU), Reliability: math.Round(o.Score*1000) / 1000, DownMbps: int(o.MbpsIn), UpMbps: int(o.MbpsOut), Hours: int(o.Seconds / 3600)}}
		if _, c, _ := strings.Cut(o.Where, ", "); isCountry(c) {
			f.Country = c
		}
		if o.Machine != 0 {
			f.Host = strconv.FormatInt(o.Machine, 10)
		}
		if n.Interruptible {
			f.Bid = Dollars(o.MinBid * vastBid)
			f.Rate = f.Bid + Dollars(o.Storage)
		}
		out = append(out, f)
	}
	return cheapest(n, out), nil
}

// Rent has no key against a second machine: an unclear outcome is looked up by
// the tag. An offer is rented once, too.
func (v *Vast) Rent(ctx context.Context, o Order) (string, error) {
	env := fmt.Sprintf("-p %d:%d", o.Port, o.Port)
	for _, k := range slices.Sorted(maps.Keys(o.Env)) {
		if strings.ContainsFunc(k+o.Env[k], func(r rune) bool { return strings.ContainsRune(" \t\n'\"\\$`", r) }) {
			return "", fmt.Errorf("the variable %s cannot be sent", k) // the text is split as a shell's
		}
		env += " -e " + k + "=" + o.Env[k]
	}
	q := map[string]any{"image": o.Image, "label": o.Tag, "disk": o.Offer.DiskGiB, "runtype": "args", "args": o.Args, "env": env, "target_state": "running", "cancel_unavail": true}
	if o.Offer.Bid > 0 {
		q["price"] = float64(o.Offer.Bid) / 1e6
	}
	var r struct {
		Success bool
		ID      int64 `json:"new_contract"`
	}
	if err := v.do(ctx, "PUT", "/api/v0/asks/"+url.PathEscape(o.Offer.ID), nil, nil, q, &r); err != nil {
		return "", err
	}
	if !r.Success || r.ID == 0 {
		return "", errors.New("the answer has no instance")
	}
	return strconv.FormatInt(r.ID, 10), nil
}

func (v *Vast) List(ctx context.Context, prefix string) ([]Machine, error) {
	var out []Machine
	for after := ""; ; {
		q := url.Values{"limit": {"25"}}
		if after != "" {
			q.Set("after_token", after)
		}
		var l struct {
			Instances []struct {
				ID       int64
				Label    *string
				Actual   *string `json:"actual_status"`
				Intended string  `json:"intended_status"`
				Total    float64 `json:"dph_total"`
				Up       float64 `json:"inet_up_cost"`
				Down     float64 `json:"inet_down_cost"`
				IP       *string `json:"public_ipaddr"`
				Ports    map[string][]struct{ HostPort string }
			}
			Next *string `json:"next_token"`
		}
		if err := v.do(ctx, "GET", "/api/v1/instances/", q, nil, nil, &l); err != nil {
			return nil, err
		}
		for _, i := range l.Instances {
			if i.Label == nil || !strings.HasPrefix(*i.Label, prefix) {
				continue
			}
			m := Machine{ID: strconv.FormatInt(i.ID, 10), Tag: *i.Label, Rate: Dollars(i.Total), Traffic: Dollars(max(i.Up, i.Down)), State: Preparing}
			switch {
			// "offline" and "unknown" may pass: the host lost touch with Vast.ai.
			case i.Intended == "stopped" || i.Actual != nil && slices.Contains([]string{"exited", "stopped"}, *i.Actual):
				m.State = Stopped
			case i.Actual != nil && *i.Actual == "running":
				m.State = Running
			}
			for name, hosts := range i.Ports {
				if strings.HasSuffix(name, "/tcp") && len(hosts) > 0 && i.IP != nil {
					if port, err := strconv.ParseUint(hosts[0].HostPort, 10, 16); err == nil {
						m.Address = address(strings.TrimSpace(*i.IP), uint16(port))
					}
				}
			}
			out = append(out, m)
		}
		if l.Next == nil || *l.Next == "" {
			return out, nil
		}
		after = *l.Next
	}
}

// Keep has nothing to move on: the worker counts for itself.
func (v *Vast) Keep(context.Context, string, time.Time) error { return nil }

func (v *Vast) End(ctx context.Context, id string) error {
	var r struct{ Success bool }
	if err := v.do(ctx, "DELETE", "/api/v0/instances/"+url.PathEscape(id), nil, nil, nil, &r); err != nil {
		if gone(err) {
			return nil
		}
		return err
	}
	if !r.Success {
		return errors.New("the instance was not deleted")
	}
	return nil
}

// short keeps a name a name: the host may have a say in it, and agents read it.
func short(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	return string(r[:min(len(r), 48)])
}
