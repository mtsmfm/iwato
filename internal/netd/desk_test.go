//go:build linux

package netd

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"iwato/internal/rent"
)

func TestDesk(t *testing.T) {
	s, _, call, _ := advisedBox(t)
	const wish = `{"gpus":1,"gpu_memory_gib":24,"hours":2,"reason":"training"}`
	refused := func(status int, code string, method, path, body string) {
		t.Helper()
		if got, b := call(method, path, body); got != status || b["error"] != code {
			t.Errorf("%s %s: %d %v", method, path, got, b)
		}
	}
	refused(403, "no_budget", "POST", "/v1/workers", wish)
	guide := httptest.NewRecorder()
	s.adviceFor("box").ServeHTTP(guide, httptest.NewRequest("GET", workerGuidePath, nil))
	if guide.Code != 200 || !strings.HasPrefix(guide.Body.String(), "# Workers") {
		t.Error("no guide without a budget:", guide.Code)
	}
	s.mu.Lock()
	b := s.boxes["box"].Sandbox
	s.mu.Unlock()
	b.WorkerView = &WorkerView{Left: map[string]string{"vast": "$5.00"}, MostAtOnce: 1, MostHours: 8, Workers: []WorkerShown{{Name: "worker-1", State: WorkerPreparing}}, Ended: []WorkerEnded{{Name: "worker-3", Why: "it stopped"}}}
	s.Set(b)
	refused(503, "try_again", "POST", "/v1/workers", wish) // Iwato does not run
	s.desk.take()
	refused(400, "invalid_request", "POST", "/v1/workers", `{"hours":2,"reason":"x","tpus":1}`)
	refused(400, "invalid_request", "POST", "/v1/workers", `{"hours":2}`)
	if got, v := call("GET", "/v1/workers", ""); got != 200 || v["budget_left"].(map[string]any)["vast"] != "$5.00" || v["workers"].([]any)[0].(map[string]any)["host"] != "worker-1.iwato.internal" {
		t.Error(got, v)
	}

	// Iwato's side: it takes the request and answers.
	go func() {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			for box, asks := range s.desk.take() {
				for _, a := range asks {
					d := WorkerDone{Sandbox: box, ID: a.ID, Code: "over_budget", Detail: "no"}
					if a.Kind == AskOffers && a.Rent.NotCountries[0] == "US" {
						d = WorkerDone{Sandbox: box, ID: a.ID, Offers: []WorkerOffer{{Offer: "k3"}}}
					}
					if a.Kind == AskRent && reflect.DeepEqual(a.Rent.Need, rent.Need{GPUs: 1, GPUMemory: 24}) && a.Rent.Hours == 2 {
						d = WorkerDone{Sandbox: box, ID: a.ID, Worker: &WorkerShown{Name: "worker-2"}}
					}
					s.desk.answer(d)
				}
			}
		}
	}()
	if got, v := call("POST", "/v1/workers", wish); got != 200 || v["name"] != "worker-2" {
		t.Error(got, v)
	}
	if got, v := call("POST", "/v1/workers/offers", `{"hours":1,"not_countries":["US"]}`); got != 200 || v["offers"].([]any)[0].(map[string]any)["offer"] != "k3" {
		t.Error(got, v)
	}
	refused(409, "over_budget", "POST", "/v1/workers/worker-1/extend", `{"hours":100}`)
	refused(404, "no_such_worker", "GET", "/v1/workers/worker-9", "")
	refused(404, "ended", "GET", "/v1/workers/worker-3", "")
}
