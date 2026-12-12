package pgschema

import (
	"context"
	"errors"
	"net/url"

	"github.com/jackc/pgx/v5"
	"juicefs-console/internal/postgres"
)

// RESTRICT preserves unexpected objects and external grants. The transaction
// rolls back both schema and role changes if either resource is still in use.
func Release(ctx context.Context, owner postgres.Login, volume, claim string, independent, managed bool) error {
	addr, err := Address(owner.URL, volume)
	if err != nil || addr != owner.URL || !validClaim.MatchString(claim) {
		return errClaimConflict
	}
	u, _ := url.Parse(addr)
	schema := u.Query().Get("search_path")
	q := u.Query()
	for _, key := range []string{"search_path", "table_prefix", "max_open_conns", "max_idle_conns", "max_idle_time", "max_life_time"} {
		q.Del(key)
	}
	u.RawQuery = q.Encode()
	owner.URL = u.String()
	cfg, err := owner.ConnectionConfig()
	if err != nil {
		return err
	}
	cfg.RuntimeParams["search_path"] = "pg_catalog"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("无法连接卷管理数据库")
	}
	defer conn.Close(ctx)
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		marker := "juicefs-console:" + claim
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", schema); err != nil {
			return err
		}
		var valid bool
		err := tx.QueryRow(ctx, "SELECT nspowner=current_user::regrole AND coalesce(obj_description(oid,'pg_namespace'),'')=$2 FROM pg_namespace WHERE nspname=$1", schema, marker).Scan(&valid)
		if err == nil {
			if !valid {
				return errClaimConflict
			}
			if managed {
				for _, name := range []string{"mount_quota_delete", "mount_quota_insert"} {
					if _, err := tx.Exec(ctx, "DROP FUNCTION IF EXISTS "+pgx.Identifier{schema, name}.Sanitize()+"() RESTRICT"); err != nil {
						return err
					}
				}
			}
			if _, err := tx.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" RESTRICT"); err != nil {
				return err
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !independent {
			return nil
		}
		role := RoleName(claim)
		var db string
		err = tx.QueryRow(ctx, "SELECT coalesce(shobj_description(oid,'pg_authid'),'')=$2,current_database() FROM pg_roles WHERE rolname=$1", role, marker).Scan(&valid, &db)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !valid {
			return errClaimConflict
		}
		r := pgx.Identifier{role}.Sanitize()
		if _, err = tx.Exec(ctx, "REVOKE CONNECT ON DATABASE "+pgx.Identifier{db}.Sanitize()+" FROM "+r); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DROP ROLE "+r)
		return err
	})
}
