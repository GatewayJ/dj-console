"""Exercise the real SDK and CLI through the normal HTTP API on isolated volumes."""
import contextlib
import secrets
import gzip
import http.cookiejar
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
CLI = os.getenv("DJFS_CLI") or os.getenv("JUICEFS_CLI") or str(ROOT / "bin" / "djfs")
BIN = os.environ.get("JUICEFS_CONSOLE_BIN", str(ROOT / "bin" / "juicefs-console"))

class API:
    def __init__(self, address):
        self.addr = address + "/api/"
        self.client = urllib.request.build_opener(
            urllib.request.ProxyHandler({}),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
        )

    def call(self, route, data=None, code=200, method=None):
        req = urllib.request.Request(self.addr + route, None if data is None else json.dumps(data).encode(),
                                     headers={"Content-Type": "application/json"}, method=method)
        try:
            res = self.client.open(req, timeout=45)
        except urllib.error.HTTPError as e:
            res = e
        with res:
            raw = res.read()
            assert res.status == code, (route, res.status, ("config response" if route == "config" else raw[:400]))
            if code == 204 or (code == 200 and route.endswith("/artifact")):
                return raw
            return json.loads(raw)

    def wait(self, job):
        for _ in range(240):
            item = self.call("jobs/" + job["id"])
            if item and item["State"] != "running":
                assert item["State"] == "succeeded", item
                return item
            time.sleep(.25)
        raise TimeoutError(job["id"])

    def operation(self, name, op, **kw):
        return self.wait(self.call(f"volumes/{name}/jobs", {"Op":op, **kw}, 202))

def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]

def check_configured_destroy(admin, config, meta, pg_env, root):
    name = "configured-retire"
    subprocess.run([CLI, "format", "--storage", "file", "--bucket", str(root/"configured-objects"), meta, name],
                   env=pg_env, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    original = config.read_text()
    cfg = json.loads(original)
    cfg["volumes"] = [{"name":name, "tenant":"test-team", "meta_url":meta, "meta_password_env":"META_PASSWORD"}]
    config.write_text(json.dumps(cfg))
    try:
        admin.call("config/reload", {})
        uuid = admin.call("volumes/"+name+"/status")["Setting"]["UUID"]
        result = admin.operation(name, "destroy", Confirm=name, UUID=uuid)
        admin.call("config/reload", {})
        assert all(v["Name"] != name for v in admin.call("volumes"))
        admin.call("volumes/"+name+"/connection", code=404)
        assert admin.call("jobs?volume="+name)[0]["ID"] == result["ID"]
    finally:
        config.write_text(original)
        admin.call("config/reload", {})
    print("PASS destroyed configured volume stays removed after config reload", flush=True)

def smoke():
    with tempfile.TemporaryDirectory(prefix="juicefs-console-test-") as d, contextlib.ExitStack() as cleanup:
        root = Path(d)
        pgdir = Path(os.environ["PG_BINDIR"]) if "PG_BINDIR" in os.environ else Path(
            subprocess.check_output(["pg_config", "--bindir"], text=True).strip())
        password = secrets.token_urlsafe(24)
        pwfile = root / "password"
        pwfile.touch(mode=0o600)
        pwfile.write_text(password + "\n")
        pgport = free_port()
        pgenv = dict(os.environ, LC_ALL="C", LANG="C", META_PASSWORD=password)
        subprocess.run([pgdir/"initdb", "-D", root/"pg", "-U", "tester", "--no-locale",
                        "--auth-host=scram-sha-256", "--auth-local=trust", "--pwfile", pwfile],
                       env=pgenv, check=True, stdout=subprocess.DEVNULL)
        pg = subprocess.Popen([pgdir/"postgres", "-D", root/"pg", "-p", str(pgport), "-h", "127.0.0.1",
                               "-k", d], env=pgenv, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        cleanup.callback(lambda: (pg.terminate(), pg.wait(timeout=15)))
        for _ in range(100):
            ready = subprocess.run([pgdir/"pg_isready", "-q", "-h", d, "-p", str(pgport), "-U", "tester", "-d", "postgres"])
            if ready.returncode == 0:
                break
            if pg.poll() is not None:
                raise RuntimeError("PostgreSQL exited before accepting connections")
            time.sleep(.1)
        else:
            raise TimeoutError("PostgreSQL did not become ready")
        a = "test-alpha"
        meta = f"postgres://tester@127.0.0.1:{pgport}/postgres?sslmode=disable"
        subprocess.run([CLI,"format","--storage","file","--bucket",str(root/"objects"),meta,a],
                       env=pgenv, check=True, stdout=subprocess.DEVNULL)
        config = root/"config.json"
        (root/"key").write_bytes(secrets.token_bytes(32))
        endpoints = ["http://127.0.0.1:1", "http://127.0.0.1:2"]
        keys = [{"access_key":secrets.token_hex(10),"secret_key":secrets.token_urlsafe(24)} for _ in endpoints]
        admin_password = secrets.token_urlsafe(24)
        db_login = {"username":"tester","database":"postgres","password":password}
        config.write_text(json.dumps({"admin":{"username":"owner","password":admin_password},
          "postgres":{"endpoint":f"postgres://127.0.0.1:{pgport}?sslmode=disable","console":{**db_login,"key_file":"key","schema":"console","table":"catalog"},"metadata":db_login},
          "object_storage":[
              {"endpoint":ep,**key} for ep,key in zip(endpoints,keys)]}))
        addr = "127.0.0.1:" + str(free_port())
        admin = API("http://" + addr)
        args = [BIN, "-listen", addr, "-juicefs", CLI, "-config", str(config)]
        previous = os.environ.get("JUICEFS_PREVIOUS_BIN")
        conn = {"Name":a,"Tenant":"team-alpha","MetaURL":meta,"Password":password}
        proc = subprocess.Popen([previous or BIN, *args[1:]],env=pgenv)
        def wait_ready():
            for _ in range(100):
                try:
                    admin.call("jobs", code=401)
                    return
                except (OSError, urllib.error.URLError):
                    if proc.poll() is not None:
                        raise
                    time.sleep(.1)
            raise TimeoutError("console startup")
        try:
            wait_ready()
            if previous:
                # Seed a registration using the API of the binary which owns the old catalog.
                admin.call("login", {"Name":"owner","Password":admin_password})
                admin.call("connections", dict(conn, Mode="attach"), 202)
                assert admin.call("jobs")
                proc.terminate()
                proc.wait(timeout=15)
                proc = subprocess.Popen(args,env=pgenv)
                wait_ready()
            browser_suite = os.environ.get("JUICEFS_BROWSER_SMOKE")
            if browser_suite in ("1", "review"):
                fixture = {"origin":"http://"+addr,"username":"owner","password":admin_password,
                           "volume":a,"meta":meta,"metaPassword":password}
                script = "browser.mjs"
                if browser_suite == "review":
                    script = "ui-review.mjs"
                    admin.call("session", {"Name": "owner", "Password": admin_password})
                    admin.wait(admin.call("volumes", dict(conn, Mode="attach"), 201))
                    features = f"volumes/{a}/features"
                    minimum = admin.call(features)["MinClientVersion"]
                    downgrade = subprocess.run([CLI, "config", "--yes", "--min-client-version", "0.0.0", meta],
                                               env=pgenv, capture_output=True, text=True, timeout=15)
                    assert downgrade.returncode != 0
                    assert f"cannot lower min-client-version from {minimum} to 0.0.0" in downgrade.stderr
                    assert admin.call(features)["MinClientVersion"] == minimum
                    print("PASS djfs rejected a lower minimum client version and preserved the PostgreSQL volume setting", flush=True)
                    # Keep Console available while a separate registered volume loses its database.
                    psql = [pgdir / "psql", "-X", "-v", "ON_ERROR_STOP=1", "-h", d,
                            "-p", str(pgport), "-U", "tester", "-d", "postgres", "-c"]
                    subprocess.run([*psql, "CREATE DATABASE ui_unavailable"], check=True)
                    unavailable = meta.replace("/postgres?", "/ui_unavailable?")
                    subprocess.run([CLI, "format", "--storage", "file", "--bucket", str(root/"offline-objects"),
                                    unavailable, "ui-unavailable"], env=pgenv, check=True)
                    admin.wait(admin.call("volumes", dict(conn, Mode="attach", Name="ui-unavailable",
                                                         MetaURL=unavailable), 201))
                    subprocess.run([*psql, "ALTER DATABASE ui_unavailable ALLOW_CONNECTIONS false"], check=True)
                    subprocess.run([*psql, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity "
                                           "WHERE datname='ui_unavailable'"], check=True)
                subprocess.run(["node", ROOT/"frontend/tests"/script], input=json.dumps(fixture),
                               text=True, check=True)
                return
            admin.call("session", {"Name":"admin","Password":admin_password}, 401)
            admin.call("session", {"Name":"owner","Password":admin_password})
            # Compare the diagram with the actual CLI metadata tables, including order and primary keys.
            diagram = admin.call("schema")
            assert diagram["catalog"] == "console.catalog"
            assert diagram["consoleDatabase"] == diagram["volumeDatabase"] == "postgres"
            assert admin_password not in json.dumps(diagram) and password not in json.dumps(diagram)
            catalog = diagram["model"]["console"]
            catalog_columns = subprocess.check_output(
                [pgdir/"psql","-XAtq","-h",d,"-p",str(pgport),"-U","tester","-d","postgres","-c",
                 """SELECT a.attname,format_type(a.atttypid,a.atttypmod),
                    CASE WHEN a.attnum=any(i.indkey) THEN 'PK' WHEN a.attnotnull THEN 'NOT NULL' ELSE 'NULL' END
                    FROM pg_attribute a JOIN pg_index i ON i.indrelid=a.attrelid AND i.indisprimary
                    WHERE a.attrelid='console.catalog'::regclass AND a.attnum>0 AND NOT a.attisdropped
                    ORDER BY a.attnum"""],text=True).splitlines()
            assert catalog_columns == ["|".join(f[:3]) for f in catalog["fields"]]
            tables = {t["id"]:t for t in diagram["model"]["tables"]}
            actual = subprocess.check_output([pgdir/"psql","-XAtq","-h",d,"-p",str(pgport),"-U","tester","-d","postgres","-c",
                """SELECT c.relname,a.attname,format_type(a.atttypid,a.atttypmod),
                  CASE WHEN EXISTS (SELECT FROM pg_index i WHERE i.indrelid=c.oid AND i.indisprimary AND a.attnum=any(i.indkey)) THEN 'PK'
                  WHEN a.attnotnull THEN 'NOT NULL' ELSE 'NULL' END FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
                  JOIN pg_attribute a ON a.attrelid=c.oid WHERE n.nspname='public' AND c.relkind='r' AND a.attnum>0 AND NOT a.attisdropped
                  ORDER BY c.relname,a.attnum"""],text=True).splitlines()
            assert actual == ["|".join(["jfs_"+t,*f[:3]]) for t in sorted(tables) for f in tables[t]["fields"]]
            assert all(any(x[0]==f for x in tables[a]["fields"]) and any(x[0]==g for x in tables[b]["fields"])
                       for a,f,b,g,_ in diagram["model"]["links"])
            API("http://"+addr).call("config",code=401)
            API("http://"+addr).call("config/reload",{},401)
            API("http://"+addr).call("schema",code=401)
            original = config.read_text()
            deployment = json.loads(original)
            read = admin.call("config")
            assert read["text"]==original and read["revision"]==read["activeRevision"]
            assert admin.call("config",{"Revision":read["revision"],"Text":read["text"]},method="PUT")["revision"] == read["revision"]
            def save(text, revision, code=200):
                return admin.call("config",{"Text":text,"Revision":revision},code,method="PUT")
            save("{broken",read["revision"],400)
            save(json.dumps(dict(deployment,unknown=True)),read["revision"],400)
            tampered=json.loads(original)
            tampered["postgres"]["metadata"]["password_env"]="TEST_SK"
            save(json.dumps(tampered),read["revision"],400)
            assert config.read_text()==original
            for scope in ["metadata","console"]:
                invalid=json.loads(original)
                invalid["postgres"][scope]["password"]="unusable"
                save(json.dumps(invalid),read["revision"],400)
            assert config.read_text()==original
            reordered = json.loads(read["text"])
            reordered["object_storage"].reverse()
            rotated_key=secrets.token_urlsafe(24)
            reordered["object_storage"][0]["secret_key"]=rotated_key
            saved=save(json.dumps(reordered),read["revision"])
            on_disk=json.loads(config.read_text())["object_storage"]
            assert on_disk[0]=={"endpoint":endpoints[1],**keys[1],"secret_key":rotated_key}
            assert on_disk[1]=={"endpoint":endpoints[0],**keys[0]}
            assert json.loads(admin.call("config")["text"])["object_storage"][0]["secret_key"]==rotated_key
            config.write_text(original)
            admin.call("config/reload",{})
            edited=json.loads(read["text"])
            edited["object_storage"][1]["name"]="secondary"
            saved=save(json.dumps(edited),read["revision"])
            assert not saved["reauth"] and saved["revision"]==admin.call("config")["activeRevision"]
            assert admin.call("volume-defaults")["Endpoints"][1]["Name"]=="secondary"
            save(original,read["revision"],409)
            config.write_text("{}")
            admin.call("config/reload",{},400)
            assert admin.call("volume-defaults")["Endpoints"][1]["Name"]=="secondary"
            config.write_text(original)
            admin.call("config/reload",{})
            edited["admin"]["username"]="operator"
            rotated=secrets.token_urlsafe(24)
            edited["admin"]["password"]=rotated
            assert save(json.dumps(edited),admin.call("config")["revision"])["reauth"]
            admin.call("session",code=401)
            admin.call("session",{"Name":"operator","Password":admin_password},401)
            admin.call("session",{"Name":"operator","Password":rotated})
            assert json.loads(admin.call("config")["text"])["admin"]["password"]==rotated
            config.write_text(original)
            assert admin.call("config/reload",{})["reauth"]
            admin.call("session",{"Name":"owner","Password":admin_password})
            print("PASS live configuration, invalid edit rollback, conflict, disk reload, session renewal and complete ER columns")
            defaults = admin.call("volume-defaults")
            assert defaults["CanCreate"] and "Password" not in defaults
            assert [e["Endpoint"] for e in defaults["Endpoints"]] == endpoints
            assert "AccessKey" not in defaults and all(value not in json.dumps(defaults) for key in keys for value in key.values())
            if previous:
                assert not admin.call("jobs")
                assert admin.call(f"volumes/{a}/mount-guide")["Password"] == password
            else:
                job = admin.call("volumes", dict(conn, Mode="attach"), 201)
                assert admin.call("jobs/" + job["id"])["State"] == "succeeded"
            update = {"Tenant": conn["Tenant"], "MetaURL": meta}
            admin.call(f"volumes/{a}/connection", update, method="PUT")
            admin.call(f"volumes/{a}/connection", dict(update, Password="incorrect"), code=400, method="PUT")
            admin.call(f"volumes/{a}/connection", dict(update, ClearPassword=True), code=400, method="PUT")
            def view(path): return admin.call("volumes/"+a+"/"+path)
            guide_route = "volumes/"+a+"/mount-guide"
            API("http://"+addr).call(guide_route, code=401)
            guide = admin.call(guide_route)
            assert guide["Account"] == "tester" and guide["Password"] == password
            targets = {target["Label"]: target["Commands"] for target in guide["Targets"]}
            assert guide["Storage"] == "file" and targets["服务器本机"]
            assert not targets["macOS"] and not targets["Linux"]
            assert password not in json.dumps(view("connection"))
            assert view("status")["Setting"]["Name"] == a
            API("http://"+addr).call("schema/node/rows?volume="+a,code=401)
            catalog_page = admin.call("schema/console-catalog/rows")
            assert catalog_page["Table"] == "catalog" and catalog_page["Columns"] == ["name","connection","retired_endpoint"]
            for table_id, model in tables.items():
                page = admin.call(f"schema/{table_id}/rows?volume={a}")
                assert page["Schema"] == "public" and page["Table"] == "jfs_"+table_id
                assert page["Columns"] == [f[0] for f in model["fields"]]
            admin.call("schema/unknown/rows?volume="+a,code=404)
            admin.call("schema/node/rows?volume=unknown",code=404)
            admin.call("schema/node/rows?volume="+a+"&offset=-1",code=400)
            from table_cells import exercise as check_cells
            check_cells(admin, API("http://"+addr), a, pgdir, d, pgport)
            from capabilities import exercise
            exercise(admin,a,CLI)
            if os.environ.get("JUICEFS_TEST_NATIVE"):
                from capabilities import native
                native(admin,CLI,root,pgdir,pgport,pgenv,config)
            admin.operation(a,"mkdir",Path="/shared")
            assert any(x["Name"]=="shared" for x in view("browse")["entries"])
            files = admin.addr + "volumes/"+a+"/files?path=/shared/note.txt"
            def upload(data, overwrite=False):
                req=urllib.request.Request(files+("&overwrite=true" if overwrite else ""),data=data,method="POST",
                                           headers={"X-JuiceFS-Upload":"1","Content-Type":"application/octet-stream"})
                with admin.client.open(req,timeout=15) as response: assert response.status==201
            upload(b"first")
            try: upload(b"duplicate")
            except urllib.error.HTTPError as err: assert err.code==422
            else: raise AssertionError("unexpected replacement")
            upload(b"second",True)
            with admin.client.open(files) as response: assert response.read()==b"second"
            admin.operation(a,"clone",Path="/shared/note.txt",Destination="/shared/copy")
            admin.operation(a,"rename",Path="/shared/copy",Destination="/shared/moved")
            admin.operation(a,"remove",Path="/shared/moved",Confirm="/shared/moved")
            admin.operation(a,"chmod",Path="/shared",Mode="750")
            info=next(x for x in view("browse")["entries"] if x["Name"]=="shared")
            admin.operation(a,"chown",Path="/shared",UID=info["UID"],GID=info["GID"])
            assert "rwxr-x---" in next(x["Mode"] for x in view("browse")["entries"] if x["Name"]=="shared")
            assert view("summary?path=/shared")["Dirs"] >= 1
            admin.operation(a,"quota-set",Path="/shared",Capacity=1,Inodes=100)
            assert view("quotas")["/shared"]["MaxSpace"] == 1<<30
            admin.operation(a,"quota-check",Path="/shared")
            admin.operation(a,"quota-repair",Path="/shared")
            admin.operation(a,"quota-delete",Path="/shared")
            admin.operation(a,"settings",Capacity=4,TrashDays=3)
            assert view("status")["Setting"]["Capacity"]==4<<30
            assert view("status")["Setting"]["TrashDays"]==3
            admin.operation(a,"enable-acl",Confirm=a)
            rule="u::7,g::5,o::0,m::5,u:1001:4"
            for kind in ("access","default"):
                admin.operation(a,"acl-set",Path="/shared",Kind=kind,Rule=rule)
                assert view("acl?path=/shared&kind="+kind)["rule"]==rule
            stats = view("trash-status")
            assert isinstance(stats["TrashFileCount"], int)
            # A delayed slice reproduces the SDK read-only transaction failure on PostgreSQL.
            sql = [str(pgdir/"psql"), "-XAtq", "-v", "ON_ERROR_STOP=1", "-h", d,
                   "-p", str(pgport), "-U", "tester", "-d", "postgres", "-c"]
            fixture_id = 9000000000
            subprocess.run(sql + [f"INSERT INTO jfs_delslices(chunkid, deleted, slices) VALUES ({fixture_id}, extract(epoch FROM now())::bigint, int8send({fixture_id}) || int4send(4096))"], check=True)
            try:
                result = view("trash-status")
                assert result["TrashDays"] == 3
                assert result["TrashSliceCount"] == stats["TrashSliceCount"] + 1
                assert result["TrashSliceSize"] == stats["TrashSliceSize"] + 4096
                assert view("trash-status") == result
            finally:
                subprocess.run(sql + [f"DELETE FROM jfs_delslices WHERE chunkid = {fixture_id}"], check=True)
            def registration_rows():
                return subprocess.check_output(
                    [pgdir/"psql","-XAtq","-h",d,"-p",str(pgport),"-U","tester","-d","postgres",
                     "-c","SELECT name,xmin::text FROM console.catalog ORDER BY name"],text=True).splitlines()
            before_jobs = registration_rows()
            for op in ("fsck","gc","backup"):
                result=admin.operation(a,op)
            assert result["BackupStorage"] == "file"
            backup=result["ID"]
            artifact = f"jobs/{backup}/artifact"
            obj=json.loads(gzip.decompress(admin.call(artifact)))
            assert obj["Setting"]["Name"]==a
            admin.operation(a,"verify-backup",BackupID=backup)
            binary_job=admin.operation(a,"backup",BackupFormat="binary")
            assert binary_job["BackupStorage"] == "file"
            binary=binary_job["ID"]
            admin.operation(a,"verify-backup",BackupID=binary)
            scoped=admin.operation(a,"backup",Path="/shared",SkipTrash=True)["ID"]
            assert json.loads(gzip.decompress(admin.call(f"jobs/{scoped}/artifact")))["Setting"]["Name"]==a
            admin.operation(a,"enable-changelog",Confirm=a)
            admin.operation(a,"mkdir",Path="/changes")
            observation=admin.operation(a,"changelog",From="1")
            assert "CREATE(1,changes," in observation["Detail"], observation
            features = view("features")
            assert features["ChangeLog"] and features["EnableACL"] and features["TrashDays"] == 3
            for action, key, expected, action_args in (
                ("disable-changelog", "ChangeLog", False, {"Confirm":a}),
                ("enable-account-quota", "UserGroupQuota", True, {"Confirm":a}),
                ("disable-account-quota", "UserGroupQuota", False, {"Confirm":a}),
                ("disable-trash", "TrashDays", 0, {"Confirm":a}),
                ("enable-trash", "TrashDays", 2, {"TrashDays":2}),
            ):
                admin.operation(a, action, **action_args)
                assert view("features")[key] == expected, action
                if key == "TrashDays":
                    assert view("trash-status")["TrashDays"] == expected
            changes = admin.call("jobs?volume="+a+"&group=changes")
            assert changes[0]["Action"] == "disable-changelog"
            latest = admin.call("jobs?volume="+a+"&group=latest")
            assert len(latest) == len({j["Action"] for j in latest})
            last_check = next(j for j in latest if j["Action"] == "fsck")
            assert last_check["State"] == "succeeded" and last_check["Created"] > 0
            print("PASS feature states, reversible switches, and latest maintenance results")
            assert view("history")
            assert registration_rows() == before_jobs
            print("PASS real volume, directories, POSIX mode, ACL, quotas, settings, monitoring, checks and backup import")
            proc.terminate()
            proc.wait(timeout=15)
            proc = subprocess.Popen(args,env=pgenv)
            wait_ready()
            admin.call("session", {"Name":"owner","Password":admin_password})
            assert admin.call("volumes")[0]["Name"] == a
            assert not view("history")
            assert not admin.call("jobs")
            admin.call(artifact,code=404)
            assert admin.call(guide_route)["Password"] == password
            assert view("status")["Setting"]["Name"] == a
            assert view("history")
            assert a in [r.split("|")[0] for r in registration_rows()]
            volume_uuid = view("status")["Setting"]["UUID"]
            admin.call("volumes/"+a+"/jobs", {"Op":"destroy","Confirm":a,"UUID":"wrong"},400)
            destroyed = admin.operation(a,"destroy",Confirm=a,UUID=volume_uuid)
            admin.call("volumes/"+a+"/status",code=404)
            assert not any(v["Name"] == a for v in admin.call("volumes"))
            assert any(j["ID"] == destroyed["ID"] for j in admin.call("jobs?volume="+a))
            check_configured_destroy(admin, config, meta, pgenv, root)
            sql = [str(pgdir/"psql"), "-h", d, "-p", str(pgport), "-U", "tester", "-d", "postgres", "-Atqc"]
            subprocess.run(sql+["CREATE SCHEMA jfs_schema_foreign"],check=True)
            request = {"Mode":"format","Name":"schema-foreign","MetaURL":meta+"&connect_timeout=4",
                       "Password":password,"Endpoint":endpoints[1]}
            admin.call("volumes",dict(request,Endpoint=""),400)
            admin.call("volumes",dict(request,Endpoint="http://unconfigured.example"),400)
            admin.call("volumes",dict(request,SecretKey="unexpected"),400)
            for _ in range(2):
                jid = admin.call("volumes",request,202)["id"]
                for _ in range(60):
                    j = next(x for x in admin.call("jobs") if x["ID"]==jid)
                    if j["State"]!="running": break
                    time.sleep(.1)
                assert j["State"]=="failed" and "不属于本次" in j["Detail"]
            assert subprocess.check_output(sql+["SELECT count(*) FROM pg_tables WHERE schemaname='jfs_schema_foreign'"],text=True).strip()=="0"
            assert admin.call("volumes/schema-foreign/connection")["bucket"] == endpoints[1]+"/schema-foreign"
            assert "search_path=jfs_schema_foreign" in admin.call("volumes/schema-foreign/connection")["meta"]
            admin.call("session", code=204, method="DELETE")
            admin.call("session",code=401)
            print("PASS configured administrator, encrypted volume connection, records after restart, logout")
        finally:
            proc.terminate()
            proc.wait(timeout=20)
if __name__=="__main__":
    smoke()
