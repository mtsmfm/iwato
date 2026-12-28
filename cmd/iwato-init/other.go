//go:build !linux

// iwato-init runs in Linux sandboxes only.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "iwato-init runs in Linux sandboxes only")
	os.Exit(2)
}
