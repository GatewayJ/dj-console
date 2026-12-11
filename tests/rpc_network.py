"""Private Docker network for the Linux FUSE integration tests.

Two short-lived containers own the network namespaces. The client joins one.
The other creates TCP listeners and passes them to a relay on the host, which
can reach the fixtures on loopback. No ports are published on the host.
"""
from concurrent.futures import ThreadPoolExecutor
import contextlib
import ipaddress
import json
import math
import os
from pathlib import Path
import re
import secrets
import socket
import struct
import subprocess
import sys
import threading


def network_args(parser):
    parser.add_argument("--tls-only", action="store_true", help="disable local Unix read channels")
    parser.add_argument("--direct-read", action="store_true", help="test the separate authenticated TLS read port")
    parser.add_argument("--isolated-network", action="store_true",
                        help="use a private Docker network, non-loopback addresses and HTTPS")
    parser.add_argument("--one-way-delay-ms", type=float, default=0,
                        help="netem delay on both private interfaces, in milliseconds per direction")
    parser.add_argument("--rate-mbit", type=float, default=0,
                        help="netem bandwidth in Mbit/s per direction for all traffic (0 = unlimited)")


def check_network_args(parser, args):
    if not math.isfinite(args.one_way_delay_ms) or not 0 <= args.one_way_delay_ms <= 1000:
        parser.error("--one-way-delay-ms must be between 0 and 1000")
    if args.one_way_delay_ms and not args.isolated_network:
        parser.error("--one-way-delay-ms requires --isolated-network")
    if args.rate_mbit and not args.isolated_network:
        parser.error("--rate-mbit requires --isolated-network")
    try:
        rate_bytes(args.rate_mbit)
    except ValueError as exc:
        parser.error(str(exc))
    if args.direct_read:
        args.tls_only = True
    if args.isolated_network:
        if not os.getenv("DJFS_TEST_CLIENT_IMAGE"):
            parser.error("--isolated-network requires DJFS_TEST_CLIENT_IMAGE")
        args.tls_only = True


class ReadTraffic:
    """Sample only accepted connections on the current server's private read port."""

    def __init__(self, port):
        self.port = port
        self.peak = {"port": port, "connections": 0, "bytes_sent": 0, "bytes_received": 0}
        self.done = threading.Event()

    def sample(self):
        output = subprocess.check_output(
            ["ss", "-tinH", "state", "established", "sport", "=", f":{self.port}"], text=True)
        sent = [int(n) for n in re.findall(r"\bbytes_sent:(\d+)", output)]
        received = [int(n) for n in re.findall(r"\bbytes_received:(\d+)", output)]
        if sum(sent) > self.peak["bytes_sent"] and sum(received):
            self.peak = dict(port=self.port, connections=len(sent), bytes_sent=sum(sent), bytes_received=sum(received))

    @contextlib.contextmanager
    def watch(self):
        def poll():
            while not self.done.wait(0.1):
                self.sample()
        if not self.port:
            yield
            return
        self.sample()
        with ThreadPoolExecutor(max_workers=1) as executor:
            monitor = executor.submit(poll)
            try:
                yield
            finally:
                self.done.set()
            monitor.result()
        if not self.peak["connections"]:
            raise RuntimeError("no bidirectional traffic observed on the separate TLS read port")


def namespace():
    return os.stat("/proc/self/ns/net").st_ino


def rate_bytes(rate_mbit):
    # tc uses decimal megabits on the command line and bytes/s in netlink.
    if not rate_mbit:
        return 0
    value = rate_mbit * 125000
    if not math.isfinite(value) or not 1 <= value < 1 << 64:
        raise ValueError("--rate-mbit must be 0 or a positive rate representable in bytes/s")
    return round(value)


def netem(delay_ns, bytes_per_sec=0):
    # Equivalent to tc qdisc replace dev eth0 root netem delay ... rate ... .
    # Use rtnetlink so the test image only needs a Python interpreter.
    def attr(kind, value):
        return struct.pack("=HH", 4 + len(value), kind) + value + bytes(-len(value) % 4)

    # linux/pkt_sched.h: tc_netem_qopt and TCA_NETEM_LATENCY64 (nanoseconds).
    opts = struct.pack("=6I", 0, 10000, 0, 0, 0, 0) + attr(10, struct.pack("=q", delay_ns))
    if bytes_per_sec:
        # TCA_NETEM_RATE contains tc_netem_rate. The optional TCA_NETEM_RATE64
        # carries the full rate when it does not fit in the 32-bit field.
        opts += attr(6, struct.pack("=IiIi", min(bytes_per_sec, 0xffffffff), 0, 0, 0))
        if bytes_per_sec > 0xffffffff:
            opts += attr(8, struct.pack("=Q", bytes_per_sec))
    tcmsg = struct.pack("=BxHiIII", 0, 0, socket.if_nametoindex("eth0"), 0x10000, 0xffffffff, 0)
    payload = tcmsg + attr(1, b"netem\0") + attr(2, opts)
    # RTM_NEWQDISC, NLM_F_REQUEST | ACK | CREATE | REPLACE.
    header = struct.pack("=IHHII", 16 + len(payload), 36, 0x505, 1, 0)
    with socket.socket(socket.AF_NETLINK, socket.SOCK_RAW, socket.NETLINK_ROUTE) as route:
        route.settimeout(3)
        route.sendto(header + payload, (0, 0))
        response = route.recv(16384)
        if struct.unpack_from("=H", response, 4)[0] != 2:
            raise RuntimeError("netem configuration was not acknowledged")
        status = struct.unpack_from("=i", response, 16)[0]
        if status:
            raise OSError(-status, "netem: " + os.strerror(-status))


def anchor(host_ns, delay_ns, ports, bytes_per_sec=0):
    own = namespace()
    host = socket.gethostbyname(socket.gethostname())
    if own == host_ns or ipaddress.ip_address(host).is_loopback:
        raise RuntimeError("expected a private Docker network namespace")
    with contextlib.ExitStack() as cleanup:
        control = cleanup.enter_context(socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET))
        control.connect("/control")
        if delay_ns or bytes_per_sec:
            netem(delay_ns, bytes_per_sec)
        listeners = [cleanup.enter_context(socket.create_server((host, p), backlog=4096)) for p in ports]
        socket.send_fds(control, [json.dumps({"ip": host, "namespace": own}).encode()],
                        [s.fileno() for s in listeners])
        for s in listeners:
            s.close()
        control.recv(1)  # The coordinator keeps the namespace alive through the run.


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True).strip()


class PrivateNetwork:
    def __init__(self, root, cleanup, image, delay_ms, ports, rate_mbit=0):
        self.root = root
        self.cleanup = cleanup
        self.image = image
        self.delay_ns = round(delay_ms * 1e6)
        self.bytes_per_sec = rate_bytes(rate_mbit)
        self.control_path = root / "network.sock"
        self.network = docker("network", "create", "--internal", "djfs-private-" + secrets.token_hex(8))
        cleanup.callback(subprocess.run, ["docker", "network", "rm", self.network],
                         stdout=subprocess.DEVNULL, check=True)
        with socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET) as control:
            control.bind(str(self.control_path))
            # Only this socket is bind-mounted. The fixture directory is 0700.
            self.control_path.chmod(0o666)
            control.listen(2)
            control.settimeout(10)
            _, server, fds = self.start_anchor(control, ports)
            with contextlib.ExitStack() as descriptors:
                for fd in fds:
                    descriptors.callback(os.close, fd)
                cid, client, _ = self.start_anchor(control, [])
                if len({namespace(), server["namespace"], client["namespace"]}) != 3:
                    raise RuntimeError("test network namespaces must be distinct")
                self.docker_network = "container:" + cid
                self.host = server["ip"]
                self.info = {"client": client, "server": server, "host_namespace": namespace(),
                             "one_way_delay_ms": self.delay_ns / 1e6,
                             "rate_mbit": self.bytes_per_sec / 125000}
                self.start_relay(fds)

    def start_anchor(self, control, ports):
        cid = docker("run", "-d", "--network", self.network, "--user", "0:0", "--cap-drop", "ALL",
                     *(["--cap-add", "NET_ADMIN"] if self.delay_ns or self.bytes_per_sec else []),
                     "-e", f"DJFS_TEST_RATE_BYTES={self.bytes_per_sec}",
                     "-v", f"{self.control_path}:/control:ro", "-v", f"{Path(__file__).resolve()}:/net.py:ro",
                     "--entrypoint", "python3", self.image, "/net.py", str(namespace()),
                     str(self.delay_ns), *map(str, ports))
        self.cleanup.callback(subprocess.run, ["docker", "rm", "-f", cid], stdout=subprocess.DEVNULL)
        try:
            sock, _ = control.accept()
            self.cleanup.enter_context(sock)
            sock.settimeout(5)
            data, fds, flags, _ = socket.recv_fds(sock, 1024, len(ports))
            try:
                if flags & socket.MSG_CTRUNC or len(fds) != len(ports):
                    raise RuntimeError("incomplete network listener handoff")
                return cid, json.loads(data), fds
            except BaseException:
                for fd in fds:
                    os.close(fd)
                raise
        except (OSError, ValueError, RuntimeError) as exc:
            logs = subprocess.check_output(["docker", "logs", cid], stderr=subprocess.STDOUT, text=True)
            raise RuntimeError("private network setup failed: " + logs) from exc

    def start_relay(self, fds):
        binary = self.root / "relay"
        subprocess.run([os.getenv("GO", "go"), "build", "-o", binary,
                        Path(__file__).with_name("rpc_relay.go")], check=True)
        relay = subprocess.Popen([binary, *map(str, fds)], pass_fds=fds, stdout=subprocess.PIPE, text=True)
        self.cleanup.callback(relay.wait)
        self.cleanup.callback(relay.terminate)
        self.cleanup.enter_context(relay.stdout)
        if relay.stdout.readline().strip() != "ready":
            raise RuntimeError("private relay failed to start")


if __name__ == "__main__":
    anchor(int(sys.argv[1]), int(sys.argv[2]), [int(p) for p in sys.argv[3:]],
           int(os.getenv("DJFS_TEST_RATE_BYTES", "0")))
