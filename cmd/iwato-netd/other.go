//go:build !linux

// iwato-netd runs in Linux sandboxes only.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "iwato-netd runs in Linux sandboxes only")
	os.Exit(2)
}
