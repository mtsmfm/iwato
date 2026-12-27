//go:build !windows

package app

import "time"

// hostIdle is unknown here.
func hostIdle() (time.Duration, bool) { return 0, false }
