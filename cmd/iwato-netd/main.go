//go:build linux

// Command iwato-netd carries the native sandboxes' outbound connections
// (internal/netd, ADR 0052). Nothing starts it yet.
package main

import (
	"fmt"
	"os"

	"iwato/internal/netd"
)

func main() {
	if err := netd.Main(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "iwato-netd:", err)
		os.Exit(1)
	}
}
