package rent

import (
	"testing"
	"time"
)

func TestModalOffers(t *testing.T) {
	m := NewModal("ak:as")
	offers := func(n Need) []Offer {
		t.Helper()
		if n.For == 0 {
			n.For = time.Hour
		}
		out, err := m.Offers(t.Context(), n)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if o := offers(Need{CPUs: 16, MemoryGiB: 32}); len(o) != 1 || o[0].CPUs != 16 || o[0].MemoryGiB != 32 || o[0].Closed || o[0].Rate < Dollars(3.02) || o[0].Rate > Dollars(3.05) {
		t.Error(o)
	}
	for _, n := range []Need{{CPUs: 65}, {MemoryGiB: 400}, {DiskGiB: 600}, {For: 24 * time.Hour}, {Countries: []string{"US"}}, {GPUs: 1}, {GPUs: 9, Interruptible: true}} {
		if o := offers(n); len(o) != 0 {
			t.Errorf("%+v: %+v", n, o)
		}
	}
	o := offers(Need{GPUs: 2, GPUMemory: 40, Interruptible: true})
	if len(o) == 0 || o[0].ID != "L40S" || o[0].GPUs != 2 || !o[0].Closed || o[0].Known.Tier != ModalGVisor || o[0].Rate < Dollars(2*1.99) {
		t.Errorf("%+v", o)
	}
	if o := offers(Need{GPUModel: "a100", Interruptible: true}); len(o) != 2 || o[0].GPUMemory != 40 {
		t.Errorf("%+v", o)
	}
}
