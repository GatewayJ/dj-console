"""Keep two real Linux FUSE clients mounted across two Console restarts."""
import concurrent.futures
import contextlib
import errno
import fcntl
import os
from pathlib import Path
import secrets
import socket
import signal
import subprocess
import sys
import tempfile
import time

from rpc_mount import CLI, ROOT, docker_client, launch, listening, mount_client, wait_for


def previous_cli(directory):
    current = directory / "djfs"
    return current if current.is_file() else directory / "juicefs"


class ConsoleProcess:
    def __init__(self, root, cleanup, port, env, *, binaries=None, pool_limit=None):
        self.root, self.cleanup, self.port, self.env = root, cleanup, port, env
        self.cli = previous_cli(binaries) if binaries else CLI
        self.console = (binaries or ROOT / "bin") / "juicefs-console"
        self.process = None
        self.metadata = None
        self.pool_limit = pool_limit or os.getenv("DJFS_TEST_POOL_LIMIT")
        if self.pool_limit:
            self.start_metadata()

    def start_metadata(self):
        self.metadata, log = launch(self.root, self.cleanup, [
            self.console, "meta-server", "-juicefs", self.cli,
            "-mount-state-dir", self.root / "sessions", "-max-open-conns", str(self.pool_limit),
        ], self.env, "metadata")

        def ready():
            with socket.socket(socket.AF_UNIX) as sock:
                sock.settimeout(1)
                sock.connect(str(self.root / "sessions/metadata.sock"))
            return True

        wait_for(ready, self.metadata, log)

    def start(self):
        self.process, log = launch(self.root, self.cleanup, [
            self.console, "-juicefs", self.cli, "-config", self.root / "config.json",
            "-listen", f"127.0.0.1:{self.port}", "-tls-cert", self.root / "cert.pem",
            "-tls-key", self.root / "tls.key", "-mount-state-dir", self.root / "sessions",
            *(["-external-meta-server"] if self.metadata else []),
        ], self.env, "console")
        wait_for(lambda: listening(self.port), self.process, log)
        return self.process.pid

    def stop(self, force):
        self.process.send_signal(signal.SIGKILL if force else signal.SIGTERM)
        self.process.wait(timeout=15)


class ContainerConsole:
    def __init__(self, root, cleanup, port, env, image, *, read_port=None):
        self.port = port
        state = root / "sessions"
        state.mkdir(mode=0o700)
        common = [
            "--network=host", "--user", f"{os.getuid()}:{os.getgid()}",
            "-v", f"{state}:/sessions", "-v", f"{ROOT}/bin/juicefs-console:/usr/local/bin/juicefs-console:ro",
            "-v", f"{CLI}:/usr/local/bin/djfs:ro", "--entrypoint", "/usr/local/bin/juicefs-console",
        ]
        name = "djfs-test-" + secrets.token_hex(6)
        self.name = name
        for suffix in ("-workers", ""):
            cleanup.callback(subprocess.run, ["docker", "rm", "-f", name + suffix],
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        read_options = []
        if read_port:
            read_options = [
                "-v", f"{root / 'cert.pem'}:/config/cert.pem:ro", "-v", f"{root / 'tls.key'}:/config/tls.key:ro",
                "-e", f"DJFS_READ_LISTEN=127.0.0.1:{read_port}",
                "-e", "DJFS_READ_TLS_CERT=/config/cert.pem", "-e", "DJFS_READ_TLS_KEY=/config/tls.key",
            ]
        subprocess.run(["docker", "run", "-d", "--name", name + "-workers", *common, *read_options, image,
                        "meta-server", "-mount-state-dir", "/sessions"],
                       check=True, stdout=subprocess.DEVNULL)
        mounts = [arg for f in ("config.json", "cert.pem", "tls.key", "key")
                  for arg in ("-v", f"{root / f}:/config/{f}:ro")]
        subprocess.run(["docker", "create", "--name", name, *common, "-e", "META_PASSWORD", *mounts, image,
                        "-config", "/config/config.json", "-listen", f"127.0.0.1:{port}",
                        "-tls-cert", "/config/cert.pem", "-tls-key", "/config/tls.key",
                        "-mount-state-dir", "/sessions", "-external-meta-server"],
                       env=env, check=True, stdout=subprocess.DEVNULL)

    def start(self):
        subprocess.run(["docker", "start", self.name], check=True, stdout=subprocess.DEVNULL)
        for _ in range(150):
            try:
                if listening(self.port):
                    return int(subprocess.check_output(
                        ["docker", "inspect", "-f", "{{.State.Pid}}", self.name]))
            except OSError:
                time.sleep(0.1)
        raise RuntimeError(subprocess.check_output(["docker", "logs", self.name], stderr=subprocess.STDOUT))

    def stop(self, force):
        subprocess.run(["docker", "kill" if force else "stop", self.name],
                       check=True, stdout=subprocess.DEVNULL)


MARKER_TIMEOUT = 45


def wait_marker(path, future=None, *, timeout=MARKER_TIMEOUT):
    deadline = time.monotonic() + timeout
    while not path.exists():
        if (path.parent / "abort").exists():
            raise RuntimeError("restart verification interrupted")
        if future is not None and future.done():
            future.result()
            raise AssertionError(f"client exited before {path.name}")
        if time.monotonic() > deadline:
            raise TimeoutError(path.name)
        time.sleep(0.05)


def check_locks(path, blocked):
    with path.open("r+b", buffering=0) as other:
        for lock in (lambda op: fcntl.flock(other, op),
                     lambda op: fcntl.lockf(other, op, 32, 4096)):
            try:
                lock(fcntl.LOCK_EX | fcntl.LOCK_NB)
            except OSError as error:
                assert blocked and error.errno in (errno.EAGAIN, errno.EACCES), error
            else:
                assert not blocked, "second mount acquired an existing lock"
                lock(fcntl.LOCK_UN)


def mount_ids(paths):
    return {fields[4]: int(fields[0]) for line in Path("/proc/self/mountinfo").read_text().splitlines()
            if (fields := line.split())[4] in {str(p) for p in paths}}


def client(uri, cert, tokenfile, signals):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("META_PASSWORD", "AWS_", "MINIO_"))}
    env.update(SSL_CERT_FILE=str(cert), DJFS_TOKEN_FILE=str(tokenfile), AWS_EC2_METADATA_DISABLED="true")
    with tempfile.TemporaryDirectory() as temp, contextlib.ExitStack() as cleanup:
        one, two = [mount_client(Path(temp), cleanup, CLI, uri, env, name, ["--cache-size", "0"])
                    for name in ("first", "second")]
        # Keep FUSE file descriptors out of the process that restarts the Console.
        # Linux may flush inherited FUSE descriptors when a subprocess closes them.
        subprocess.run([sys.executable, __file__, "--exercise", one, two, signals],
                       check=True, timeout=150)


def exercise_mounts(one, two, signals):
    mounts = mount_ids([one, two])
    assert len(mounts) == 2
    with (one / "restart-lock").open("x+b", buffering=0) as held, \
         (one / "restart-unlinked").open("x+b", buffering=0) as unlinked:
        held.write(b"before")
        unlinked.write(b"unlinked")
        os.fsync(held.fileno())
        os.fsync(unlinked.fileno())
        (one / "restart-unlinked").unlink()
        inode = os.fstat(unlinked.fileno()).st_ino
        fcntl.flock(held, fcntl.LOCK_EX)
        fcntl.lockf(held, fcntl.LOCK_EX, 32, 4096)
        def contender(blocked):
            subprocess.run([sys.executable, __file__, "--locks", two / "restart-lock", str(int(blocked))],
                           check=True, timeout=15)
        contender(True)
        for step in (1, 2):
            (signals / f"ready-{step}").touch()
            wait_marker(signals / f"down-{step}")
            (signals / f"attempt-{step}").touch()
            (one / f"during-outage-{step}").mkdir()
            assert (two / f"during-outage-{step}").is_dir()
            contender(True)
            assert mount_ids([one, two]) == mounts
            assert os.fstat(unlinked.fileno()).st_ino == inode
            assert os.fstat(unlinked.fileno()).st_nlink == 0
            assert not (two / "restart-unlinked").exists()
            assert os.pread(held.fileno(), 6, 0) == b"before"
            assert os.pread(unlinked.fileno(), 8, 0) == b"unlinked"
            data = bytes([step]) * (2**20 + 7)
            for fd in (held.fileno(), unlinked.fileno()):
                assert os.pwrite(fd, data, 8192) == len(data)
                os.fsync(fd)
                assert os.pread(fd, len(data), 8192) == data
            with (two / "restart-lock").open("rb", buffering=0) as reader:
                assert os.pread(reader.fileno(), len(data), 8192) == data
            (signals / f"done-{step}").touch()
            wait_marker(signals / f"checked-{step}")
        fcntl.lockf(held, fcntl.LOCK_UN, 32, 4096)
        fcntl.flock(held, fcntl.LOCK_UN)
        contender(False)
    print(f"FUSE mount IDs {list(mounts.values())}, open unlinked inode {inode}; lock release verified", flush=True)


def verify_restarts(server, pid, root, cert, tokenfile, uri, pg_command, image, refresh_sts=None):
    signals = root / "signals"
    signals.mkdir()
    # The container client writes markers using its own UID.
    signals.chmod(0o777)
    def run_client():
        if image:
            opts = ["-v", f"{root / 'client'}:/client:ro", "-v", f"{signals}:/signals"]
            docker_client(image, CLI, opts, [uri], script="rpc_restart.py")
        else:
            client(uri, cert, tokenfile, signals)

    sql = ("SELECT 'session', sid, 0, '' FROM jfs_session2 UNION ALL "
           "SELECT 'flock', sid, inode, owner::text FROM jfs_flock UNION ALL "
           "SELECT 'plock', sid, inode, owner::text FROM jfs_plock UNION ALL "
           "SELECT 'sustained', sid, inode, '' FROM jfs_sustained ORDER BY 1,2,3,4")
    def rows():
        return subprocess.check_output([*pg_command, "-c", sql], text=True).splitlines()

    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
        future = pool.submit(run_client)
        stopped = False
        try:
            for step in (1, 2):
                wait_marker(signals / f"ready-{step}", future)
                before = rows()
                labels = [r.split("|")[0] for r in before]
                assert sorted(labels) == ["flock", "plock", "session", "session", "sustained"], before
                server.stop(force=step == 2)
                stopped = True
                with socket.socket() as check:
                    assert check.connect_ex(("127.0.0.1", server.port)) == errno.ECONNREFUSED
                assert rows() == before
                (signals / f"down-{step}").touch()
                wait_marker(signals / f"attempt-{step}", future)
                time.sleep(1)
                assert not (signals / f"done-{step}").exists()
                if future.done():
                    future.result()
                next_pid = server.start()
                stopped = False
                assert next_pid != pid
                wait_marker(signals / f"done-{step}", future)
                assert rows() == before
                if refresh_sts:
                    refresh_sts()
                print(f"{type(server).__name__} PID {pid} -> {next_pid}, step {step}: {before}", flush=True)
                pid = next_pid
                (signals / f"checked-{step}").touch()
            future.result(timeout=40)
        finally:
            (signals / "abort").touch()
            if stopped:
                server.start()


if __name__ == "__main__":
    if sys.argv[1] == "--locks":
        check_locks(Path(sys.argv[2]), bool(int(sys.argv[3])))
    elif sys.argv[1] == "--exercise":
        exercise_mounts(*(Path(arg) for arg in sys.argv[2:]))
    else:
        client(sys.argv[1], Path("/client/ca.pem"), Path("/client/volume.token"), Path("/signals"))
