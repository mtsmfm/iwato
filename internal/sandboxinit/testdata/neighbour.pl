# Tries each way to Docker's name server, and a server of its own.
use strict; use Errno; use Socket qw(:all);
$SIG{ALRM} = sub { die "late\n" }; $SIG{PIPE} = "IGNORE";
my ($port) = map { /: 0B00007F:(\w+) \S+ 0A/ ? hex $1 : () } do { open(my $f, "/proc/net/tcp"); <$f> };
print "listens on $port\n" if $port;
my ($four, $six) = ("127.0.0.11", "::ffff:127.0.0.11");
for my $p (53, $port) {
	my %to = (PF_INET, pack_sockaddr_in($p, inet_aton($four)), PF_INET6, pack_sockaddr_in6($p, inet_pton(AF_INET6, $six)));
	for my $family (PF_INET, PF_INET6) {
		my $try = sub {
			my ($what, $kind, $f) = @_;
			my $ok = eval { alarm 5; my $s; socket($s, $family, $kind, 0) && $f->($s) && getpeername($s) };
			alarm 0;
			print "reached $what $family $p\n" if $ok;
		};
		$try->("connect", SOCK_STREAM, sub { connect($_[0], $to{$family}) });
		$try->("fastopen", SOCK_STREAM, sub { defined send($_[0], "\0\0", 0x20000000, $to{$family}) });
		$try->("fastopen_connect", SOCK_STREAM, sub { setsockopt($_[0], 6, 30, 1); connect($_[0], $to{$family}) && syswrite($_[0], "\0\0") });
		$try->("udp", SOCK_DGRAM, sub { connect($_[0], $to{$family}) && syswrite($_[0], "\0\0") });
	}
}
my ($l, $c);
socket($c, PF_INET, SOCK_STREAM, 0) && (setsockopt($c, 6, 31, "smc") || !$!{EPERM}) && print "reached TCP_ULP\n";
socket($l, PF_INET, SOCK_STREAM, 0) && bind($l, pack_sockaddr_in(0, INADDR_LOOPBACK)) && listen($l, 1) or die "no server: $!";
socket($c, PF_INET, SOCK_STREAM, 0) && connect($c, getsockname($l)) && print "loopback works\n";
