package rent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Need is what the work needs; zero values ask for nothing.
type Need struct {
	CPUs      int    `json:"cpus,omitempty"`
	MemoryGiB int    `json:"memory_gib,omitempty"`
	DiskGiB   int    `json:"disk_gib,omitempty"`
	GPUs      int    `json:"gpus,omitempty"`
	GPUMemory int    `json:"gpu_memory_gib,omitempty"` // of each
	GPUModel  string `json:"gpu_model,omitempty"`      // a part of its name
	// Interruptible: the machine may be taken away at any time.
	Interruptible bool `json:"interruptible,omitempty"`
	// Countries are two capital letters each (ISO 3166-1). A machine whose
	// country is not known is in none of them, and may be in any of NotCountries.
	Countries    []string `json:"countries,omitempty"`
	NotCountries []string `json:"not_countries,omitempty"`
	Tiers        []string `json:"tiers,omitempty"`           // of Tiers
	MostHourly   float64  `json:"max_hourly_cost,omitempty"` // dollars
	// TrafficGB is what will be carried to and from the machine. With it, the
	// price of traffic counts toward the budget and may be any (ADR 0058).
	TrafficGB   float64 `json:"traffic_gb,omitempty"`
	MostTraffic float64 `json:"max_traffic_cost_per_gb,omitempty"` // dollars
	Source      string  `json:"source,omitempty"`
	// SetupGB is what the machine downloads before it is a worker.
	SetupGB float64 `json:"-"`
	// For is how long the machine must be offered.
	For time.Duration `json:"-"`
}

// Sound is whether the numbers are ones a machine could have.
func (n Need) Sound() bool {
	in := func(v, most int) bool { return v >= 0 && v <= most }
	return in(n.CPUs, 1024) && in(n.MemoryGiB, 1<<14) && in(n.DiskGiB, 1<<14) && in(n.GPUs, 64) && in(n.GPUMemory, 1<<10) && n.TrafficGB >= 0 && n.TrafficGB <= 1e5 && n.MostTraffic >= 0
}

// CountriesSound is whether the countries are codes: a name would match nothing.
func (n Need) CountriesSound() bool {
	return !slices.ContainsFunc(slices.Concat(n.Countries, n.NotCountries), func(c string) bool { return !isCountry(c) })
}

// The tiers are the sources' own classes (ADR 0057).
const (
	RunPodSecure    = "runpod/secure"
	RunPodCommunity = "runpod/community"
	VastDataCenter  = "vast/datacenter"
	VastVerified    = "vast/verified"
	ModalVM         = "modal/vm"
	ModalGVisor     = "modal/gvisor"
)

var Tiers = []string{RunPodSecure, RunPodCommunity, VastDataCenter, VastVerified, ModalVM, ModalGVisor}

// TiersSound is whether the tiers are ones there are.
func (n Need) TiersSound() bool {
	return !slices.ContainsFunc(n.Tiers, func(t string) bool { return !slices.Contains(Tiers, t) })
}

// isCountry knows the codes: leaving out "UK" would leave out nothing.
func isCountry(s string) bool { return slices.Contains(countries, s) }

var countries = strings.Fields("AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW")

// takes is what every source's offers are held to alike.
func (n Need) takes(o Offer) bool {
	switch {
	case o.Rate <= 0, n.MostHourly > 0 && o.Rate > Dollars(n.MostHourly), o.Traffic < 0, n.MostTraffic > 0 && o.Traffic > Dollars(n.MostTraffic):
		return false
	case len(n.Tiers) > 0 && !slices.Contains(n.Tiers, o.Known.Tier):
		return false
	case len(n.Countries) > 0 && !slices.Contains(n.Countries, o.Country):
		return false
	}
	return len(n.NotCountries) == 0 || o.Country != "" && !slices.Contains(n.NotCountries, o.Country)
}

// Cost is what the offer is expected to cost for the need.
func (n Need) Cost(o Offer) Money { return o.Rate.For(n.For) + o.traffic(n.TrafficGB, n.SetupGB) }

// trafficMargin is for what iwato-netd does not see of the traffic it counts:
// packets sent again, and their headers.
const trafficMargin = 1.2

// traffic is what the traffic costs when carried is counted, 0 when not.
func (o Offer) traffic(carried, setup float64) Money {
	if carried <= 0 {
		return 0
	}
	return Money(math.Ceil(float64(o.Traffic) * (carried*trafficMargin + setup)))
}

func (n Need) IsZero() bool { return reflect.DeepEqual(n, Need{}) }

// disk has room for the tools a worker starts with.
func (n Need) disk() int { return max(n.DiskGiB, 20) }

// MinCUDA is what a GPU machine's driver must support: the workers' images have it.
const MinCUDA = "12.8"

func (n Need) WantsGPU() bool { return n.GPUs > 0 || n.GPUMemory > 0 || n.GPUModel != "" }

// Offer is a machine that can be rented.
type Offer struct {
	ID            string   `json:"id"`             // the source's
	Host          string   `json:"host,omitempty"` // the machine it is on, where the source tells
	Country       string   `json:"country,omitempty"`
	Places        []string `json:"places,omitempty"`  // the source's data centers in that country, for Rent
	Kind          bool     `json:"kind,omitempty"`    // a kind of machine, not one alone
	Traffic       Money    `json:"traffic,omitempty"` // the most a GB in or out costs
	Rate          Money    `json:"rate"`              // the highest price of an hour, disk included
	CPUs          int      `json:"cpus"`
	MemoryGiB     int      `json:"memory_gib"`
	DiskGiB       int      `json:"disk_gib"`
	GPUs          int      `json:"gpus,omitempty"`
	GPUMemory     int      `json:"gpu_memory_gib,omitempty"`
	GPUModel      string   `json:"gpu_model,omitempty"`
	Interruptible bool     `json:"interruptible,omitempty"`
	Bid           Money    `json:"bid,omitempty"`
	Closed        bool     `json:"closed,omitempty"` // the source lets nothing out of it (worker.Config)
	Known         Known    `json:"known,omitzero"`
}

// Known is what helps to choose, where the source tells it.
type Known struct {
	Tier        string  `json:"tier,omitempty"`
	CPUModel    string  `json:"cpu_model,omitempty"`
	Reliability float64 `json:"reliability,omitempty"` // of 1
	// The line's speeds as the host states them, often far from the real ones.
	DownMbps int    `json:"advertised_down_mbps,omitempty"`
	UpMbps   int    `json:"advertised_up_mbps,omitempty"`
	Hours    int    `json:"hours_offered,omitempty"` // it can be rented for
	Stock    string `json:"stock,omitempty"`         // low, medium or high
}

// Order is what Rent asks for.
type Order struct {
	Tag   string // the rental's id
	Offer Offer
	Image string
	Args  []string // the command: the images have no entrypoint
	Env   map[string]string
	Port  uint16    // the TCP port to publish
	Lease time.Time // when the machine ends unless Keep moves it on, where the source can
}

type State string

const (
	Preparing State = "preparing"
	Running   State = "running"
	Stopped   State = "stopped" // no longer runs, but may still cost
)

// Machine is one at the provider.
type Machine struct {
	ID, Tag string
	State   State
	Address netip.AddrPort // of the published port, once known
	Rate    Money          // what it costs an hour, 0 when not told
	Traffic Money          // and a GB, the same
}

// Source is a provider with the owner's account.
type Source interface {
	// Offers fit the need, the cheapest first.
	Offers(context.Context, Need) ([]Offer, error)
	// Rent makes a machine. After an error that is not Refused it may exist.
	Rent(context.Context, Order) (id string, err error)
	// List has every machine whose tag starts with the prefix.
	List(ctx context.Context, prefix string) ([]Machine, error)
	// Keep moves on the time at which the machine ends by itself.
	Keep(ctx context.Context, id string, until time.Time) error
	// End deletes the machine; one that is gone is no error.
	End(ctx context.Context, id string) error
}

// Refused is a provider's no: nothing was made.
type Refused struct {
	Status int
	Text   string
}

func (e *Refused) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Text) }

func gone(err error) bool {
	var r *Refused
	return errors.As(err, &r) && (r.Status == http.StatusNotFound || r.Status == http.StatusGone)
}

// api is a provider's JSON API.
type api struct {
	base string
	key  string
	http *http.Client
}

const apiWait = 40 * time.Second

func (a api) do(ctx context.Context, method, path string, query url.Values, header http.Header, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, apiWait)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	q, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return err
	}
	for k, v := range header {
		q.Header[k] = v
	}
	q.Header.Set("Authorization", "Bearer "+a.key)
	if in != nil {
		q.Header.Set("Content-Type", "application/json")
	}
	client := *cmp.Or(a.http, http.DefaultClient)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	switch {
	case res.StatusCode >= 500:
		return fmt.Errorf("HTTP %d", res.StatusCode)
	case res.StatusCode >= 300:
		return &Refused{res.StatusCode, says(b)}
	case err != nil:
		return err
	case out == nil:
		return nil
	}
	return json.Unmarshal(b, out)
}

// says is the text of a provider's error, for the owner.
func says(b []byte) string {
	var e struct{ Detail, Msg, Error, Title string }
	_ = json.Unmarshal(b, &e)
	text := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, cmp.Or(e.Detail, e.Msg, e.Error, e.Title, "no reason given")))
	return string(text[:min(len(text), 300)])
}

func cheapest(n Need, offers []Offer) []Offer {
	offers = slices.DeleteFunc(offers, func(o Offer) bool { return !n.takes(o) })
	slices.SortStableFunc(offers, func(a, b Offer) int { return cmp.Compare(a.Rate, b.Rate) })
	return offers
}

// isModel compares GPU names as people write them: "rtx4090", "RTX 4090".
func isModel(name, asked string) bool {
	plain := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, s)
	}
	return strings.Contains(plain(name), plain(asked))
}
