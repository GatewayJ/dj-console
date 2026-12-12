"""Linux integration test for the paired binaries. Requires PostgreSQL, MinIO and FUSE."""

import argparse
import contextlib
import errno
import fcntl
import http.cookiejar
import json
import os
from pathlib import Path
from types import SimpleNamespace
import secrets
import socket
import ssl
import struct
import subprocess
import sys
import shutil
import tempfile
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parent.parent
CLI = Path(os.getenv("DJFS_CLI") or os.getenv("JUICEFS_CLI") or ROOT / "bin/djfs").resolve()


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def wait_for(check, process, log):
    for _ in range(200):
        if process.poll() is not None:
            break
        try:
            if check():
                return
        except OSError:
            pass
        time.sleep(0.1)
    raise RuntimeError("process failed to become ready: " + log.read_text()[-1800:])


def listening(port):
    with socket.create_connection(("127.0.0.1", port), 0.2):
        return True


def launch(root, cleanup, args, env, name):
    log = root / (name + ".log")
    f = cleanup.enter_context(log.open("w"))
    process = subprocess.Popen(args, env=env, stdout=f, stderr=f)

    def stop():
        if process.poll() is None:
            process.terminate()
            try:
                process.wait(8)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()

    cleanup.callback(stop)
    return process, log


def mount_client(root, cleanup, binary, uri, env, name, options=()):
    path = root / name
    path.mkdir()
    proc, log = launch(
        root,
        cleanup,
        [
            binary,
            "mount",
            "--enable-xattr",
            "--check-storage",
            "--cache-dir",
            root / ("cache-" + name),
            "--attr-cache",
            "0",
            "--entry-cache",
            "0",
            "--dir-entry-cache",
            "0",
            *options,
            uri,
            path,
        ],
        env,
        name,
    )
    unmount = ["umount", path] if os.geteuid() == 0 else ["fusermount3", "-u", path]
    cleanup.callback(
        lambda: subprocess.run(unmount, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    )
    wait_for(lambda: os.path.ismount(path), proc, log)
    return path


def reference_file():
    return bytes(range(251)) * 26000


def reference_mount(root, cleanup, binary, uri, env, action):
    mount = mount_client(root, cleanup, binary, uri, env, "reference")
    if action == "seed":
        (mount / "upstream-data").write_bytes(reference_file())
        os.setxattr(mount / "upstream-data", b"user.writer", b"upstream")
    else:
        assert (mount / "rpc-link").read_bytes() == reference_file()[::-1]


def verify_mounts(root, cleanup, cert, tokenfile, uri, reference):
    client_env = {
        k: v for k, v in os.environ.items() if not k.startswith(("AWS_", "META_PASSWORD", "MINIO_"))
    }
    client_env.update(
        SSL_CERT_FILE=str(cert), AWS_EC2_METADATA_DISABLED="true", DJFS_TOKEN_FILE=str(tokenfile)
    )
    one, two = [
        mount_client(root, cleanup, CLI, uri, client_env, f"mnt{i}", ["--token-file", tokenfile])
        for i in range(2)
    ]
    if reference:
        assert (one / "upstream-data").read_bytes() == reference_file()
        assert os.getxattr(two / "upstream-data", b"user.writer") == b"upstream"
        (one / "rpc-data").write_bytes(reference_file()[::-1])
        (one / "rpc-link").symlink_to("rpc-data")
    if os.geteuid() == 0:
        (one / "owners").mkdir()
        (one / "owners").chmod(0o777)
        root.chmod(0o755)
        # The subprocess issues a real FUSE request with a different uid and gid.
        subprocess.run(
            [
                sys.executable,
                "-c",
                "import pathlib,sys;pathlib.Path(sys.argv[1]).touch()",
                one / "owners" / "owned",
            ],
            user=12345,
            group=12346,
            extra_groups=[],
            check=True,
        )
        owner = (two / "owners" / "owned").stat()
        assert (owner.st_uid, owner.st_gid) == (12345, 12346)
    filename = os.fsdecode(b"data-\xff")
    (one / filename).write_bytes(bytes(range(256)) * 8192)
    assert (two / filename).read_bytes() == bytes(range(256)) * 8192
    (one / filename).rename(one / "renamed")
    os.link(one / "renamed", one / "link")
    os.symlink("link", one / "symlink")
    assert (two / "symlink").stat().st_nlink == 2
    assert "renamed" in os.listdir(two)
    os.setxattr(one / "link", b"user.test", b"\x00\xff")
    assert os.getxattr(two / "renamed", b"user.test") == b"\x00\xff"
    entries = [
        (1, 7, 0xFFFFFFFF),
        (2, 4, 12345),
        (4, 5, 0xFFFFFFFF),
        (16, 5, 0xFFFFFFFF),
        (32, 4, 0xFFFFFFFF),
    ]
    acl = struct.pack("<I", 2) + b"".join(struct.pack("<HHI", *entry) for entry in entries)
    os.setxattr(one / "link", b"system.posix_acl_access", acl)
    assert os.getxattr(two / "link", b"system.posix_acl_access") == acl
    with (one / "link").open("rb") as first, (two / "link").open("rb") as second:
        fcntl.flock(first, fcntl.LOCK_EX)
        try:
            fcntl.flock(second, fcntl.LOCK_EX | fcntl.LOCK_NB)
            raise AssertionError("second mount acquired an exclusive lock")
        except BlockingIOError:
            pass
        (one / "renamed").unlink()
        (one / "link").unlink()
        assert second.read(4) == bytes(range(4))
    with contextlib.ExitStack() as mounted:
        prefixed = mount_client(root, mounted, CLI, uri, client_env, "prefixed", ["--prefix-internal"])
        assert (prefixed / ".jfs.trash").is_dir()
        ordinary = prefixed / ".trash"
        ordinary.write_bytes(b"ordinary file")
        assert ordinary.read_bytes() == b"ordinary file"
        ordinary.rename(prefixed / "moved-trash")
        (prefixed / "moved-trash").unlink()
    subtree = one / "subtree"
    subtree.mkdir()
    (subtree / "readable").write_bytes(b"subdirectory data")
    with contextlib.ExitStack() as mounted:
        readonly = mount_client(
            root, mounted, CLI, uri, client_env, "readonly", ["--read-only", "--subdir", "/subtree"]
        )
        assert (readonly / "readable").read_bytes() == b"subdirectory data"
        assert not (readonly / "subtree").exists()
        try:
            (readonly / "write-must-fail").touch()
        except OSError as error:
            assert error.errno == errno.EROFS
        else:
            raise AssertionError("read-only mount accepted a write")
    stats = (one / ".stats").read_text()
    for metric in ("meta_ops_total", "transaction_durations_histogram_seconds", "used_space"):
        assert metric in stats, metric

    def cli(*args):
        return subprocess.check_output([CLI, *args], env=client_env, timeout=35)

    source, clone = one / "source-dir", one / "clone-dir"
    source.mkdir()
    (source / "payload").write_bytes(bytes(range(256)) * 256)
    cli("clone", source, clone)
    assert (two / "clone-dir" / "payload").read_bytes() == (source / "payload").read_bytes()
    cli("compact", clone / "payload")
    cli("rmr", clone)
    assert not (two / "clone-dir").exists()
    assert (source / "payload").exists()
    cli("info", str(one))
    cli("summary", str(one))
    status = json.loads(cli("status", "--more", uri))
    assert len(status["Sessions"]) >= 2
    cli("quota", "list", uri)
    cli("quota", "check", "--strict", "--path", "/quota-test", uri)
    backup = root / "metadata.json"
    cli("dump", uri, str(backup))
    setting = json.loads(backup.read_bytes())["Setting"]
    assert setting["UUID"] == status["Setting"]["UUID"]
    assert not any(setting.get(k) for k in ("AccessKey", "SessionToken"))
    binary = root / "metadata.bin"
    cli("dump", "--binary", "--threads", "1", uri, binary)
    reader = os.environ.get("JUICEFS_UPSTREAM_CLI", CLI)
    restored = "badger://" + str(root / "backup-verification")
    subprocess.run(
        [reader, "load", "--binary", restored, binary], env=client_env, check=True, timeout=35
    )
    restored_json = root / "restored.json"
    subprocess.run([reader, "dump", restored, restored_json], env=client_env, check=True, timeout=35)
    document = json.loads(restored_json.read_bytes())
    assert document["Setting"]["UUID"] == setting["UUID"]
    assert "source-dir" in document["FSTree"]["entries"]

    watcher, log = launch(root, cleanup, [CLI, "changelog", "--from", "1", uri], client_env, "changelog")
    wait_for(lambda: b"source-dir" in log.read_bytes(), watcher, log)
    (one / "live-change").touch()
    wait_for(lambda: b"live-change" in log.read_bytes(), watcher, log)


def docker_client(image, binary, options, args, env=None, script="rpc_mount.py", *,
                  network="host", capture=False, timeout=None):
    # docker run leaves its container running if the local command times out.
    # Remove only the container whose ID Docker wrote for this invocation.
    with tempfile.TemporaryDirectory() as tmp:
        cid = Path(tmp) / "container"
        command = [
            "docker", "run", "--rm", "--cidfile", str(cid), "--network", network,
            "--device", "/dev/fuse", "--cap-add", "SYS_ADMIN", "--security-opt", "apparmor=unconfined",
            "-v", str(binary) + ":/usr/local/bin/djfs:ro",
            "-v", str(Path(__file__).resolve().parent) + ":/tests:ro",
            "-e", "DJFS_CLI=/usr/local/bin/djfs",
            *(["-e", "DJFS_LOCAL_READ=0"] if os.getenv("DJFS_LOCAL_READ") == "0" else []), *options,
            "--user", "0:0", "--entrypoint", "python3", image, "/tests/" + script, *args,
        ]
        if timeout is None:
            timeout = 600 if network != "host" else 180
        try:
            return subprocess.run(command, check=True, env=env, timeout=timeout,
                                  stdout=subprocess.PIPE if capture else None).stdout
        except BaseException:
            if cid.is_file() and cid.read_text().strip():
                subprocess.run(["docker", "rm", "-f", cid.read_text().strip()],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            raise


@contextlib.contextmanager
def mount_fixture(storage="s3", shards=0, *, postgres_options=(), network_args=None, extra_ports=(), pool_limit=None):
    """Start a private PostgreSQL database, MinIO bucket, volume and HTTPS Console."""
    pg = Path(subprocess.check_output(["pg_config", "--bindir"], text=True).strip())
    with tempfile.TemporaryDirectory(prefix="djfs-test-") as temp, contextlib.ExitStack() as cleanup:
        root = Path(temp)
        pgport, s3port, cport = port(), port(), port()
        read_port = port() if network_args and network_args.direct_read else None
        network = None
        if network_args and network_args.isolated_network:
            from rpc_network import PrivateNetwork
            ports = [cport, s3port, *extra_ports]
            if extra_ports:  # Only the upstream comparison client mounts PostgreSQL.
                ports.append(pgport)
            if read_port:
                ports.append(read_port)
            network = PrivateNetwork(root, cleanup, os.environ["DJFS_TEST_CLIENT_IMAGE"],
                                     network_args.one_way_delay_ms, ports, rate_mbit=network_args.rate_mbit)
        pw, sk, webpw = (secrets.token_urlsafe(24) for _ in range(3))
        ak = "djfs-test-owner"
        admin_env = dict(
            os.environ,
            META_PASSWORD=pw,
            AWS_ACCESS_KEY_ID=ak,
            AWS_SECRET_ACCESS_KEY=sk,
            MINIO_ROOT_USER=ak,
            MINIO_ROOT_PASSWORD=sk,
        )
        for key in ("DJFS_READ_LISTEN", "DJFS_READ_TLS_CERT", "DJFS_READ_TLS_KEY"):
            admin_env.pop(key, None)
        (root / "pw").write_text(pw)
        subprocess.run(
            [
                pg / "initdb",
                "-D",
                root / "pg",
                "-U",
                "tester",
                "--no-locale",
                "--auth-local=trust",
                "--auth-host=scram-sha-256",
                "--pwfile",
                root / "pw",
            ],
            check=True,
            stdout=subprocess.DEVNULL,
        )
        p, log = launch(
            root,
            cleanup,
            [pg / "postgres", "-D", root / "pg", "-k", root, "-p", str(pgport), *postgres_options],
            admin_env,
            "postgres",
        )
        wait_for(
            lambda: (
                subprocess.run(
                    [
                        pg / "pg_isready",
                        "-q",
                        "-h",
                        root,
                        "-p",
                        str(pgport),
                        "-U",
                        "tester",
                        "-d",
                        "postgres",
                    ]
                ).returncode
                == 0
            ),
            p,
            log,
        )
        p, log = launch(
            root,
            cleanup,
            [
                os.environ.get("MINIO_BIN", "minio"),
                "server",
                "--address",
                f"127.0.0.1:{s3port}",
                root / "objects",
            ],
            admin_env,
            "minio",
        )
        wait_for(lambda: listening(s3port), p, log)
        ep = f"http://127.0.0.1:{s3port}"
        db = f"postgres://tester@127.0.0.1:{pgport}/postgres?sslmode=disable"
        volume = "rpc-demo" if storage == "s3" else "rpc-" + "a" * 59
        bucket = "rpc-demo"
        prefix = "/minio/" if storage == "minio" else "/"
        suffix = "-%02d" if shards > 1 else ""
        query = "?region=us-east-1" if storage == "minio" else ""
        client_endpoint = f"http://localhost:{s3port}" if storage == "minio" else ep
        if network:
            client_endpoint = f"http://{network.host}:{s3port}"
        address = client_endpoint + prefix + bucket + suffix + query
        formatter = os.getenv("JUICEFS_UPSTREAM_CLI", CLI)
        subprocess.run(
            [
                formatter,
                "format",
                "--enable-acl",
                "--shards",
                str(shards),
                "--storage",
                storage,
                "--bucket",
                address,
                db,
                volume,
            ],
            env=admin_env,
            check=True,
            stdout=subprocess.DEVNULL,
        )
        subprocess.run(
            [formatter, "config", "--changelog", db],
            env=admin_env,
            check=True,
            stdout=subprocess.DEVNULL,
        )
        subprocess.run(
            [formatter, "quota", "set", "--create", "--path", "/quota-test", "--inodes", "20", db],
            env=admin_env,
            check=True,
            stdout=subprocess.DEVNULL,
        )
        dump_args = [
            pg / "pg_dump",
            "-h",
            root,
            "-p",
            str(pgport),
            "-U",
            "tester",
            "-d",
            "postgres",
            "-n",
            "public",
            "--schema-only",
        ]

        def schema():
            return [
                line
                for line in subprocess.check_output(dump_args).splitlines()
                if not line.startswith((b"\\restrict", b"\\unrestrict"))
            ]

        before = schema()
        cert, key = root / "cert.pem", root / "tls.key"
        subprocess.run(
            [
                "openssl",
                "req",
                "-x509",
                "-newkey",
                "rsa:2048",
                "-nodes",
                "-days",
                "1",
                "-subj",
                "/CN=localhost",
                "-addext",
                "subjectAltName=IP:127.0.0.1" + (f",IP:{network.host}" if network else ""),
                "-out",
                cert,
                "-keyout",
                key,
            ],
            check=True,
            stderr=subprocess.DEVNULL,
        )
        (root / "key").write_bytes(secrets.token_bytes(32))
        login = dict(database="postgres", username="tester", password=pw)
        cfg = {
            "admin": {"username": "tester", "password": webpw},
            "postgres": {
                "endpoint": f"postgres://127.0.0.1:{pgport}?sslmode=disable",
                "metadata": login,
                "console": dict(login, key_file="key", schema="console", table="entries"),
            },
            "object_storage": [{"endpoint": ep, "access_key": ak, "secret_key": sk}],
            "volumes": [
                {"name": volume, "tenant": "test", "meta_url": db, "meta_password_env": "META_PASSWORD"}
            ],
        }
        if storage == "minio":
            # Existing volumes use their registered login. STS needs only the
            # deployment's storage issuer, even if the format uses the public alias.
            del cfg["postgres"]["metadata"]
            del cfg["volumes"]
        if network or storage == "minio":
            cfg["object_storage"][0]["client_endpoint"] = client_endpoint
        config = root / "config.json"
        config.write_text(json.dumps(cfg))
        from rpc_restart import ConsoleProcess, ContainerConsole
        server_image = os.getenv("DJFS_TEST_CONSOLE_IMAGE") if storage == "minio" else None
        if server_image:
            console = ContainerConsole(root, cleanup, cport, admin_env, server_image, read_port=read_port)
        else:
            server_env = admin_env.copy()
            if read_port:
                server_env.update(DJFS_READ_LISTEN=f"127.0.0.1:{read_port}",
                                  DJFS_READ_TLS_CERT=str(cert), DJFS_READ_TLS_KEY=str(key))
            console = ConsoleProcess(root, cleanup, cport, server_env, pool_limit=pool_limit)
        console_pid = console.start()
        origin = f"https://127.0.0.1:{cport}"
        opener = urllib.request.build_opener(
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
            urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=cert)),
        )

        def post(path, body, token=None):
            headers = {"Content-Type": "application/json"}
            if token:
                headers["Authorization"] = "Bearer " + token
            req = urllib.request.Request(origin + path, data=json.dumps(body).encode(), headers=headers)
            with opener.open(req, timeout=20) as response:
                return json.load(response)

        post("/api/session", {"Name": "tester", "Password": webpw})
        if storage == "minio":
            post(
                "/api/volumes",
                {"Mode": "attach", "Name": volume, "Tenant": "test", "MetaURL": db, "Password": pw},
            )

        token_path = f"/api/volumes/{volume}/mount-token"
        issued = post(token_path, {})
        tokenfile = root / "volume.token"
        tokenfile.write_text(issued["Token"])
        tokenfile.chmod(0o600)
        pg_command = [pg / "psql", "-XAtq", "-h", root, "-p", str(pgport), "-U", "tester", "-d", "postgres"]
        uri = issued["URL"]
        if network:
            uri = uri.replace("127.0.0.1", network.host, 1)
            db = db.replace("127.0.0.1", network.host, 1)
        yield SimpleNamespace(
            network=network, read_port=read_port, docker_network=network.docker_network if network else "host",
            root=root, cleanup=cleanup, console=console, console_pid=console_pid,
            db=db, pg_command=pg_command, admin_env=admin_env, formatter=formatter,
            cert=cert, tokenfile=tokenfile, token=issued["Token"], uri=uri, issued=issued,
            volume=volume, mount_path=f"/mount/v1/{volume}/", origin=origin, opener=opener, post=post,
        )
        assert before == schema(), "JuiceFS schema changed during RPC mounts"


def run(storage, shards, args):
    from rpc_network import ReadTraffic
    from rpc_restart import verify_restarts

    with mount_fixture(storage, shards, network_args=args) as f, ReadTraffic(f.read_port).watch():
        root, cert, tokenfile = f.root, f.cert, f.tokenfile
        volume, origin, mount_path = f.volume, f.origin, f.mount_path
        opener, post, pg_command = f.opener, f.post, f.pg_command
        formatter, db, admin_env = f.formatter, f.db, f.admin_env
        pw, sk = admin_env["META_PASSWORD"], admin_env["AWS_SECRET_ACCESS_KEY"]
        assert post(f"/api/volumes/{volume}/mount-token", {}) == f.issued
        with opener.open(origin + f"/api/volumes/{volume}/mount-guide") as response:
            guide = json.load(response)
        assert guide["Token"] == f.token and not any(
            key in guide for key in ("Password", "Account", "MetaURL")
        )
        assert all(value not in json.dumps(guide) for value in (pw, sk, db))
        try:
            post("/mount/v1/another-volume/open", {"Config": {}}, f.token)
            raise AssertionError("token accepted on another volume")
        except urllib.error.HTTPError as error:
            assert error.code == 401
        try:
            post(mount_path + "open", {}, "incorrect")
            raise AssertionError("unexpected token accepted")
        except urllib.error.HTTPError as error:
            assert error.code == 401
        handshake = post(mount_path + "open", {"Config": {}}, f.token)
        assert handshake["Format"]["UUID"] and all(
            value not in json.dumps(handshake) for value in (pw, sk, db)
        )
        assert all(not handshake["Format"].get(k) for k in ("AccessKey", "SecretKey", "SessionToken"))
        assert handshake["Format"]["Storage"] == storage
        assert handshake["Format"].get("Shards", 0) == shards
        sts_path = mount_path + handshake["ID"] + "/sts"
        for path in [sts_path, sts_path + "?shard=2"] if shards > 1 else [sts_path + "?shard=1"]:
            try:
                post(path, {}, f.token)
                raise AssertionError("invalid shard accepted")
            except urllib.error.HTTPError as error:
                assert error.code == 400
        a, b = (
            post(sts_path + suffix, {}, f.token)
            for suffix in (("?shard=0", "?shard=1") if shards > 1 else ("", ""))
        )
        assert a["AccessKeyID"] != b["AccessKeyID"] and a["SessionToken"] and b["Expires"]
        config = {
            "Heartbeat": 12000000000,
            "DirStatFlushPeriod": 1000000000,
            "MaxDeletes": 2,
            "Retries": 10,
            "AtimeMode": "noatime",
        }
        previous = post(mount_path + "open", {"Config": config}, f.token)

        def control(operation, session_id=previous["ID"]):
            # A MessagePack empty caller map followed by the boolean true.
            req = urllib.request.Request(
                origin + mount_path + session_id + "/" + operation,
                data=bytes([128, 195]),
                headers={"Authorization": "Bearer " + f.token},
            )
            with opener.open(req, timeout=10) as response:
                return response.read()

        control("Shutdown", handshake["ID"])
        data = control("NewSession")
        sid = data[0] if data[0] < 128 else int.from_bytes(data[1:], "big")
        assert sid > 0
        control("FlushSession")
        replacement = {
            "Config": dict(config, Sid=sid),
            "Info": {"ProcessID": 3456, "HostName": "replacement"},
            "ResumeKey": "replacement-process",
        }
        resumed = post(mount_path + "open", replacement, f.token)
        assert resumed["Resumed"] and resumed["ID"] == previous["ID"]
        assert post(mount_path + "open", replacement, f.token) == resumed
        session = json.loads(
            subprocess.check_output([formatter, "status", "--session", str(sid), db], env=admin_env)
        )
        assert (
            session["Sid"] == sid
            and session["ProcessID"] == 3456
            and session["HostName"] == "replacement"
        )
        control("Shutdown")
        image = os.environ.get("DJFS_TEST_CLIENT_IMAGE")
        reference = os.getenv("JUICEFS_UPSTREAM_CLI")

        def native(action):
            if image:
                options = [
                    option
                    for key in ("META_PASSWORD", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY")
                    for option in ("-e", key)
                ]
                docker_client(image, reference, options, ["--reference", db, action], env=admin_env)
            else:
                with tempfile.TemporaryDirectory(dir=root) as temp, contextlib.ExitStack() as mounted:
                    reference_mount(Path(temp), mounted, reference, db, admin_env, action)

        if reference:
            native("seed")
        if image:
            client = root / "client"
            client.mkdir()
            shutil.copy2(tokenfile, client / "volume.token")
            shutil.copy2(cert, client / "ca.pem")
            args = ["--client", f.uri]
            if reference:
                args.append("--check-reference")
            options = ["-v", str(client) + ":/client:ro"]
            if reference:
                options.extend(
                    [
                        "-v",
                        str(reference) + ":/reference-cli:ro",
                        "-e",
                        "JUICEFS_UPSTREAM_CLI=/reference-cli",
                    ]
                )
            docker_client(image, CLI, options, args)
        else:
            with contextlib.ExitStack() as mounted:
                verify_mounts(root, mounted, cert, tokenfile, f.uri, reference)
        if reference:
            native("read")
            print(
                f"Upstream and RPC mounts exchanged {len(reference_file())} bytes in both directions ({storage})",
                flush=True,
            )
        # Exercise the final unlink of an open inode, including jfs_sustained.
        subprocess.run([formatter, "config", "--yes", "--trash-days", "0", db], env=admin_env, check=True)
        probe_id = post(mount_path + "open", {"Config": {}}, f.token)["ID"]
        refresh_path = mount_path + probe_id + "/sts" + ("?shard=1" if shards > 1 else "")
        last_credential = post(refresh_path, {}, f.token)["AccessKeyID"]

        def refresh_sts():
            nonlocal last_credential
            cred = post(refresh_path, {}, f.token)
            assert cred["SessionToken"] and cred["AccessKeyID"] != last_credential
            last_credential = cred["AccessKeyID"]

        verify_restarts(f.console, f.console_pid, root, cert, tokenfile, f.uri, pg_command, image, refresh_sts)
        control("Shutdown", probe_id)
        count_sessions = [*pg_command, "-c",
                          "SELECT (SELECT count(*) FROM jfs_session2) + (SELECT count(*) FROM jfs_sustained)"
                          " + (SELECT count(*) FROM jfs_flock) + (SELECT count(*) FROM jfs_plock)"]
        for _ in range(50):
            if subprocess.check_output(count_sessions).strip() == b"0":
                break
            time.sleep(0.1)
        else:
            raise AssertionError("database sessions still active after unmount")
        print(
            f"Verified {storage} ({max(1, shards)} buckets), Token, STS, two FUSE mounts, native ownership, ACL, links, locks, metrics, status, changelog, JSON and binary backups, and schema",
            flush=True,
        )


if __name__ == "__main__":
    if sys.argv[1:2] == ["--reference"]:
        with tempfile.TemporaryDirectory() as temp, contextlib.ExitStack() as cleanup:
            reference_mount(Path(temp), cleanup, CLI, sys.argv[2], os.environ, sys.argv[3])
    elif sys.argv[1:2] == ["--client"]:
        with tempfile.TemporaryDirectory() as temp, contextlib.ExitStack() as cleanup:
            verify_mounts(
                Path(temp),
                cleanup,
                Path("/client/ca.pem"),
                Path("/client/volume.token"),
                sys.argv[2],
                "--check-reference" in sys.argv,
            )
    else:
        for operation in (
            ["destroy", "djfs://example.invalid/test", "example"],
            ["format", "djfs://example.invalid/test", "test"],
            ["dump", "--keep-secret-key", "djfs://example.invalid/test"],
        ):
            check = subprocess.run([CLI, *operation], capture_output=True, timeout=5)
            assert check.returncode and b"requires a native metadata connection" in (
                check.stdout + check.stderr
            )
        parser = argparse.ArgumentParser(description=__doc__)
        parser.add_argument("--direct-read", action="store_true", help="use and verify the separate HTTPS read port")
        args = parser.parse_args()
        args.isolated_network = False
        if args.direct_read:
            os.environ["DJFS_LOCAL_READ"] = "0"
        run("s3", 0, args)
        run("minio", 2, args)
