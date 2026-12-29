// Package termbin carries iwato-init and iwato-netd (ADR 0052), built for
// Linux on this exe's architecture. scripts/build-exe.sh puts them in bin/ for
// the exe's build (go build -overlay), compressed with gzip, and iwato-init for
// amd64 for the rented machines (ADR 0053). Without them (go
// test, a plain go build) they are nil.
package termbin

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"runtime"
)

//go:embed all:bin
var files embed.FS

func Init() []byte { return binary("iwato-init") }
func Netd() []byte { return binary("iwato-netd") }

// WorkerInit is iwato-init for the rented machines (amd64), still compressed.
func WorkerInit() []byte {
	name := "iwato-init"
	if runtime.GOARCH != "amd64" {
		name = "iwato-init-amd64"
	}
	z, _ := files.ReadFile("bin/" + name + ".gz")
	return z
}

// binary is nil when this build has none for its architecture.
func binary(name string) []byte {
	z, err := files.ReadFile("bin/" + name + ".gz")
	if err != nil {
		return nil
	}
	r, err := gzip.NewReader(bytes.NewReader(z))
	if err != nil {
		return nil
	}
	b, err := io.ReadAll(r)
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
