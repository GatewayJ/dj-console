// Access grants apply only after JuiceFS has formatted the claimed schema as its owner.
package pgschema

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"juicefs-console/internal/postgres"
)

// GrantMountAccess grants privileges on the metadata tables of a new Console-managed volume.
// A table introduced by a future JuiceFS release requires an explicit write grant.
func GrantMountAccess(ctx context.Context, owner postgres.Login, volume, claim string, writable, directoryQuota bool) error {
	scoped, err := Address(owner.URL, volume)
	if err != nil || !validClaim.MatchString(claim) || scoped != owner.URL {
		return errors.New("卷的权限配置无效")
	}
	u, _ := url.Parse(scoped)
	schema := u.Query().Get("search_path")
	role := RoleName(claim)
	cfg, err := owner.ConnectionConfig()
	if err != nil {
		return err
	}
	cfg.RuntimeParams["search_path"] = "pg_catalog"
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("无法连接卷管理账号")
	}
	defer db.Close(ctx)
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var valid bool
		err := tx.QueryRow(ctx, `SELECT n.nspowner=current_user::regrole AND obj_description(n.oid,'pg_namespace')=$2 AND
    shobj_description(r.oid,'pg_authid')=$2 AND NOT has_schema_privilege(r.oid,n.oid,'CREATE')
    FROM pg_namespace n,pg_roles r WHERE n.nspname=$1 AND r.rolname=$3`, schema, "juicefs-console:"+claim, role).Scan(&valid)
		if err != nil || !valid {
			return errClaimConflict
		}
		target := pgx.Identifier{role}.Sanitize()
		table := func(name string) string { return pgx.Identifier{schema, "jfs_" + name}.Sanitize() }
		grant := func(rights, object string) error {
			_, err := tx.Exec(ctx, "GRANT "+rights+" ON "+object+" TO "+target)
			return err
		}
		if err := grant("SELECT", "ALL TABLES IN SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
			return err
		}
		quota := table("dir_quota")
		if directoryQuota {
			if err := grant("INSERT, UPDATE, DELETE", quota); err != nil {
				return err
			}
		}
		// Refuse inherited/default privileges that would override the selected limits.
		var excessive bool
		if err := tx.QueryRow(ctx, `SELECT
          has_any_column_privilege($1::name,$2::text,'INSERT,UPDATE') OR has_table_privilege($1::name,$2::text,'DELETE,TRUNCATE,TRIGGER')
          OR (NOT $4 AND (has_any_column_privilege($1::name,$3::text,'INSERT') OR has_column_privilege($1::name,$3::text,'max_space','UPDATE') OR has_column_privilege($1::name,$3::text,'max_inodes','UPDATE') OR has_table_privilege($1::name,$3::text,'TRUNCATE')))
          OR (NOT $5 AND EXISTS(SELECT FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=$6 AND c.relkind='r' AND c.oid<>$3::regclass AND (has_any_column_privilege($1::name,c.oid,'INSERT,UPDATE') OR has_table_privilege($1::name,c.oid,'DELETE,TRUNCATE'))))`, role, table("setting"), quota, directoryQuota, writable, schema).Scan(&excessive); err != nil {
			return err
		}
		if excessive {
			return errors.New("当前 PostgreSQL 默认授权超过所选挂载权限，请检查 PUBLIC 权限")
		}
		if err := grant("USAGE", "SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
			return err
		}
		if !writable {
			return nil
		}
		var tables []string
		for _, name := range strings.Fields("node edge counter chunk chunk_ref delslices delfile detached_node dir_stats xattr symlink session2 sustained flock plock acl change_log") {
			tables = append(tables, table(name))
		}
		if err := grant("INSERT, UPDATE, DELETE", strings.Join(tables, ",")); err != nil {
			return err
		}
		if err := grant("USAGE", "ALL SEQUENCES IN SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
			return err
		}
		// File writes update usage independently of permission to change quota limits.
		if !directoryQuota {
			if err := grant("UPDATE (used_space, used_inodes), DELETE", quota); err != nil {
				return err
			}
			// JuiceFS also deletes a quota after rmdir or replacement by rename removes its live entry.
			// A quota on a live directory, including the root, must survive an ordinary quota del.
			const firstTrashInode = 0x7FFFFFFF10000000 // JuiceFS SQL metadata format (meta.TrashInode).
			condition := fmt.Sprintf("OLD.inode = 1 OR EXISTS (SELECT FROM %s WHERE inode=OLD.inode AND parent < %d)", table("edge"), firstTrashInode)
			if err := quotaGuard(ctx, tx, schema, role, quota, "DELETE", condition); err != nil {
				return err
			}
		}
		ug := table("user_group_quota")
		if err := grant("INSERT, UPDATE (used_space, used_inodes)", ug); err != nil {
			return err
		}
		return quotaGuard(ctx, tx, schema, role, ug, "INSERT", "NEW.max_space IS DISTINCT FROM -1 OR NEW.max_inodes IS DISTINCT FROM -1")
	})
}

// Only ordinary mount accounts hit these triggers. The issuer owns both table and function.
func quotaGuard(ctx context.Context, tx pgx.Tx, schema, role, table, event, condition string) error {
	name := "mount_quota_" + strings.ToLower(event)
	fn := pgx.Identifier{schema, name}.Sanitize()
	trigger := pgx.Identifier{name}.Sanitize()
	row := "NEW"
	if event == "DELETE" {
		row = "OLD"
	}
	body := "BEGIN IF " + condition + " THEN RAISE insufficient_privilege USING MESSAGE = 'mount account cannot change this quota'; END IF; RETURN " + row + "; END"
	if _, err := tx.Exec(ctx, "CREATE OR REPLACE FUNCTION "+fn+"() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $$"+body+"$$"); err != nil {
		return err
	}
	// Generated role names contain only a fixed prefix and a validated base32 claim.
	_, err := tx.Exec(ctx, "CREATE OR REPLACE TRIGGER "+trigger+" BEFORE "+event+" ON "+table+" FOR EACH ROW WHEN (CURRENT_USER='"+role+"') EXECUTE FUNCTION "+fn+"()")
	return err
}
