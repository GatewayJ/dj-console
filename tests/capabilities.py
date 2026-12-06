"""Real CLI and Go SDK operations on a disposable volume created by smoke.py."""
import base64
import hashlib
import hmac
import json
import re
import subprocess
import urllib.error
import urllib.request
from datetime import datetime, timezone
from xml.etree import ElementTree


def signed_s3(method, service, path, data=None):
    now = datetime.now(timezone.utc)
    date, stamp = now.strftime("%Y%m%d"), now.strftime("%Y%m%dT%H%M%SZ")
    host = service["Address"].split("//")[1]
    digest = hashlib.sha256(data or b"").hexdigest()
    scope = date + "/us-east-1/s3/aws4_request"
    headers = {"host": host, "x-amz-content-sha256": digest, "x-amz-date": stamp}
    signed = ";".join(sorted(headers))
    canonical = "\n".join([method, path, "", "".join(k+":"+headers[k]+"\n" for k in sorted(headers)), signed, digest])
    text = "\n".join(["AWS4-HMAC-SHA256", stamp, scope, hashlib.sha256(canonical.encode()).hexdigest()])
    key = ("AWS4" + service["Password"]).encode()
    for part in [date, "us-east-1", "s3", "aws4_request"]:
        key = hmac.digest(key, part.encode(), "sha256")
    headers["Authorization"] = ("AWS4-HMAC-SHA256 Credential=" + service["Username"] + "/" + scope
                                + ", SignedHeaders=" + signed + ", Signature=" + hmac.new(key, text.encode(), "sha256").hexdigest())
    request = urllib.request.Request(service["Address"] + path, method=method, data=data, headers=headers)
    with urllib.request.urlopen(request, timeout=10) as response:
        return response.read()


def exercise(admin, name, cli):
    root = "volumes/" + name + "/"
    def query(op, path, **options):
        return admin.call(root+"file-query", {"Op":op, "Path":path, "Options":options})
    def change(op, path, **options):
        return admin.operation(name, op, Path=path, Options=options)
    if admin.call(root+"connection")["canRestore"]:
        trash_restore(admin,name)
    catalog = admin.call("cli")
    help_text = subprocess.check_output([cli, "--help"], text=True)
    expected = re.findall(r"^     ([a-z][a-z0-9-]*)\s{2,}", help_text, flags=re.M)
    assert [x["Name"] for x in catalog["Commands"]] == expected
    assert catalog["Version"] in help_text
    for command in expected:
        assert "juicefs "+command in admin.call("cli/"+command)
    directory = "/sdk-files"
    path = directory + "/sample"
    change("mkdir-all", directory+"/nested/empty")
    change("create-file", path)
    change("range-write", path, Offset=0, Data="YWJj")
    change("append", path, Data="AAE=")
    change("range-write", path, Offset=1, Data="Wg==")
    assert query("range-read",path,Offset=0,Length=6) == {"bytes":5,"base64":base64.b64encode(b"aZc\0\1").decode()}
    change("truncate",path,Length=3)
    assert query("stat",path)["Size"]==3
    change("link",path,Target=path+"-hard")
    change("symlink",path,Target=path+"-sym")
    assert query("stat",path+"-hard")["Inode"] == query("stat",path)["Inode"]
    assert query("lstat",path+"-sym")["Inode"] != query("stat",path)["Inode"]
    assert query("readlink",path+"-sym") == "sample"
    assert query("stat",path+"-sym")["Inode"] == query("stat",path)["Inode"]
    st=query("stat",path)
    change("lchown",path+"-sym",UID=st["Uid"],GID=st["Gid"])
    timestamp="2025-01-02T03:04:05Z"
    change("chtimes",path,AccessTime=timestamp,ModifyTime=timestamp)
    mtime=query("stat",path)["Mtime"]
    assert datetime.fromisoformat(mtime.replace("Z","+00:00")) == datetime.fromisoformat(timestamp.replace("Z","+00:00")), mtime
    change("xattr-set",path,Attribute="user.qa",Data="AAE=",XattrFlag=1)
    assert "user.qa" in query("xattr-list",path)
    assert query("xattr-get",path,Attribute="user.qa")=="AAE="
    change("xattr-set",path,Attribute="user.qa",Data="",XattrFlag=2)
    change("xattr-remove",path,Attribute="user.qa")
    assert "user.qa" not in (query("xattr-list",path) or [])
    change("unlink",path+"-sym")
    change("unlink",path+"-hard")
    change("rmdir",directory+"/nested/empty")
    assert query("info",directory,Recursive=True,Strict=True)["Files"]>=1
    assert query("tree-summary",directory,Depth=2,Entries=10)["Files"]>=1
    assert isinstance(query("sdk-metrics","/"),list)
    for op in ("sdk-cache-warm","sdk-cache-evict"):
        change(op,path)
        assert query("sdk-cache-check",path)["FileCount"]>=1
    admin.operation(name,"quota-set",Path=directory,Capacity=1)
    assert query("quota-get",directory)["MaxSpace"]==1<<30
    admin.operation(name,"enable-account-quota",Confirm=name)
    for field in ("UID","GID"):
        opts={field:40912}
        admin.operation(name,"account-quota",Kind="set",Capacity=1,Inodes=24,**opts)
        detail=admin.operation(name,"account-quota",Kind="get",**opts)["Detail"]
        assert "40912" in detail, detail
        admin.operation(name,"account-quota",Kind="check",**opts)
        admin.operation(name,"account-quota",Kind="repair")
        assert "40912" in admin.operation(name,"account-quota",Kind="list")["Detail"]
        admin.operation(name,"account-quota",Kind="delete",**opts)
    dst = "/sdk-copy"
    change("mkdir-all",dst)
    admin.operation(name,"sync",Path=directory,Destination=dst)
    assert query("range-read",dst+"/sample",Offset=0,Length=3)["base64"]=="YVpj"
    admin.operation(name,"objbench",Kind="jfs")
    print("PASS complete CLI inventory, SDK metadata, links, xattrs, file ranges, metrics, cache, UID/GID quotas, directory sync and objbench",flush=True)
    for cmd in catalog["Commands"]:
        kind=cmd["Name"]
        if kind not in ("webdav","gateway") or not cmd["Included"]: continue
        admin.operation(name,"service-start",Kind=kind)
        try:
            svc=next(x for x in admin.call(root+"services") if x["Kind"]==kind)
            if kind=="webdav":
                req=urllib.request.Request(svc["Address"]+path,headers={"Authorization":"Basic "+base64.b64encode((svc["Username"]+":"+svc["Password"]).encode()).decode()})
                with urllib.request.urlopen(req, timeout=10) as res: assert res.read()==b"aZc"
            else:
                buckets=ElementTree.fromstring(signed_s3("GET",svc,"/"))
                bucket=buckets.find(".//{*}Bucket/{*}Name")
                assert bucket is not None
                assert signed_s3("GET",svc,"/"+bucket.text+path)==b"aZc"
        finally:
            admin.operation(name,"service-stop",Kind=kind)
        assert not admin.call(root+"services")
        print("PASS "+kind+" authenticated file access and service shutdown",flush=True)


def native(admin, cli, root, pgdir, pgport, env, config):
    """Use a separate database, an empty mountpoint, and the host's FUSE helper."""
    name = "native-check"
    mount = root / "native-mount"
    mount.mkdir()
    subprocess.run([pgdir/"psql","-Xq","-h",root,"-p",str(pgport),"-U","tester","-d","postgres","-c","CREATE DATABASE nativecheck"],check=True)
    meta=f"postgres://tester@127.0.0.1:{pgport}/nativecheck?sslmode=disable"
    subprocess.run([cli,"format","--storage","file","--bucket",str(root/"native-objects"),meta,name],
                   env=env,check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    original=config.read_text()
    cfg=json.loads(original)
    cfg["volumes"]=[{"name":name,"tenant":name,"meta_url":meta,"meta_password_env":"META_PASSWORD","local_mount":str(mount)}]
    config.write_text(json.dumps(cfg))
    try:
        admin.call("config/reload",{})
        admin.operation(name,"server-mount")
        try:
            status=admin.call(f"volumes/{name}/status")
            sid=next(x["Sid"] for x in status["Sessions"] if x["MountPoint"]==str(mount))
            (mount/"probe.txt").write_bytes(b"native mount")
            admin.operation(name,"mkdir-all",Path="/received")
            admin.operation("test-alpha","sync",Path="/sdk-files",Destination="/received",TargetVolume=name)
            assert (mount/"received"/"sample").read_bytes()==b"aZc"
            req={"Op":"range-read","Path":"/probe.txt","Options":{"Offset":0,"Length":12}}
            assert admin.call(f"volumes/{name}/file-query",req)["base64"] == base64.b64encode(b"native mount").decode()
            for op in ("mount-info","path-compact","bench","cache-warm","cache-check","cache-evict","stats","profile","debug"):
                path="/" if op=="bench" else "/probe.txt"
                args = {} if op in ("stats","profile","debug") else {"Path":path}
                result=admin.operation(name,op,SID=sid,**args)
                if op in ("bench","mount-info","stats"): assert result["Detail"]
            admin.operation(name,"server-umount",SID=sid)
            assert not (mount/".config").exists()
        finally:
            if (mount/".config").exists():
                subprocess.run([cli,"umount",str(mount)],check=True)
    finally:
        config.write_text(original)
        admin.call("config/reload",{})
    print("PASS Linux FUSE mount, file I/O, diagnostics, benchmark, per-path compaction, cache operations and unmount",flush=True)


def trash_restore(admin,name):
    root="volumes/"+name+"/"
    path="/restore-probe"
    admin.operation(name,"create-file",Path=path)
    admin.operation(name,"append",Path=path,Options={"Data":"cHJvYmU="})
    admin.operation(name,"unlink",Path=path)
    hours=admin.call(root+"browse?path=/.trash")["entries"]
    hour=next(row["Name"] for row in hours if re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{2}",row["Name"]))
    admin.operation(name,"restore",Hour=hour)
    assert admin.call(root+"file-query",{"Op":"range-read","Path":path,"Options":{"Offset":0,"Length":5}})["base64"]=="cHJvYmU="
    admin.operation(name,"unlink",Path=path)
    admin.operation(name,"create-file",Path=path)
    admin.operation(name,"append",Path=path,Options={"Data":"bmV3"})
    job=admin.call(root+"jobs",{"Op":"restore","Hour":hour},202)
    try:
        admin.wait(job)
    except AssertionError:
        item=next(j for j in admin.call("jobs") if j["ID"]==job["id"])
        assert item["State"]=="failed" and "target already exists" in item["Detail"]
    else:
        raise AssertionError("an existing destination must report a restore conflict")
    assert admin.call(root+"file-query",{"Op":"range-read","Path":path,"Options":{"Offset":0,"Length":5}})["base64"]=="bmV3"
    print("PASS trash recovery, existing-name conflict and original file contents",flush=True)
