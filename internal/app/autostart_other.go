//go:build !windows

package app

// newAutostart: only Windows starts Iwato at sign-in.
func newAutostart(string) autostarter { return nil }
