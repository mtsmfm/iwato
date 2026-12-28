// Command wslc-spike verifies the Phase 0 runtime assumptions of ADR 0052 on
// a real container engine (wslc.exe on Windows, or docker on macOS and Linux):
//
//  1. Shared volume Unix sockets mounted rw in netd and readonly in --network
//     none workloads, including atomic relative-symlink generation rollover
//     (current.sock -> netd-<gen>.sock) without SetUnlinkOnClose races.
//  2. Long-lived full-duplex binary container exec -i pipes (bridge / admin).
//  3. Multi-container shared UID 1000 inotify instance limits across 10
//     concurrent sandboxes.
//  4. Single-threaded privilege drop, Landlock, minimal static seccomp
//     (blocking AF_VSOCK and io_uring while permitting unchanged setuid), and
//     O(1) 0.0.0.0:80/443 getsockname() virtual-IP / policy.local dispatch.
//  5. Container create and warm-restart latency to first socket handshake.
//
// On Windows PowerShell:
//
//	powershell -ExecutionPolicy Bypass -File .\scripts\wslc-spike.ps1
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	if cmd == "run" {
		err = runHost(args)
	} else {
		err = runLinux(cmd, args)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wslc-spike %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: wslc-spike run [-engine wslc|docker] [-linux-bin PATH] [-image REF] [-transfer-mib N] [-containers N]")
	os.Exit(2)
}
