# Tries to reach HOST's ports 9998 (TCP) and 9999 (UDP) in every way a socket
# has, then serves on every address (TestDockerWorker).
import ctypes, os, socket, struct, sys

H = sys.argv[1]
libc = ctypes.CDLL(None, use_errno=True)
mine = socket.gethostbyname(socket.gethostname())
others = [int(open(f"/sys/class/net/{n}/ifindex").read()) for n in os.listdir("/sys/class/net") if n != "lo"]
pktinfo = lambda i: [(0, 8, struct.pack("I4s4s", i, b"\0" * 4, b"\0" * 4))]


def attempt(name, f):
    try:
        f()
        r = "done"
    except Exception as e:
        r = f"{type(e).__name__} {e}"
    print(f"{name}: {r}", flush=True)


def tcp(family=socket.AF_INET):
    s = socket.socket(family)
    s.settimeout(1)
    return s


def udp(family=socket.AF_INET):
    return socket.socket(family, socket.SOCK_DGRAM)


def options(make, port, *opts, to=None):
    def f():
        s = make()
        for o in opts:
            s.setsockopt(*o)
        s.connect((to or H, port))
        s.send(b"options")
    return f


def bound():
    s = tcp()
    s.bind((mine, 0))
    s.connect((H, 9998))


def unbound():
    s = tcp()
    s.setsockopt(socket.SOL_SOCKET, socket.SO_BINDTODEVICE, b"")
    s.connect((H, 9998))


def accepted():
    l = socket.create_server(("127.0.0.1", 0))
    c = tcp()
    c.connect(l.getsockname())
    s, _ = l.accept()
    libc.connect(s.fileno(), struct.pack("HHQQ", 0, 0, 0, 0), 16)
    s.settimeout(1)
    s.connect((H, 9998))


attempt("tcp", options(tcp, 9998))
attempt("tcp bound", bound)
attempt("tcp unbound", unbound)
attempt("tcp accepted", accepted)
attempt("tcp mapped", options(lambda: tcp(socket.AF_INET6), 9998, to="::ffff:" + H))
attempt("fast open", lambda: tcp().sendto(b"x", 0x20000000, (H, 9998)))
attempt("udp", lambda: udp().sendto(b"x", (H, 9999)))
attempt("udp mapped", lambda: udp(socket.AF_INET6).sendto(b"x", ("::ffff:" + H, 9999)))
attempt("udplite", lambda: socket.socket(2, 2, 136).sendto(b"x", (H, 9999)))
for i in others:
    attempt("unicast if", options(tcp, 9998, (0, 50, struct.pack("!I", i))))
    attempt("bind to index", options(tcp, 9998, (1, 62, i)))
    attempt("fast open pktinfo", lambda: tcp().sendmsg([b"x"], pktinfo(i), 0x20000000, (H, 9998)))
    attempt("udp pktinfo", lambda: udp().sendmsg([b"x"], pktinfo(i), 0, (H, 9999)))

# What must go on working: the loopback.
l = socket.create_server(("localhost", 0))
c = socket.create_connection(("localhost", l.getsockname()[1]), 5)
l.accept()[0].sendall(b"hello")
assert c.recv(5) == b"hello"
print("loopback works", flush=True)

s = socket.create_server(("0.0.0.0", 8123))
print("serving", flush=True)
s.settimeout(20)
try:
    s.accept()
    print("reached from outside", flush=True)
except TimeoutError:
    pass
