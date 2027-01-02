package worker

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Tools installs what a worker has besides its image. An image that has it
// already says so with IWATO_TOOLS.
const Tools = `apt-get update && apt-get install -y --no-install-recommends bc build-essential ca-certificates curl git jq pigz python3 python3-venv rsync tmux zstd`

// bootScript gives an official image (Debian or Ubuntu) the tools, which
// nothing can install once the worker is closed, takes iwato-init from Send and
// becomes it. Its arguments: receive, the size, the hash, the port and the greeting. When
// nothing comes, the machine ends as after a lease.
const bootScript = `export DEBIAN_FRONTEND=noninteractive;
[ -n "$IWATO_TOOLS" ] || timeout 600 sh -c "` + Tools + `" </dev/null || echo "iwato: some tools are missing";
if perl -e "$0" "$1" "$2" "$3" "$4" && gzip -dc /tmp/iwato-init.gz >/usr/local/bin/iwato-init && chmod 755 /usr/local/bin/iwato-init;
then rm /tmp/iwato-init.gz; chmod 755 /run; exec /usr/local/bin/iwato-init worker -uid 10001 -gid 10001; fi;
[ -z "$CONTAINER_API_KEY" ] || curl -sS --retry 9 -X DELETE -H "Authorization: Bearer $CONTAINER_API_KEY" "https://console.vast.ai/api/v0/instances/$CONTAINER_ID/";
exit 1`

// receive uses what perl-base has, which every such image does. Whoever finds
// the port may connect: only the bytes with the hash are kept, and who does not
// begin with the greeting, as the tunnel's tries, holds nobody up.
const receive = `use strict; use IO::Socket::INET; use IO::Select;
$SIG{PIPE} = "IGNORE";
my ($size, $hash, $port, $hello) = @ARGV;
my $end = time + 1200;
my $l = IO::Socket::INET->new(LocalPort => $port, Proto => "tcp", Listen => 16, ReuseAddr => 1) or die "port $port: $!";
while ((my $left = $end - time) > 0) {
IO::Select->new($l)->can_read($left) or last;
my $c = $l->accept or next;
my ($s, $b, $until, $n) = (IO::Select->new($c), "", time + 3, length($hello));
while (length($b) < $n + $size && time < $until && $s->can_read($until - time)) {
sysread($c, $b, $n + $size - length($b), length($b)) or last;
last if index($hello, substr($b, 0, $n)) != 0;
if ($n && length($b) >= $n) { $until = time + 180; $n = 0; substr($b, 0, length($hello)) = ""; }
}
next if $n || length($b) != $size;
open(my $f, ">:raw", "/tmp/iwato-init.gz") or die $!;
print $f $b; close($f) or die $!;
next if substr(qx(sha256sum /tmp/iwato-init.gz), 0, 64) ne $hash;
syswrite($c, "ok");
exit 0;
}
die "iwato-init did not come";`

// Boot is the command that makes a worker of an official image without an
// entrypoint, for Send with the same init (iwato-init for the machine, gzip).
// The greeting is the worker's key: no stranger knows it before the tunnel is there.
func Boot(port uint16, init []byte, worker ed25519.PublicKey) []string {
	sum := sha256.Sum256(init)
	line := func(s string) string { return strings.ReplaceAll(s, "\n", " ") }
	return []string{"sh", "-c", line(bootScript), line(receive), strconv.Itoa(len(init)), hex.EncodeToString(sum[:]), strconv.Itoa(int(port)), hex.EncodeToString(worker)}
}

// Send gives a machine started with Boot its iwato-init. It is no secret, and
// the machine knows it by its hash.
func Send(ctx context.Context, to netip.AddrPort, init []byte, worker ed25519.PublicKey) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	c, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", to.String())
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if _, err := c.Write(append([]byte(hex.EncodeToString(worker)), init...)); err != nil {
		return err
	}
	b := make([]byte, 2)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "ok" {
		return errors.New("the machine did not take iwato-init")
	}
	return nil
}
