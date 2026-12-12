"""Exercise configuration reload and managed-volume cleanup with real PostgreSQL and MinIO."""
import json
import subprocess
import time

from rpc_mount import mount_fixture
from smoke import API


def run():
    with mount_fixture() as f:
        api = API(f.origin)
        api.client = f.opener

        def sql(statement, database="postgres"):
            return subprocess.check_output(
                [*f.pg_command[:-1], database, "-v", "ON_ERROR_STOP=1", "-c", statement],
                text=True,
            ).strip()

        sql("CREATE DATABASE managed")
        sql("REVOKE ALL ON SCHEMA public FROM PUBLIC", "managed")
        config_path = f.root / "config.json"
        config = json.loads(config_path.read_text())
        probe = f.root / "account-count"
        subprocess.run(["go", "build", "-o", probe, "tests/volume_accounts.go"], check=True)

        def account_count():
            return int(subprocess.check_output(
                [probe], input=json.dumps(config["object_storage"][0]), text=True,
            ))

        original_accounts = account_count()
        config["postgres"]["metadata"]["database"] = "managed"
        config_path.write_text(json.dumps(config))
        api.call("config/reload", {})

        name = "managed-cleanup"
        route = f"volumes/{name}"
        create = {"Name": name, "Mode": "format", "MountAccess": "read-write",
                  "FormatOptions": {"TrashDays": 0}}
        api.wait(api.call("volumes", create, 202))
        assert account_count() == original_accounts + 1
        uuid = api.call(route + "/status")["Setting"]["UUID"]
        grant = api.call(route + "/mount-token", {})
        prefix = "/mount/v1/" + name + "/"
        session = f.post(prefix + "open", {"Config": {}}, grant["Token"])["ID"]
        api.call("config/reload", {})
        assert f.post(prefix + session + "/recover", {}, grant["Token"])["ID"] == session
        api.call(route + "/mount-token/revoke", {"UUID": uuid})
        print("PASS unchanged reload preserves the RPC session with TrashDays=0", flush=True)

        role = sql("SELECT rolname FROM pg_roles WHERE rolname LIKE 'jfs_mount_%'")
        assert role.startswith("jfs_mount_")
        # Fail the final catalog write after JuiceFS, IAM and schema cleanup have succeeded.
        sql("""CREATE FUNCTION stop_removal() RETURNS trigger LANGUAGE plpgsql AS
               $$ BEGIN RAISE EXCEPTION 'catalog write unavailable'; END $$;
               CREATE TRIGGER stop_removal BEFORE DELETE ON console.entries
               FOR EACH ROW EXECUTE FUNCTION stop_removal()""")
        def failed_destroy(target_uuid):
            job = api.call(route + "/jobs", {"Op": "destroy", "UUID": target_uuid, "Confirm": name}, 202)
            for _ in range(160):
                result = api.call("jobs/" + job["id"])
                if result["State"] != "running":
                    assert result["State"] == "failed", result
                    return result["Detail"]
                time.sleep(.25)
            raise TimeoutError(job["id"])

        assert "更新卷登记失败" in failed_destroy(uuid)
        assert api.call(route + "/connection")["pendingDestroyUUID"] == uuid
        assert account_count() == original_accounts
        assert not sql("SELECT 1 FROM pg_roles WHERE rolname LIKE 'jfs_mount_%'")
        assert not sql("SELECT 1 FROM pg_namespace WHERE nspname='jfs_managed_cleanup'", "managed")

        f.console.stop(force=False)
        sql("DROP TRIGGER stop_removal ON console.entries; DROP FUNCTION stop_removal()")
        f.console.start()
        api.call("session", {"Name": config["admin"]["username"], "Password": config["admin"]["password"]})
        for _ in range(100):
            if name not in [v["Name"] for v in api.call("volumes")]:
                break
            time.sleep(.2)
        else:
            raise AssertionError(api.call("jobs?volume=" + name))
        create["MountAccess"] = "read-only"
        api.wait(api.call("volumes", create, 202))
        assert account_count() == original_accounts + 2
        replacement = api.call(route + "/status")["Setting"]["UUID"]
        assert replacement != uuid
        # An additional table belongs to its creator. Schema cleanup must preserve it.
        sql("CREATE TABLE jfs_managed_cleanup.operator_note (id integer)", "managed")
        assert failed_destroy(replacement)
        assert sql("SELECT to_regclass('jfs_managed_cleanup.operator_note') IS NOT NULL", "managed") == "t"
        assert api.call(route + "/connection")["pendingDestroyUUID"] == replacement
        sql("DROP TABLE jfs_managed_cleanup.operator_note", "managed")
        api.operation(name, "destroy", Confirm=name, UUID=replacement)
        assert account_count() == original_accounts
        assert not sql("SELECT 1 FROM pg_roles WHERE rolname LIKE 'jfs_mount_%'")
        assert not sql("SELECT 1 FROM pg_namespace WHERE nspname='jfs_managed_cleanup'", "managed")
        print("PASS catalog failure, restart cleanup, role removal and same-name creation", flush=True)


if __name__ == "__main__":
    run()
