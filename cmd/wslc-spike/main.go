// Command wslc-spike verifies the Phase 0 runtime assumptions of ADR 0052 on
// a real container engine (wslc.exe on Windows, or docker on macOS and Linux):
//
//  1. Shared readonly runtime volume (<prefix>-runtime mounted at /.iwato,
//     absent in the base image) with relative directory symlink
//     --entrypoint /.iwato/current/iwato-init, per-run /run/iwato/init
//     version pinning, live v1 -> v2 rollover while running, stop/start
//     upgrade without Recreate, active-reference GC, and PID 1 SIGTERM
//     control-pipe shutdown without CAP_KILL.
//  2. Shared <prefix>-channel volume (2710 64640:64641, sockets 0660) mounted
//     rw in netd (64640) and readonly in --network none sandboxes, relative-
//     symlink generation rollover (current.sock -> netd-<gen>.sock) without
//     SetUnlinkOnClose races, and DAC lockout of workload (1000) and bridge
//     (64642) UIDs.
//  3. Pre-bound /run/iwato/termd.sock (0600 64642:0) asymmetric SO_PEERCRED,
//     container exec non-inheritance proof, full-duplex binary framing, and
//     concurrent container exec -i resident load (4 pipes x N sandboxes).
//  4. Multi-container shared UID 1000 inotify instance limits across N
//     concurrent sandboxes.
//  5. Read-open / Write-allowlist Landlock (ABI v2 REFER cross-dir rename,
//     ABI v3 TRUNCATE, /proc/self/coredump_filter write denial, file-only
//     device rules), minimal static seccomp (AF_VSOCK / AF_PACKET / io_uring
//     blocked; unchanged setuid and zero capset allowed), PID 1 self-exec to
//     relay (64641) thread credential verification, and O(1) 0.0.0.0:80/443
//     getsockname() virtual-IP / policy.local dispatch.
//  6. Native container create and warm-restart latency to first bridge and
//     channel socket handshakes (with zero per-container binary cp staging).
//  7. Per-sandbox unique UIDs (10001..10000+N) with /etc/passwd dev mapping
//     to verify independent inotify pools (64 x N) and WSLc 1 TiB VHD home
//     volume (--driver vhd) creation + O_NOFOLLOW fchown.
//  8. Workloads previously broken or unverified under OpenShell: Ubuntu Make
//     4.3 (/usr/bin/make.ubuntu), shim-free Xvfb (LD_PRELOAD=""), --shm-size
//     1g, and --gpus all (/dev/dxg + nvidia-smi / Mesa d3d12) under /proc-ro
//     Landlock ABI v7 + UID 10001.
//  9. Two-tier MITM CA trust (SSL_CERT_FILE + system CA bundle overlay append
//     tested with both curl and env -i curl), /tmp vs /run persistence across
//     stop -> start, --no-healthcheck inspect verification, and bare 3rd-party
//     images (ubuntu:24.04 and alpine:3.21).
//
// On Windows PowerShell:
//
//	powershell -ExecutionPolicy Bypass -File .\scripts\wslc-spike.ps1
package main

import (
	"fmt"
	"os"
)

const (
	netdUID   = 64640
	netdGID   = 64640
	relayUID  = 64641
	relayGID  = 64641
	bridgeUID = 64642
	bridgeGID = 64642
	devUID    = 1000
	devGID    = 1000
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
	fmt.Fprintln(os.Stderr, "usage: wslc-spike run [-engine wslc|docker] [-linux-bin PATH] [-image REF] [-transfer-mib N] [-containers N] [-pause-for-sleep]")
	os.Exit(2)
}
