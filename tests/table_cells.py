"""Exercise cell lookups against the disposable PostgreSQL catalog used by smoke.py."""
import json
import subprocess


def exercise(admin, guest, volume, pgdir, socket_dir, port):
    route = "schema/console-catalog/cell"
    key = {"key": "cell-test", "part": "4"}
    req = {"Column": "payload", "Key": key}
    guest.call(route, req, 401)
    admin.call(route, dict(req, Column="unlisted"), 400)
    admin.call(route, dict(req, Key={"key": "cell-test"}), 400)
    admin.call(route, req, 404)
    sql = [str(pgdir / "psql"), "-XAtq", "-v", "ON_ERROR_STOP=1", "-h", socket_dir,
           "-p", str(port), "-U", "tester", "-d", "postgres", "-c"]

    def execute(stmt):
        subprocess.run(sql + [stmt], check=True, stdout=subprocess.DEVNULL)

    # The UTF-8 character starts on the final byte of the first chunk.
    execute("INSERT INTO console.catalog VALUES ('cell-test',4,decode(repeat('61',65535)||'e6b1897a','hex'))")
    try:
        execute("INSERT INTO console.catalog VALUES ('cell-test',21,''), ('cell-test',101,'')")
        listing = admin.call("schema/console-catalog/rows")
        assert [int(row[1]) for row in listing["Rows"] if row[0] == "cell-test"] == [4,21,101]
        first = admin.call(route, req)
        assert first["Value"] == "a" * 65535 and first["Next"] == 65535
        continuation = dict(req, Offset=first["Next"], Version=first["Version"])
        end = admin.call(route, continuation)
        assert end["Value"] == "汉z" and end["Next"] == end["Total"]
        execute("UPDATE console.catalog SET payload = decode('0001ff','hex') WHERE key='cell-test'")
        admin.call(route, continuation, 409)
        binary = admin.call(route, req)
        assert binary["Format"] == "hex" and binary["Value"] == "0001ff"
        execute("""UPDATE console.catalog SET payload=convert_to('{"n":9007199254740999}','utf8') WHERE key='cell-test'""")
        data = admin.call(route, req)
        assert json.loads(data["Pretty"])["n"] == 9007199254740999
        assert data["Value"] == '{"n":9007199254740999}'
    finally:
        execute("DELETE FROM console.catalog WHERE key='cell-test'")

    data = admin.call("schema/setting/cell?volume=" + volume, {"Column":"value","Key":{"name":"format"}})
    assert json.loads(data["Value"])["Name"] == volume and "SecretKey" not in data["Value"]
    inode = admin.call("schema/node/cell?volume=" + volume, {"Column":"inode","Key":{"inode":"1"}})
    assert inode["Value"] == "1"
    print("PASS table cell details, composite keys, binary, unicode pagination, exact JSON and changed records")
