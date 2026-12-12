"""Verify independent Linux FUSE mounts against a connection-limited PostgreSQL."""
import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import time

from rpc_mount import ROOT, launch, mount_fixture
from rpc_network import ReadTraffic, check_network_args, network_args


def run_client(f, binary, count, signals, tls_only):
    command = [str(binary)]
    image = os.getenv("DJFS_TEST_CLIENT_IMAGE")
    env = {"PATH": os.environ["PATH"], "GOMAXPROCS": "8", "AWS_EC2_METADATA_DISABLED": "true",
           "DJFS_SCALE_URI": f.uri, "DJFS_SCALE_COUNT": str(count), "SSL_CERT_FILE": str(f.cert),
           "DJFS_TOKEN_FILE": str(f.tokenfile), "DJFS_SCALE_SIGNALS": str(signals)}
    if tls_only or os.getenv("DJFS_LOCAL_READ") == "0":
        env["DJFS_LOCAL_READ"] = "0"
    if image:
        name = "djfs-scale-" + secrets.token_hex(6)
        env.update(SSL_CERT_FILE="/ca.pem", DJFS_TOKEN_FILE="/token", DJFS_SCALE_SIGNALS="/signals")
        command = ["docker", "run", "--name", name, "--rm", "--network", f.docker_network, "--device", "/dev/fuse",
                   "--cap-add", "SYS_ADMIN", "--security-opt", "apparmor=unconfined", "--user", "0:0",
                   "--pids-limit", "8000", "--memory", "10g", "--ulimit", "nofile=65536:65536",
                   "-v", f"{binary}:/scale-client:ro", "-v", f"{f.cert}:/ca.pem:ro",
                   "-v", f"{f.tokenfile}:/token:ro", "-v", f"{signals}:/signals",
                   *(arg for k, v in env.items() if k != "PATH" for arg in ("-e", f"{k}={v}")),
                   "--entrypoint", "/scale-client", image]
        env = os.environ
    command.extend(["-test.run", "^TestDJFSScale$", "-test.timeout=5m", "-test.v"])
    process, log = launch(f.root, f.cleanup, command, env, "scale")
    if image:
        f.cleanup.callback(subprocess.run, ["docker", "rm", "-f", name],
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return process, log


def server_pid(parent):
    children = [int(pid) for path in Path(f"/proc/{parent}/task").glob("*/children")
                for pid in path.read_text().split()]
    assert len(children) == 1, children
    return children[0]


def check_monitor_pages(f, sids):
    def fetch(query):
        with f.opener.open(f.origin + "/api/monitoring?" + query, timeout=12) as response:
            return json.load(response)

    summary = fetch("view=summary")
    assert summary["Mounts"]["Active"] == len(sids)
    assert not summary["Mounts"].get("Sessions")
    actual = []
    for offset in range(0, len(sids), 50):
        page = fetch(f"view=sessions&limit=50&offset={offset}")
        assert page["Total"] == len(sids) and page["Offset"] == offset
        assert len(page["Sessions"]) == min(50, len(sids) - offset)
        actual.extend(row["Metadata"]["SID"] for row in page["Sessions"])
    assert sorted(actual) == sids, "monitor pagination lost or duplicated a live SID"


def verify(binary, count, pool_limit, args):
    os.environ["DJFS_TEST_POOL_LIMIT"] = str(pool_limit)
    max_connections = pool_limit + 8
    with mount_fixture(postgres_options=["-c", f"max_connections={max_connections}"], network_args=args) as f:
        if f.network:
            print("Private network", json.dumps(f.network.info), flush=True)
        print(f"TLS only: {args.tls_only or os.getenv('DJFS_LOCAL_READ') == '0'}", flush=True)
        traffic = ReadTraffic(f.read_port)

        def sql(query):
            return subprocess.check_output([*f.pg_command, "-v", "ON_ERROR_STOP=1", "-c", query],
                                           text=True, timeout=10).strip()

        def sessions():
            return [int(s) for s in sql("SELECT sid FROM jfs_session2 ORDER BY sid").splitlines()]

        def expiration():
            return {int(sid): int(expire) for sid, expire in
                    (row.split("|") for row in sql("SELECT sid, expire FROM jfs_session2").splitlines())}

        def connections():
            return int(sql("SELECT count(*) FROM pg_stat_activity WHERE pid <> pg_backend_pid() "
                           "AND datname=current_database() AND backend_type='client backend'"))

        base = connections()
        peak = base
        pid = server_pid(f.console.metadata.pid)
        signals = f.root / "scale"
        signals.mkdir(mode=0o700)
        process, log = run_client(f, binary, count, signals, args.tls_only)

        def wait_until(ready):
            nonlocal peak
            deadline = time.monotonic() + 180
            while process.poll() is None and not ready():
                if time.monotonic() > deadline:
                    raise TimeoutError("scale client timeout")
                peak = max(peak, connections())
                time.sleep(0.15)
            if process.poll() or not ready():
                raise RuntimeError(f"scale client exited with status {process.poll()}")

        try:
            marker = signals / "sids"
            wait_until(marker.exists)
            ids = sorted(json.loads(marker.read_text()))
            assert len(set(ids)) == len(ids) == count and ids == sessions()
            check_monitor_pages(f, ids)
            peak = max(peak, connections())
            print(f"{count} live FUSE mounts match {count} distinct native PostgreSQL SIDs, "
                  f"metadata PID={pid}, connections={connections()}, baseline={base}", flush=True)
            if f.read_port:
                traffic.sample()
                if not traffic.peak["connections"]:
                    raise RuntimeError("no traffic on the separate TLS read port")
                print("Direct read before restart", json.dumps(traffic.peak), flush=True)
                traffic = ReadTraffic(f.read_port)
            before = expiration()
            assert sorted(before) == ids
            assert len(list((f.root / "sessions").glob("*.session"))) == count
            f.console.stop(force=True)
            assert f.console.start() != f.console_pid
            assert pid == server_pid(f.console.metadata.pid)
            assert sessions() == ids, "native sessions changed during Console restart"
            # Observe a native heartbeat for every original SID before issuing more I/O.
            deadline = time.monotonic() + 45
            while True:
                renewed = expiration()
                assert sorted(renewed) == ids, "native sessions changed during heartbeat"
                peak = max(peak, connections())
                if all(renewed[sid] > before[sid] for sid in ids):
                    break
                if time.monotonic() > deadline:
                    raise TimeoutError("not all native sessions renewed")
                time.sleep(0.5)
            print(f"{count} original SIDs renewed after Console restart", flush=True)
            (signals / "continue").touch()
            wait_until((signals / "checked").exists)
            assert sessions() == ids, "native sessions changed during cross-mount operations"
            assert pid == server_pid(f.console.metadata.pid)
            if f.read_port:
                traffic.sample()
                if not traffic.peak["connections"]:
                    raise RuntimeError("no separate TLS read traffic after restart")
                print("Direct read after restart", json.dumps(traffic.peak), flush=True)
            (signals / "unmount").touch()
            wait_until(lambda: process.poll() is not None)
            assert process.wait() == 0
            assert pid == server_pid(f.console.metadata.pid)
            assert peak <= base + pool_limit, (peak, base, pool_limit)
            for _ in range(100):
                if not sessions() and connections() <= base and not any((f.root / "sessions").glob("*.session")):
                    break
                time.sleep(0.1)
            else:
                raise AssertionError(f"{len(sessions())} SIDs and {connections()} connections after unmount")
        except BaseException:
            data = log.read_text(errors="replace")
            selected = [line for line in data.splitlines() if "djfs_scale_test.go:" in line or "panic:" in line]
            print("\n".join(selected[:20]), data[-2500:], file=sys.stderr)
            raise
        for line in log.read_text(errors="replace").splitlines():
            if "djfs_scale_test.go:" in line:
                print(line.strip())
        print(f"Console restart verified, PostgreSQL max_connections={max_connections}, "
              f"sampled peak={peak}, pool limit={pool_limit}, final={connections()}, final SIDs=0")
    print("JuiceFS schema unchanged")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--count", type=int, default=1000)
    parser.add_argument("--pool-limit", type=int, default=16)
    parser.add_argument("--client", type=Path, help="reuse a prebuilt scale test binary")
    network_args(parser)
    args = parser.parse_args()
    check_network_args(parser, args)
    if args.count < 2 or args.pool_limit < 1:
        parser.error("count must be >= 2 and pool limit must be positive")
    with tempfile.TemporaryDirectory() as tmp:
        binary = args.client.resolve() if args.client else Path(tmp) / "scale-client"
        if not args.client:
            subprocess.run([sys.executable, "-B", ROOT / "juicefs/build.py", "--go", os.getenv("GO", "go"),
                            "--scale-client", binary], check=True, cwd=ROOT)
        verify(binary, args.count, args.pool_limit, args)


if __name__ == "__main__":
    main()
