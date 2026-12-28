// Package termbin carries Iwato's Linux binaries, built for this exe's
// architecture: iwato-entrypoint (what the WSLc driver starts each new workload
// with, and places in sandboxes that run it from the legacy path; the sandbox
// image has its own), and iwato-init and iwato-netd of the native runtime (ADR
// 0052). scripts/build-exe.sh puts them in bin/ for the exe's build (go build
// -overlay). Without them (go test, a plain go build) they are nil.
package termbin

import (
	"embed"
	"runtime"
)

//go:embed all:bin
var files embed.FS

func Binary() []byte { return binary("iwato-entrypoint") }
func Init() []byte   { return binary("iwato-init") }
func Netd() []byte   { return binary("iwato-netd") }

// binary is nil when this build has none for its architecture.
func binary(name string) []byte {
	b, err := files.ReadFile("bin/" + name)
	if err != nil || !isELF(b, runtime.GOARCH) {
		return nil
	}
	return b
}

// isELF checks that b is a 64-bit little-endian ELF executable for goarch.
func isELF(b []byte, goarch string) bool {
	machine := map[string]uint16{"amd64": 62, "arm64": 183}[goarch]
	return len(b) > 20 && string(b[:4]) == "\x7fELF" && b[4] == 2 && b[5] == 1 && machine != 0 && uint16(b[18])|uint16(b[19])<<8 == machine
}
