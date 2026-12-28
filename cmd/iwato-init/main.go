//go:build linux

// Command iwato-init is the native runtime's part in a sandbox's container
// (internal/sandboxinit, ADR 0052). Nothing starts it yet.
package main

import (
	"fmt"
	"os"

	"iwato/internal/sandboxinit"
)

func main() {
	if err := sandboxinit.Main(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "iwato-init:", err)
		os.Exit(1)
	}
}
