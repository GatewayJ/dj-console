"""Check Console restarts and metadata worker loss with a real Linux FUSE client."""
import contextlib
import errno
import os
from pathlib import Path
import signal
import subprocess
import sys

from rpc_benchmark import OPTIONS, rpc_environment
from rpc_mount import CLI, mount_client, mount_fixture, wait_for
from rpc_restart import verify_restarts


def kill_worker(console):
    supervisor = console.metadata
    children = subprocess.check_output(["pgrep", "-P", str(supervisor.pid)], text=True).split()
    assert len(children) == 1, children
    pid = int(children[0])
    with contextlib.ExitStack() as cleanup:
        fd = os.pidfd_open(pid)
        cleanup.callback(os.close, fd)
        proc = Path("/proc") / str(pid)
        assert (proc / "exe").samefile(console.cli)
        assert (proc / "fd/4").samefile(console.root / "sessions/metadata.lock")
        signal.pidfd_send_signal(fd, signal.SIGKILL)
    assert supervisor.wait(timeout=10) != 0


def expect_stale(path):
    for _ in range(2):
        try:
            path.read_bytes()
        except OSError as error:
            assert error.errno == errno.ESTALE, error
        else:
            raise AssertionError("old mount read succeeded after metadata worker loss")


def verify_worker_loss(fixture):
    env = rpc_environment(fixture.cert, fixture.tokenfile)
    name = "synced-data"
    data = os.urandom(256 * 1024)
    with contextlib.ExitStack() as cleanup:
        old = mount_client(fixture.root, cleanup, CLI, fixture.uri, env, "old", OPTIONS)
        with (old / name).open("xb", buffering=0) as file:
            assert file.write(data) == len(data)
            os.fsync(file.fileno())
        console = fixture.console
        kill_worker(console)
        console.start_metadata()
        subprocess.run([sys.executable, __file__, "--expect-stale", old / name], check=True, timeout=30)
        new = mount_client(fixture.root, cleanup, CLI, fixture.uri, env, "new", OPTIONS)
        assert (new / name).read_bytes() == data
        assert console.process.poll() is None
        hint = "Mount session lost (ESTALE). Unmount and remount"
        log = fixture.root / "old.log"
        wait_for(lambda: hint in log.read_text(), console.process, log)
    assert log.read_text().count(hint) == 1
    assert hint not in (fixture.root / "new.log").read_text()
    print("PASS worker loss returned ESTALE, logged the remount hint once and preserved fsynced data", flush=True)


def run():
    with mount_fixture(pool_limit=8) as f:
        subprocess.run([f.formatter, "config", "--yes", "--trash-days", "0", f.db],
                       env=f.admin_env, check=True)
        verify_restarts(f.console, f.console_pid, f.root, f.cert, f.tokenfile, f.uri, f.pg_command, image=None)
        verify_worker_loss(f)


if __name__ == "__main__":
    if sys.argv[1:2] == ["--expect-stale"]:
        expect_stale(Path(sys.argv[2]))
    else:
        run()
