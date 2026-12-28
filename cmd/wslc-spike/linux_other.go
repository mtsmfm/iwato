//go:build !linux

package main

import "errors"

func runLinux(cmd string, _ []string) error {
	return errors.New("in-container helper subcommands run on Linux only: " + cmd)
}
