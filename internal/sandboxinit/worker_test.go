//go:build linux

package sandboxinit

import (
	"slices"
	"testing"
)

func TestListeners(t *testing.T) {
	got := listeners(`  sl  local_address rem_address   st
   0: 0B00007F:A1B2 00000000:0000 0A 00000000:00000000
   1: 00000000:1B58 00000000:0000 0A 00000000:00000000
   2: 0100007F:1F90 0100007F:C350 01 00000000:00000000
  sl  local_address                         remote_address                        st
   0: 00000000000000000000000001000000:0050 00000000000000000000000000000000:0000 0A
   1: 00000000000000000000000000000000:0051 00000000000000000000000000000000:0000 0A
`)
	if want := []string{"127.0.0.11:41394", "127.0.0.1:7000", "[::1]:7000", "[::1]:80", "127.0.0.1:81", "[::1]:81"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
