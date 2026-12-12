"""Measure upstream PostgreSQL and djfs:// on the same disposable JuiceFS volume."""

import argparse
from collections import defaultdict
import contextlib
import hashlib
import json
import math
import os
from pathlib import Path
import platform
import re
import stat
import subprocess
import sys
import tempfile
import time

from rpc_mount import CLI, docker_client, mount_client, mount_fixture

BACKENDS = ("postgres", "rpc")
OPTIONS = [
    "--cache-size", "0", "--open-cache", "0", "--negative-entry-cache", "0",
    "--prefetch", "0", "--no-bgjob", "--no-usage-report",
]
IO_OPERATIONS = ("write_fsync_close", "read_close")


def measure(samples, name, fn, *args, **kwargs):
    start = time.perf_counter_ns()
    result = fn(*args, **kwargs)
    samples[name].append(time.perf_counter_ns() - start)
    return result


def create_empty(path):
    os.close(os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o644))


def metadata(directory, count, samples):
    directory.mkdir()
    paths = [directory / f"f{i:05d}" for i in range(count)]
    children = [directory / f"d{i:05d}" for i in range(count)]
    moved = [directory / f"m{i:05d}" for i in range(count)]
    for child in children:
        measure(samples, "mkdir", os.mkdir, child)
    for path in paths:
        measure(samples, "create_close", create_empty, path)
    for path in paths:
        info = measure(samples, "stat", os.stat, path)
        assert stat.S_ISREG(info.st_mode) and info.st_size == 0
    for path in paths:
        measure(samples, "setxattr", os.setxattr, path, b"user.test", b"benchmark")
    for path in paths:
        value = measure(samples, "getxattr", os.getxattr, path, b"user.test")
        assert value == b"benchmark"
    for source, target in zip(paths, moved):
        measure(samples, "rename", os.rename, source, target)
    expected = {p.name for p in moved + children}
    for _ in range(count):
        names = measure(samples, "listdir", os.listdir, directory)
        assert len(names) == len(expected) and set(names) == expected
    for path in moved:
        measure(samples, "unlink", os.unlink, path)
    for child in children:
        measure(samples, "rmdir", os.rmdir, child)
    assert not os.listdir(directory)
    directory.rmdir()


def write_file(path, payload):
    with path.open("xb") as stream:
        written = stream.write(payload)
        stream.flush()
        os.fsync(stream.fileno())
    return written


def run_round(mounts, sequence, count, files, body, samples):
    order = BACKENDS if sequence % 2 == 0 else BACKENDS[::-1]
    for backend in order:
        folder = mounts[backend] / f"metadata-{sequence}-{backend[0]}"
        metadata(folder, count, samples[backend])
    # Each file is new and is read exactly once by the opposite FUSE mount.
    # The reader cannot serve it from the writer's kernel page cache.
    # Alternate the writer for every file so that short periods of disk
    # contention affect both clients. The first writer swaps every round.
    for i in range(files):
        for writer, reader in (order, order[::-1]):
            name = f"payload-{sequence}-{writer[0]}-{i}"
            data = hashlib.sha256(name.encode()).digest() + body
            target = mounts[writer] / name
            written = measure(samples[writer], "write_fsync_close", write_file, target, data)
            result = measure(samples[reader], "read_close", (mounts[reader] / name).read_bytes)
            assert written == len(data) and result == data, name
            target.unlink()


def statistics(latencies, mib):
    ordered = sorted(latencies)
    count = len(ordered)
    rate = count * 1e9 / sum(ordered)
    result = {"samples": count, "ops_per_second": rate}
    if mib:
        result["MiB_per_second"] = rate * mib
    for percentile in (50, 95, 99):
        result[f"p{percentile}_ms"] = ordered[math.ceil(percentile * count / 100) - 1] / 1e6
    return result


def rpc_environment(cert, tokenfile):
    client_env = {k: v for k, v in os.environ.items() if not k.startswith(("META_PASSWORD", "AWS_", "MINIO_"))}
    client_env.update(SSL_CERT_FILE=str(cert), DJFS_TOKEN_FILE=str(tokenfile), AWS_EC2_METADATA_DISABLED="true")
    return client_env


def client_versions(binaries, configs):
    versions = {k: subprocess.check_output([v, "version"], text=True).strip() for k, v in binaries.items()}
    expected = r"1\.4\.2(?:\+\S+)?"
    if not re.fullmatch("juicefs version " + expected, versions["postgres"]):
        raise RuntimeError(f"benchmark requires an upstream JuiceFS v1.4.2 CLI: {versions['postgres']}")
    mount_versions = {name: config["Version"] for name, config in configs.items()}
    if not all(re.fullmatch(expected, version) for version in mount_versions.values()):
        raise RuntimeError(f"both mounts must use JuiceFS v1.4.2: {mount_versions}")
    return versions, mount_versions


def benchmark(args, upstream, db, uri, cert, tokenfile, admin_env):
    client_env = rpc_environment(cert, tokenfile)
    with tempfile.TemporaryDirectory() as temp, contextlib.ExitStack() as cleanup:
        mounts = {
            "postgres": mount_client(Path(temp), cleanup, upstream, db, admin_env, "native", OPTIONS),
            "rpc": mount_client(Path(temp), cleanup, CLI, uri, client_env, "remote", OPTIONS),
        }
        configs = {name: json.loads((mount / ".config").read_bytes()) for name, mount in mounts.items()}
        versions, mount_versions = client_versions({"postgres": upstream, "rpc": CLI}, configs)
        formats = [config["Format"] for config in configs.values()]
        assert formats[0]["UUID"] and formats[0]["UUID"] == formats[1]["UUID"]
        body = hashlib.shake_256(b"djfs-benchmark").digest((args.size_mib << 20) - 32)
        run_round(mounts, -1, 5, 2, body, {key: defaultdict(list) for key in BACKENDS})
        samples = {key: defaultdict(list) for key in BACKENDS}
        for sequence in range(args.rounds):
            run_round(mounts, sequence, args.metadata, args.files, body, samples)
    results = {}
    for name in samples["postgres"]:
        io = name in IO_OPERATIONS
        rows = {k: statistics(samples[k][name], args.size_mib if io else 0) for k in BACKENDS}
        assert all(row["samples"] == args.rounds * (args.files if io else args.metadata) for row in rows.values())
        results[name] = rows
    return {
        "versions": versions, "mount_versions": mount_versions,
        "kernel": platform.release(), "volume_uuid": formats[0]["UUID"],
        "storage": formats[0]["Storage"], "trash_days": formats[0].get("TrashDays", 0),
        "rounds": args.rounds, "metadata_per_round": args.metadata, "files_per_round": args.files,
        "file_size_MiB": args.size_mib, "concurrency": 1, "listdir_entries": 2 * args.metadata,
        "cache": "attr, entry, dir-entry, negative-entry, open, local block cache and prefetch disabled. "
                 "Cross-mount first reads. Host, PostgreSQL and MinIO caches retained.",
        "measurement": "Writers alternate per file, first client alternates per round. "
                       "Five metadata and two file warm-ups per client excluded. "
                       "Throughput uses summed call durations. Nearest-rank latency percentiles. "
                       "Write includes exclusive creation, fsync and close. Read includes open and close.",
        "results": results, "samples_ns": samples,
    }


def report(data, raw):
    if raw:
        print(json.dumps(data))
        return
    print(f"JuiceFS v1.4.2, one shared volume, {data['rounds']} alternating rounds, "
          f"one outstanding operation, {data['file_size_MiB']} MiB/file, {data['listdir_entries']} entries/listdir")
    print(data["cache"])
    print(data["measurement"])
    print(f"{'operation':<19} {'client':<9} {'n':>6} {'ops/s':>10} {'MiB/s':>9} {'p50 ms':>9} {'p95 ms':>9} {'p99 ms':>9}")
    for name, clients in data["results"].items():
        for client, row in clients.items():
            bandwidth = f"{row['MiB_per_second']:.2f}" if "MiB_per_second" in row else "-"
            print(f"{name:<19} {client:<9} {row['samples']:>6} {row['ops_per_second']:>10.2f} "
                  f"{bandwidth:>9} {row['p50_ms']:>9.3f} {row['p95_ms']:>9.3f} {row['p99_ms']:>9.3f}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--rounds", type=int, default=4)
    parser.add_argument("--metadata", type=int, default=50, help="operations per metadata task per round")
    parser.add_argument("--files", type=int, default=25, help="file samples per direction per round")
    parser.add_argument("--size-mib", type=int, default=4)
    parser.add_argument("--json", action="store_true", help="include raw latency samples in nanoseconds")
    parser.add_argument("--client", nargs=2, help=argparse.SUPPRESS)
    args = parser.parse_args()
    if min(args.metadata, args.files, args.size_mib, args.rounds) <= 0:
        parser.error("sample counts and file size must be positive")
    reference = os.getenv("JUICEFS_UPSTREAM_CLI")
    if not reference:
        parser.error("set JUICEFS_UPSTREAM_CLI to the original JuiceFS v1.4.2 binary")
    upstream = Path(reference).resolve(strict=True)
    if upstream.samefile(CLI):
        parser.error("provide a separate upstream CLI")
    if args.client:
        report(benchmark(args, upstream, *args.client, Path("/client/ca.pem"), Path("/client/volume.token"), os.environ), args.json)
        return
    with mount_fixture() as fixture:
        image = os.getenv("DJFS_TEST_CLIENT_IMAGE")
        if image:
            options = [
                "-v", f"{upstream}:/reference-cli:ro", "-e", "JUICEFS_UPSTREAM_CLI=/reference-cli",
                "-v", f"{fixture.cert}:/client/ca.pem:ro", "-v", f"{fixture.tokenfile}:/client/volume.token:ro",
                "-e", "META_PASSWORD", "-e", "AWS_ACCESS_KEY_ID", "-e", "AWS_SECRET_ACCESS_KEY",
            ]
            docker_client(image, CLI, options, [*sys.argv[1:], "--client", fixture.db, fixture.uri],
                          env=fixture.admin_env, script="rpc_benchmark.py")
        else:
            report(benchmark(args, upstream, fixture.db, fixture.uri, fixture.cert, fixture.tokenfile,
                             fixture.admin_env), args.json)


if __name__ == "__main__":
    main()
