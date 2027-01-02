//go:build linux

package sandboxinit

import (
	"context"
	"fmt"
	"net"
	"time"
)

// checkClosed makes sure that the provider lets nothing out (ADR 0061): no
// address outside answers, and no name is looked up, which would carry data
// out too. Nothing in the container holds its programs back from trying.
func checkClosed() error {
	if got := reachable(outsideProbes); len(got) > 0 {
		return fmt.Errorf("the provider lets programs out: %s answers", got[0])
	}
	outside := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", "1.1.1.1:53")
	}}
	for _, r := range []*net.Resolver{{PreferGo: true}, outside} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		ips, err := r.LookupHost(ctx, "example.com")
		cancel()
		if err == nil {
			return fmt.Errorf("the provider lets programs out: a name is looked up (%d addresses)", len(ips))
		}
	}
	return nil
}
