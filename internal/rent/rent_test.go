package rent

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBook(t *testing.T) {
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	b := Book{}.Copy()
	b.Budgets["box"] = Budget{Sources: map[string]Money{"vast": Dollars(12)}, Workers: 2, Longest: 8 * time.Hour}
	take := func(id string, rate float64, long time.Duration) (Rental, error) {
		return b.Reserve(Rental{ID: id, Box: "box", Source: "vast", Since: now, Offer: Offer{Rate: Dollars(rate)}}, long)
	}
	left := func(want float64) {
		t.Helper()
		if got := b.Left("box", "vast"); got != Dollars(want) {
			t.Fatalf("%s is left, not %s", got, Dollars(want))
		}
	}
	refused := func(_ Rental, err error) error { return err }
	if err := refused(b.Reserve(Rental{ID: "x", Box: "other", Since: now, Offer: Offer{Rate: 1}}, time.Hour)); err == nil {
		t.Error("a sandbox without a budget rents")
	}
	if err := refused(take("a", 1, 9*time.Hour)); err != ErrTooLong {
		t.Error(err)
	}
	if err := refused(take("a", 2, 6*time.Hour)); err != ErrOverBudget {
		t.Error(err)
	}
	if r, err := take("a", 1, 4*time.Hour); err != nil || r.Name != "worker-1" {
		t.Fatal(r, err)
	}
	left(7.5) // half an hour more is reserved
	if r, err := take("b", 2, 2*time.Hour); err != nil || r.Name != "worker-2" {
		t.Fatal(r, err)
	}
	left(2.5)
	if err := refused(take("c", 0.1, time.Hour)); err != ErrTooMany {
		t.Error(err)
	}
	if err := b.Extend("a", now.Add(7*time.Hour), 0); err != ErrOverBudget {
		t.Error(err)
	}
	if err := b.Extend("a", now.Add(5*time.Hour), 0); err != nil {
		t.Error(err)
	}
	left(1.5)
	// Returned early: the rest of the reservation is free again.
	if err := b.Settle("a", now.Add(90*time.Minute), true); err != nil {
		t.Error(err)
	}
	left(5.5)
	if err := b.Settle("b", now, false); err != nil {
		t.Error(err)
	}
	left(10.5)
	// Found gone long after its end.
	if _, err := take("e", 1, time.Hour); err != nil || b.Settle("e", now.Add(72*time.Hour), true) != nil {
		t.Error(err)
	}
	left(9)
	if r, err := take("d", 1, time.Hour); err != nil || r.Name != "worker-1" {
		t.Error(r, err)
	}
	// However short, what it can cost is reserved, and what it did is spent.
	b.Rentals = map[string]Rental{}
	if err := refused(take("f", 30, time.Millisecond)); err != ErrOverBudget {
		t.Error(err)
	}
	if _, err := take("g", 12, time.Millisecond); err != nil || b.Settle("g", now.Add(2*time.Minute), true) != nil {
		t.Error(err)
	}
	left(8.6)
	if err := refused(take("h", 1e13, 8*time.Hour)); err == nil {
		t.Error("a price past what fits was reserved")
	}
}

func TestTraffic(t *testing.T) {
	now := time.Unix(1e9, 0)
	b := Book{}.Copy()
	b.Budgets["box"] = Budget{Sources: map[string]Money{"vast": Dollars(10)}, Workers: 3, Longest: 8 * time.Hour}
	left := func(want float64) {
		t.Helper()
		if got := b.Left("box", "vast"); got != Dollars(want) {
			t.Errorf("%s is left, not %s", got, Dollars(want))
		}
	}
	o := Offer{Rate: Dollars(1), Traffic: Dollars(0.05)}
	r := Rental{ID: "a", Box: "box", Source: "vast", Since: now, Offer: o, TrafficGB: 50, SetupGB: 4}
	if _, err := b.Reserve(r, 90*time.Minute); err != nil {
		t.Fatal(err)
	}
	left(4.8) // 2 for the time, 50 * 1.2 + 4 GB
	if err := b.Extend("a", now.Add(90*time.Minute), 100); err != ErrOverBudget {
		t.Error(err)
	}
	if err := b.Extend("a", now.Add(90*time.Minute), 50); err != nil {
		t.Error(err)
	}
	left(1.8)
	_ = b.Update("a", func(r *Rental) { r.Carried, r.TrafficGB = 10e9, 0 })
	if err := b.Settle("a", now.Add(time.Hour), true); err != nil {
		t.Error(err)
	}
	left(8.2) // 1 for the time, 10 * 1.2 + 4 GB
	r.ID, r.TrafficGB = "b", 0
	if _, err := b.Reserve(r, 90*time.Minute); err != nil || b.Extend("b", now.Add(90*time.Minute), 1) != ErrNotCounted {
		t.Error("traffic nobody asked to count is counted:", err)
	}
	left(6.2)
	// Seen gone days later, the time takes no more than its part.
	if b.Settle("b", now.Add(72*time.Hour), true) != nil {
		t.Error("not settled")
	}
	r.ID, r.TrafficGB, r.Carried = "c", 50, 1e9
	if _, err := b.Reserve(r, 90*time.Minute); err != nil || b.Settle("c", now.Add(72*time.Hour), true) != nil {
		t.Error(err)
	}
	left(3.94) // 2 for the time, 1 * 1.2 + 4 GB

	free := Rental{Offer: Offer{Rate: 100}}
	for _, c := range []struct {
		r       Rental
		traffic float64
		dearer  bool
	}{{free, 0.004, false}, {free, 0.02, true}, {r, 0.05, false}, {r, 0.06, true}} {
		if c.r.Dearer(Machine{Rate: c.r.Offer.Rate, Traffic: Dollars(c.traffic)}) != c.dearer {
			t.Error(c)
		}
	}
	r.ID, r.Offer.Traffic, r.Carried = "d", 0, 0
	if _, err := b.Reserve(r, 30*time.Minute); err != nil || b.Extend("d", now.Add(30*time.Minute), 10) != nil || b.Rentals["d"].TrafficGB != 60 {
		t.Error("free traffic cannot be extended:", b.Rentals["d"], err)
	}
	if b.Extend("d", now.Add(30*time.Minute), 0) == nil || !b.Rentals["d"].Dearer(Machine{Traffic: 1}) {
		t.Error("extended by nothing, or kept though its traffic is no longer free")
	}
	n := Need{For: time.Hour, TrafficGB: 100}
	if cheap := (Offer{Rate: Dollars(2)}); n.Cost(cheap) >= n.Cost(o) || n.takes(Offer{Rate: 1, Traffic: -1}) {
		t.Error("the price of traffic does not weigh")
	}
}

type call struct {
	method, path, query, key string
	body                     map[string]any
}

// provider answers by "METHOD path" and keeps what it was asked.
func provider(t *testing.T, answers map[string]string) (api, *[]call) {
	var calls []call
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := call{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, key: r.Header.Get("Idempotency-Key")}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &c.body)
		calls = append(calls, c)
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Error("no key")
		}
		a, ok := answers[strings.TrimSuffix(r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery, "?")]
		if !ok {
			a, ok = answers[r.Method+" "+r.URL.Path]
		}
		if !ok {
			w.WriteHeader(404)
			a = `{"title":"Not Found","status":404,"detail":"no such thing"}`
		}
		_, _ = io.WriteString(w, a)
	}))
	t.Cleanup(s.Close)
	return api{base: s.URL, key: "k", http: s.Client()}, &calls
}

func TestRunPod(t *testing.T) {
	a, calls := provider(t, map[string]string{
		"GET /catalog/gpus": `{"gpus":[
			{"id":"NVIDIA GeForce RTX 4090","name":"RTX 4090","manufacturer":"NVIDIA","memory":24,"price":{"secure":0.44,"community":0.31},"availability":"HIGH","minVcpuCount":12,"minRam":40,
				"dataCenters":[{"id":"US-KS-2","availability":"HIGH"},{"id":"EU-RO-1","availability":"LOW"},{"id":"US-TX-3","availability":"HIGH"},{"id":"CA-MTL-1","availability":"NONE"}]},
			{"id":"NVIDIA RTX A4000","name":"RTX A4000","manufacturer":"NVIDIA","memory":16,"price":{"secure":0.2,"community":0.1},"availability":"HIGH"},
			{"id":"NVIDIA L4","name":"L4","manufacturer":"NVIDIA","memory":24,"price":{"secure":0.1,"community":null},"availability":"NONE"},
			{"id":"AMD Instinct","name":"MI350X","manufacturer":"AMD","memory":294,"price":{"secure":0.1,"community":0.1},"availability":"HIGH"}]}`,
		"GET /catalog/cpus":  `{"cpus":[{"id":"cpu3c","vcpu":{"min":2,"max":32},"ramGbPerVcpu":2,"maxContainerDiskGbPerVcpu":10,"price":{"securePerVcpu":0.04},"availability":"LOW"}]}`,
		"POST /pods":         `{"id":"p1","status":"PROVISIONING"}`,
		"GET /pods":          `{"pods":[{"id":"p0","name":"mine","status":"RUNNING"}],"pagination":{"nextCursor":"n","hasNextPage":true}}`,
		"GET /pods?cursor=n": `{"pods":[{"id":"p1","name":"iwato-1","status":"RUNNING","cost":0.31,"runtime":null},{"id":"p2","name":"iwato-2","status":"RUNNING"}],"pagination":{"nextCursor":null,"hasNextPage":false}}`,
		"GET /pods/p1":       `{"id":"p1","runtime":{"ports":[{"private":7000,"public":43210,"type":"tcp","ip":"45.23.12.1"}]}}`,
	})
	p := &RunPod{a}
	offers, err := p.Offers(t.Context(), Need{CPUs: 8, MemoryGiB: 30, DiskGiB: 72, GPUs: 2, GPUMemory: 20})
	if err != nil || len(offers) != 4 || offers[0].ID != "COMMUNITY/NVIDIA GeForce RTX 4090" || offers[0].Rate != Dollars(0.63) || offers[2].Rate != Dollars(0.89) ||
		offers[0].Country != "US" || len(offers[0].Places) != 2 || offers[1].Country != "RO" || offers[1].Known.Stock != "low" || offers[0].Known.Stock != "high" || offers[0].CPUs != 12 || offers[0].MemoryGiB != 40 {
		t.Fatal(offers, err)
	}
	id, err := p.Rent(t.Context(), Order{Tag: "iwato-1", Offer: offers[0], Image: "i", Args: []string{"worker"}, Port: 7000, Lease: time.Unix(0, 0)})
	last := (*calls)[len(*calls)-1]
	if err != nil || id != "p1" || last.key != "iwato-1" || last.body["cloud"] != "COMMUNITY" || last.body["stopAt"] != "1970-01-01T00:00:00Z" ||
		last.body["gpu"].(map[string]any)["minRamPerGpu"] != 20.0 || len(last.body["dataCenterIds"].([]any)) != 2 || last.body["restarts"].(map[string]any)["terminateOnExit"] != true {
		t.Error(id, err, last)
	}
	if offers, err = p.Offers(t.Context(), Need{GPUs: 2, NotCountries: []string{"US"}, MostHourly: 0.7}); err != nil || len(offers) != 1 || offers[0].Country != "RO" {
		t.Error(offers, err)
	}
	if offers, err = p.Offers(t.Context(), Need{GPUs: 2, Tiers: []string{RunPodSecure}}); err != nil || len(offers) == 0 || slices.ContainsFunc(offers, func(o Offer) bool { return !strings.HasPrefix(o.ID, "SECURE/") }) {
		t.Error(offers, err)
	}
	// What is asked for each GPU is no more than the machine has.
	if offers, err = p.Offers(t.Context(), Need{GPUs: 3, GPUModel: "4090"}); err != nil || offers[0].CPUs != 12 || offers[0].MemoryGiB != 39 {
		t.Error(offers, err)
	}
	// 16 CPUs give the disk room, not 8.
	if offers, err = p.Offers(t.Context(), Need{CPUs: 3, MemoryGiB: 8, DiskGiB: 100}); err != nil || len(offers) != 1 || offers[0].CPUs != 16 {
		t.Error(offers, err)
	}
	ms, err := p.List(t.Context(), "iwato-")
	if err != nil || len(ms) != 2 || ms[0].State != Running || ms[0].Address.String() != "45.23.12.1:43210" || ms[1].Address.IsValid() {
		t.Error(ms, err)
	}
	if err := p.End(t.Context(), "gone"); err != nil {
		t.Error(err)
	}
	var no *Refused
	if err := p.Keep(t.Context(), "gone", time.Now()); !errors.As(err, &no) || no.Text != "no such thing" {
		t.Error(err)
	}
}

func TestAddress(t *testing.T) {
	for _, ip := range []string{"100.100.1.1", "::ffff:100.100.1.1", "::ffff:192.168.1.1", "127.0.0.1", "169.254.169.254", "x"} {
		if a := address(ip, 22); a.IsValid() {
			t.Errorf("%s is taken", a)
		}
	}
	if !address("203.0.113.5", 22).IsValid() {
		t.Error("a public address is refused")
	}
}

func TestVast(t *testing.T) {
	a, calls := provider(t, map[string]string{
		"POST /api/v0/bundles": `{"offers":[
			{"id":7,"machine_id":70,"dph_total":0.5,"min_bid":0.2,"storage_total_cost":0.01,"cpu_cores_effective":32,"cpu_ram":65536,"num_gpus":1,"gpu_name":"RTX 4090","gpu_ram":24564,"geolocation":"Japan, JP","inet_up_cost":0.004,"cpu_name":"Xeon® E5 ","reliability2":0.99665,"inet_down":495.7,"duration":7300,"hosting_type":1,"inet_down_cost":0.001},
			{"id":8,"dph_total":0.1,"min_bid":0.05,"storage_total_cost":0.01,"cpu_cores_effective":32,"cpu_ram":65536,"num_gpus":1,"gpu_name":"RTX 3090","gpu_ram":24576}]}`,
		"PUT /api/v0/asks/7": `{"success":true,"new_contract":42}`,
		"GET /api/v1/instances/": `{"instances":[{"id":41,"label":null},{"id":42,"label":"iwato-1","actual_status":"running","intended_status":"running","public_ipaddr":"63.135.50.11","ports":{"7000/tcp":[{"HostIp":"0.0.0.0","HostPort":"20000"}]}},
			{"id":43,"label":"iwato-2","actual_status":"exited","intended_status":"stopped"}],"next_token":null}`,
		"DELETE /api/v0/instances/42": `{"success":true}`,
	})
	v := &Vast{a}
	offers, err := v.Offers(t.Context(), Need{GPUs: 1, GPUModel: "rtx4090", GPUMemory: 24, Interruptible: true})
	if err != nil || len(offers) != 1 || offers[0].Rate != Dollars(0.25) || offers[0].Bid != Dollars(0.24) || offers[0].GPUMemory != 24 || offers[0].Host != "70" {
		t.Fatal(offers, err)
	}
	if offers[0].Country != "JP" || offers[0].Traffic != Dollars(0.004) || offers[0].Known != (Known{Tier: VastDataCenter, CPUModel: "Xeon® E5", Reliability: 0.997, DownMbps: 495, Hours: 2}) {
		t.Error(offers[0])
	}
	// One whose country is not told is in none, and may be in one left out.
	for _, n := range []Need{{Countries: []string{"US"}}, {NotCountries: []string{"US"}}} {
		got, err := v.Offers(t.Context(), n)
		where := (*calls)[len(*calls)-1].body["geolocation"]
		if err != nil || len(got) != len(n.NotCountries) || where == nil {
			t.Error(n, got, where, err)
		}
	}
	if got, err := v.Offers(t.Context(), Need{Tiers: []string{VastDataCenter, RunPodSecure}}); err != nil || len(got) != 1 || got[0].ID != "7" || (*calls)[len(*calls)-1].body["datacenter"] == nil {
		t.Error(got, err)
	}
	if got, err := v.Offers(t.Context(), Need{Tiers: []string{VastVerified}}); err != nil || len(got) != 1 || got[0].ID != "8" {
		t.Error(got, err)
	}
	for _, n := range []Need{{}, {TrafficGB: 1}, {TrafficGB: 1, MostTraffic: 0.002}} {
		got, err := v.Offers(t.Context(), n)
		_, limited := (*calls)[len(*calls)-1].body["inet_up_cost"]
		if err != nil || limited != (n.TrafficGB == 0) || n.MostTraffic > 0 && slices.ContainsFunc(got, func(o Offer) bool { return o.ID == "7" }) {
			t.Error(n, limited, got, err)
		}
	}
	o := Order{Tag: "iwato-1", Offer: offers[0], Image: "i", Args: []string{"worker"}, Port: 7000, Env: map[string]string{"A": "b"}}
	id, err := v.Rent(t.Context(), o)
	last := (*calls)[len(*calls)-1]
	if err != nil || id != "42" || last.body["price"] != 0.24 || last.body["env"] != "-p 7000:7000 -e A=b" || last.body["cancel_unavail"] != true {
		t.Error(id, err, last)
	}
	o.Env["A"] = "b -p 22:22"
	if _, err := v.Rent(t.Context(), o); err == nil {
		t.Error("a variable that reads as options was sent")
	}
	ms, err := v.List(t.Context(), "iwato-")
	if err != nil || len(ms) != 2 || ms[0].Address.String() != "63.135.50.11:20000" || ms[0].State != Running || ms[1].State != Stopped {
		t.Error(ms, err)
	}
	if err := errors.Join(v.End(t.Context(), "42"), v.End(t.Context(), "44")); err != nil {
		t.Error(err)
	}
	if !slices.ContainsFunc(*calls, func(c call) bool { return c.method == "DELETE" && c.path == "/api/v0/instances/42" }) {
		t.Error("nothing was deleted")
	}
}
