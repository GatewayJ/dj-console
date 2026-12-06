"""Exercise cell lookups against the disposable PostgreSQL catalog used by smoke.py."""
import json
import subprocess


def exercise(admin, guest, volume, pgdir, socket_dir, port):
    route = "schema/xattr/cell?volume=" + volume
    key = {"id": "9000000001"}
    req = {"Column": "value", "Key": key}
    guest.call(route, req, 401)
    admin.call(route, dict(req, Column="unlisted"), 400)
    admin.call(route, dict(req, Key={"key": "cell-test"}), 400)
    admin.call(route, req, 404)
    sql = [str(pgdir / "psql"), "-XAtq", "-v", "ON_ERROR_STOP=1", "-h", socket_dir,
           "-p", str(port), "-U", "tester", "-d", "postgres", "-c"]

    def execute(stmt):
        subprocess.run(sql + [stmt], check=True, stdout=subprocess.DEVNULL)

    # The UTF-8 character starts on the final byte of the first chunk.
    execute("INSERT INTO jfs_xattr (id,inode,name,value) VALUES (9000000001,1,'user.cell-test',decode(repeat('61',65535)||'e6b1897a','hex'))")
    try:
        first = admin.call(route, req)
        assert first["Value"] == "a" * 65535 and first["Next"] == 65535
        continuation = dict(req, Offset=first["Next"], Version=first["Version"])
        end = admin.call(route, continuation)
        assert end["Value"] == "汉z" and end["Next"] == end["Total"]
        execute("UPDATE jfs_xattr SET value = decode('0001ff','hex') WHERE id=9000000001")
        admin.call(route, continuation, 409)
        binary = admin.call(route, req)
        assert binary["Format"] == "hex" and binary["Value"] == "0001ff"
        execute("""UPDATE jfs_xattr SET value=convert_to('{"n":9007199254740999}','utf8') WHERE id=9000000001""")
        data = admin.call(route, req)
        assert json.loads(data["Pretty"])["n"] == 9007199254740999
        assert data["Value"] == '{"n":9007199254740999}'
    finally:
        execute("DELETE FROM jfs_xattr WHERE id=9000000001")

    quota = "schema/user_group_quota/cell?volume=" + volume
    execute("INSERT INTO jfs_user_group_quota (qtype,qkey,max_space,max_inodes,used_space,used_inodes) VALUES (1,9000000001,16,0,0,0)")
    try:
        key = {"qtype":"1", "qkey":"9000000001"}
        assert admin.call(quota, {"Column":"max_space","Key":key})["Value"] == "16"
        admin.call(quota, {"Column":"max_space","Key":{"qtype":"1"}}, 400)
    finally:
        execute("DELETE FROM jfs_user_group_quota WHERE qtype=1 AND qkey=9000000001")
    data = admin.call("schema/setting/cell?volume=" + volume, {"Column":"value","Key":{"name":"format"}})
    assert json.loads(data["Value"])["Name"] == volume and "SecretKey" not in data["Value"]
    inode = admin.call("schema/node/cell?volume=" + volume, {"Column":"inode","Key":{"inode":"1"}})
    assert inode["Value"] == "1"
    print("PASS table cell details, composite keys, binary, unicode pagination, exact JSON and changed records")
