//go:build !windows

package main

import "time"

// hostIdle is unknown here.
func hostIdle() (time.Duration, bool) { return 0, false }
