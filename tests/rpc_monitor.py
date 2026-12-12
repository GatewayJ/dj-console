"""Browser and API checks with live FUSE mounts on a disposable HTTPS Console."""
import concurrent.futures
import contextlib
import fcntl
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import urllib.error

from rpc_benchmark import OPTIONS, rpc_environment
from rpc_mount import CLI, ROOT, docker_client, mount_client, mount_fixture
from rpc_restart import MARKER_TIMEOUT, wait_marker

BROWSER_TIMEOUT = 90
# The active phase includes a snapshot, Console shutdown, startup and login.
RESTART_MARKER_TIMEOUT = BROWSER_TIMEOUT + 75
FINISH_MARKER_TIMEOUT = BROWSER_TIMEOUT + 15
# Allow both file probes to complete before their ready and resumed markers.
EXERCISE_TIMEOUT = RESTART_MARKER_TIMEOUT + FINISH_MARKER_TIMEOUT + 2 * MARKER_TIMEOUT


def client(uri, signals, cert, token):
    with tempfile.TemporaryDirectory() as temp, contextlib.ExitStack() as cleanup:
        env = rpc_environment(cert, token)
        env["DJFS_LOCAL_READ"] = "0"
        first, second = [mount_client(Path(temp), cleanup, CLI, uri, env, "monitor-" + str(i), OPTIONS)
                         for i in range(2)]
        subprocess.run([sys.executable, __file__, "exercise", first, second, signals],
                       check=True, timeout=EXERCISE_TIMEOUT)


def exercise_mounts(first, second, signals):
    with (first / "sample").open("w+b", buffering=0) as file:
        file.write(b"monitor")
        os.fsync(file.fileno())
        fcntl.flock(file, fcntl.LOCK_EX)
        fcntl.lockf(file, fcntl.LOCK_EX, 4)
        assert (second / "sample").read_bytes() == b"monitor"
        for _ in range(12):
            assert os.fstat(file.fileno()).st_size == 7
            assert (second / "sample").stat().st_size == 7
        (signals / "ready").touch()
        wait_marker(signals / "restart", timeout=RESTART_MARKER_TIMEOUT)
        file.write(b"ing")
        os.fsync(file.fileno())
        assert (second / "sample").read_bytes() == b"monitoring"
        (signals / "resumed").touch()
        wait_marker(signals / "finish", timeout=FINISH_MARKER_TIMEOUT)


def run():
    args = SimpleNamespace(direct_read=True, isolated_network=False)
    with mount_fixture(network_args=args) as f:
        signals = f.root / "markers"
        signals.mkdir()
        signals.chmod(0o777)
        credentials = json.loads((f.root / "config.json").read_text())["admin"]
        image = os.getenv("DJFS_TEST_CLIENT_IMAGE")

        def mount():
            if not image:
                return client(f.uri, signals, f.cert, f.tokenfile)
            options = ["-v", f"{f.cert}:/ca.pem:ro", "-v", f"{f.tokenfile}:/token:ro",
                       "-v", f"{signals}:/markers"]
            docker_client(image, CLI, options, ["client", f.uri], script="rpc_monitor.py",
                          timeout=EXERCISE_TIMEOUT + 2 * MARKER_TIMEOUT)

        def browser(script, phase):
            data = dict(credentials, origin=f.origin, volume=f.volume, phase=phase)
            subprocess.run(["node", f"tests/{script}.mjs"], cwd=ROOT / "frontend", check=True,
                           input=json.dumps(data), text=True, timeout=BROWSER_TIMEOUT)

        def snapshot():
            with f.opener.open(f.origin + "/api/monitoring", timeout=10) as resp:
                raw = resp.read().decode()
                for secret in [f.token, f.admin_env["META_PASSWORD"], f.admin_env["AWS_SECRET_ACCESS_KEY"],
                               '"WorkerKey"', '"Ref"', "postgres://", '"SecretKey"']:
                    assert secret not in raw, "monitoring leaked a private field"
                return json.loads(raw)

        def restart():
            f.console.stop(False)
            f.console.start()
            f.post("/api/session", {"Name": credentials["username"], "Password": credentials["password"]})

        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(mount)
            try:
                wait_marker(signals / "ready", future)
                sample = snapshot()
                mds, mounts = sample["Metadata"], sample["Mounts"]
                assert sample["Status"] == "online" and mounts["Active"] == 2
                assert len(mds["Pools"]) == 1 and mds["Pools"][0]["References"] == 2
                assert mds["Pools"][0]["Open"] <= mds["Pools"][0]["Limit"]
                assert mounts["STS"]["Issued"] >= 2 and mounts["STS"]["Expires"]
                assert all(s["LastPoll"] and s["RPCRetries"] >= 0 for s in mounts["Sessions"])
                sessions = [s["Metadata"] for s in mounts["Sessions"]]
                assert all(s["MeanMS"] > 0 and s["HeartbeatSeconds"] > 0 for s in sessions)
                sids = {s["SID"] for s in sessions}
                assert len(sids) == 2 and 0 not in sids
                assert all(s["DirectReads"] > 0 for s in sessions)
                assert any(s["OpenFiles"] > 0 for s in sessions)
                print("PASS live metadata, connection pool, STS and session counters", flush=True)
                browser("monitor", "active")
                restart()
                (signals / "restart").touch()
                wait_marker(signals / "resumed", future)
                after = snapshot()["Mounts"]
                assert after["Recovered"] == 2 and {s["Metadata"]["SID"] for s in after["Sessions"]} == sids
                browser("monitor", "recovered")
                (signals / "finish").touch()
                future.result(timeout=20)
            finally:
                (signals / "abort").touch()
        browser("token", "tokens")
        path = f"/api/volumes/{f.volume}/mount-token"
        try:
            f.post(path + "/rotate", {"UUID": "outdated"})
        except urllib.error.HTTPError as error:
            assert error.code == 409
        else:
            raise AssertionError("stale volume identity accepted")
        fresh = f.post(path, {})["Token"]
        assert fresh != f.token
        restart()
        assert f.post(path, {})["Token"] == fresh
        session = f.post(f.mount_path + "open", {"Config": {}}, fresh)
        uuid = session["Format"]["UUID"]
        f.post(path + "/revoke", {"UUID": uuid})
        assert snapshot()["Mounts"]["Active"] == 0
        restart()
        for url, body, token, expected in [(path, {}, None, 409), (f.mount_path + "open", {"Config": {}}, fresh, 401)]:
            try:
                f.post(url, body, token)
            except urllib.error.HTTPError as error:
                assert error.code == expected
            else:
                raise AssertionError("revoked token accepted")
        f.post(path + "/rotate", {"UUID": uuid})
        assert f.post(path, {})["Token"] not in (fresh, f.token)
        print("PASS token invalidation and persistence across Console restarts", flush=True)
    print("PASS JuiceFS schema unchanged", flush=True)


if __name__ == "__main__":
    if sys.argv[1:2] == ["client"]:
        client(sys.argv[2], Path("/markers"), Path("/ca.pem"), Path("/token"))
    elif sys.argv[1:2] == ["exercise"]:
        exercise_mounts(*(Path(arg) for arg in sys.argv[2:]))
    else:
        run()
