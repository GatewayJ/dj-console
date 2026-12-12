"""Interleave upstream, previous RPC and current RPC metadata reads on the same files."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import contextlib
import errno
import itertools
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile
import threading
import time

from rpc_benchmark import OPTIONS, rpc_environment, statistics
from rpc_mount import CLI, docker_client, mount_client, mount_fixture, port
from rpc_restart import ConsoleProcess, previous_cli
from rpc_network import ReadTraffic, check_network_args, namespace, network_args


def verify_visibility(root, direct, remote):
    """Exercise path and descriptor revalidation across independent mounts."""
    root.chmod(0o755)
    folder = direct / "visibility"
    folder.mkdir()
    folder.chmod(0o755)
    path = folder / "item"
    peer = remote / folder.name / path.name
    path.write_bytes(b"abc")
    path.chmod(0o644)
    old = peer.stat()
    assert (old.st_ino, old.st_size, stat.S_IMODE(old.st_mode)) == (path.stat().st_ino, 3, 0o644)
    fd = os.open(peer, os.O_PATH)
    try:
        path.chmod(0o640)
        os.truncate(path, 129)
        got = os.fstat(fd)
        assert (got.st_ino, got.st_size, stat.S_IMODE(got.st_mode)) == (old.st_ino, 129, 0o640)
        prior = folder / "prior"
        os.link(path, prior)
        replacement = folder / "replacement"
        replacement.write_bytes(b"replaced")
        replacement.replace(path)
        got = peer.stat()
        assert got.st_ino != old.st_ino and got.st_ino == path.stat().st_ino and got.st_size == 8
        held, current = os.fstat(fd), prior.stat()
        assert (held.st_ino, held.st_nlink) == (current.st_ino, current.st_nlink)
    finally:
        os.close(fd)

    # An unprivileged kernel caller must lose and regain traversal immediately.
    probe = """import os, sys
try:
    os.stat(sys.argv[1])
    code = 0
except OSError as exc:
    code = exc.errno
assert code == int(sys.argv[2]), (code, sys.argv[2])
"""
    for mode, expected in ((0o755, 0), (0o700, errno.EACCES), (0o755, 0)):
        folder.chmod(mode)
        subprocess.run([sys.executable, "-c", probe, peer, str(expected)], check=True,
                       user=12345, group=12346, extra_groups=[])
    path.unlink()
    try:
        peer.stat()
    except FileNotFoundError:
        return
    raise AssertionError("RPC mount returned a stale inode after direct unlink")


def compare(args, db, previous, current, cert, tokenfile, env):
    rpc_env = rpc_environment(cert, tokenfile)
    if args.tls_only:
        rpc_env["DJFS_LOCAL_READ"] = "0"
    if args.cross_version:
        previous, current = current, previous
    with tempfile.TemporaryDirectory() as temp, contextlib.ExitStack() as cleanup:
        root = Path(temp)
        mounts = {
            "postgres": mount_client(root, cleanup, args.upstream, db, env, "postgres", OPTIONS),
            "before": mount_client(root, cleanup, previous_cli(args.previous), previous, rpc_env, "before", OPTIONS),
            "after": mount_client(root, cleanup, CLI, current, rpc_env, "after", OPTIONS),
        }
        if args.cross_version:
            mounts["previous_cli_current_server"] = mounts.pop("before")
            mounts["current_cli_previous_server"] = mounts.pop("after")
        volumes = {json.loads((m / ".config").read_bytes())["Format"]["UUID"] for m in mounts.values()}
        assert len(volumes) == 1 and all(volumes)
        if args.check_visibility:
            verify_visibility(root, mounts["postgres"], mounts["current_cli_previous_server" if args.cross_version else "after"])
        files = [Path(f"folder-{i}") / "item" for i in range(args.workers)]
        inodes = []
        names = {"item"}
        if args.operation == "listdir":
            names.update(f"item-{i}" for i in range(1, args.entries))
        attr = b"\x00djfs\xff"

        for path in files:
            target = mounts["postgres"] / path
            target.parent.mkdir()
            target.touch()
            if args.operation == "listdir":
                for name in sorted(names - {"item"}):
                    (target.parent / name).touch()
            elif args.operation == "getxattr":
                os.setxattr(target, b"user.test", attr)
            inodes.append(target.stat().st_ino)
        assert len(set(inodes)) == len(files)
        samples = {k: [] for k in mounts}
        durations = {k: [] for k in mounts}
        pool = cleanup.enter_context(ThreadPoolExecutor(max_workers=args.workers))

        def worker(path, inode, barrier):
            times = []
            if args.operation == "stat":
                operation, params = os.stat, (path,)
            elif args.operation == "listdir":
                operation, params = os.listdir, (path.parent,)
            else:
                operation, params = os.getxattr, (path, b"user.test")
            assert path.stat().st_ino == inode
            barrier.wait(timeout=10)
            start = time.perf_counter_ns()
            for _ in range(args.count):
                begin = time.perf_counter_ns()
                info = operation(*params)
                times.append(time.perf_counter_ns() - begin)
                if args.operation == "stat":
                    assert info.st_ino == inode and info.st_size == 0
                elif args.operation == "listdir":
                    assert len(info) == len(names) and set(info) == names
                else:
                    assert info == attr
            return start, time.perf_counter_ns(), times

        # Measure both directions on the private client interface. Capture
        # the initial counters after all per-worker inode checks, before timing.
        traffic = {k: {"rx": 0, "tx": 0} for k in mounts}
        counters = {d: Path(f"/sys/class/net/eth0/statistics/{d}_bytes") for d in ("rx", "tx")}

        def run(key, record):
            start_bytes = {}

            def snapshot():
                for direction, counter in counters.items():
                    start_bytes[direction] = int(counter.read_text())

            barrier = threading.Barrier(args.workers, action=snapshot if args.isolated_network and record else None)
            tasks = [pool.submit(worker, mounts[key] / path, inode, barrier)
                     for path, inode in zip(files, inodes)]
            results = [task.result() for task in tasks]
            if record:
                for direction, start in start_bytes.items():
                    traffic[key][direction] += int(counters[direction].read_text()) - start
                durations[key].append(max(r[1] for r in results) - min(r[0] for r in results))
                for _, _, times in results:
                    samples[key].extend(times)

        for key in mounts:
            run(key, False)
        orders = list(itertools.permutations(mounts)) * args.cycles
        for order in orders:
            for key in order:
                run(key, True)
        results = {k: statistics(v, 0) for k, v in samples.items()}
        for k, times in samples.items():
            assert len(times) == len(orders) * args.count * args.workers
            # Parallel call latencies overlap. Use elapsed wall time for throughput.
            results[k]["ops_per_second"] = len(times) * 1e9 / sum(durations[k])
        return {
            "client_namespace": namespace(), "volume_uuid": volumes.pop(), "inodes": inodes, "orders": orders,
            "visibility_checked": args.check_visibility, "tls_only": args.tls_only,
            "operation": args.operation, "workers": args.workers,
            "entries": len(names), f"{args.operation}_per_worker_per_round": args.count,
            "results": results, "samples_ns": samples, "rounds_ns": durations,
            **({"interface_bytes": traffic} if args.isolated_network else {}),
        }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--operation", choices=("stat", "getxattr", "listdir"), default="stat")
    parser.add_argument("--cross-version", action="store_true", help="test each RPC client against the other server")
    network_args(parser)
    parser.add_argument("--check-visibility", action="store_true", help="test direct mutations before timing (Linux root client)")
    parser.add_argument("--entries", type=int, default=100, help="files in each listdir directory")
    parser.add_argument("--previous", type=Path, required=True, help="directory with the previous CLI and juicefs-console")
    parser.add_argument("--cycles", type=int, default=3, help="complete cycles of all six possible mount orders")
    parser.add_argument("--count", type=int, default=100, help="calls per worker in each order")
    parser.add_argument("--workers", type=int, default=1, help="concurrent callers per mount, one path per caller")
    parser.add_argument("--client", nargs=3, help=argparse.SUPPRESS)
    args = parser.parse_args()
    if min(args.cycles, args.count, args.workers, args.entries) < 1 or not os.getenv("JUICEFS_UPSTREAM_CLI"):
        parser.error("positive cycles, count, workers, entries, and JUICEFS_UPSTREAM_CLI are required")
    args.upstream = Path(os.environ["JUICEFS_UPSTREAM_CLI"]).resolve(strict=True)
    args.previous = args.previous.resolve(strict=True)
    if any(a.samefile(b) for a, b in itertools.combinations((args.upstream, previous_cli(args.previous), CLI), 2)):
        parser.error("provide three separate CLI binaries")
    if args.client:
        print(json.dumps(compare(args, *args.client, "/ca.pem", "/volume.token", os.environ)))
        return
    check_network_args(parser, args)
    os.environ.setdefault("DJFS_TEST_POOL_LIMIT", "16")
    old_port = port()
    with mount_fixture(network_args=args, extra_ports=[old_port]) as f:
        # Each Console uses its own management schema and session directory.
        # The mount token, JuiceFS volume, PostgreSQL and object store are shared.
        root = f.root / "previous"
        root.mkdir(mode=0o700)
        for name in ("key", "cert.pem", "tls.key"):
            shutil.copyfile(f.root / name, root / name)
        cfg = json.loads((f.root / "config.json").read_text())
        cfg["postgres"]["console"]["schema"] = "previous_console"
        (root / "config.json").write_text(json.dumps(cfg))
        old = ConsoleProcess(root, f.cleanup, old_port, f.admin_env, binaries=args.previous)
        old.start()
        uri = f.uri.replace(f":{f.console.port}/", f":{old.port}/")
        assert uri != f.uri
        image = os.getenv("DJFS_TEST_CLIENT_IMAGE")
        traffic = ReadTraffic(f.read_port)
        with traffic.watch():
            if image:
                options = [
                    "-v", f"{args.upstream}:/upstream:ro", "-e", "JUICEFS_UPSTREAM_CLI=/upstream",
                    "-v", f"{old.cli}:/previous/{old.cli.name}:ro", "-v", f"{f.cert}:/ca.pem:ro",
                    "-v", f"{f.tokenfile}:/volume.token:ro", "-e", "META_PASSWORD",
                    "-e", "AWS_ACCESS_KEY_ID", "-e", "AWS_SECRET_ACCESS_KEY",
                ]
                data = json.loads(docker_client(image, CLI, options, [
                    "--previous", "/previous", "--cycles", str(args.cycles), "--count", str(args.count),
                    *(["--tls-only"] if args.tls_only else []),
                    *(["--isolated-network"] if args.isolated_network else []),
                    *(["--check-visibility"] if args.check_visibility else []),
                    *(["--cross-version"] if args.cross_version else []),
                    "--operation", args.operation, "--entries", str(args.entries),
                    "--workers", str(args.workers), "--client", f.db, uri, f.uri,
                ], env=f.admin_env, script="rpc_stat.py", network=f.docker_network, capture=True))
            else:
                data = compare(args, f.db, uri, f.uri, f.cert, f.tokenfile, f.admin_env)
        if f.network:
            data["network"] = f.network.info
            assert data["client_namespace"] == f.network.info["client"]["namespace"]
        if f.read_port:
            data["direct_read"] = traffic.peak
        print(json.dumps(data))


if __name__ == "__main__":
    main()
