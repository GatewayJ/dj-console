package pgschema

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/jackc/pgx/v5"
)

var errPrivileges = errors.New("挂载账号有其他业务 schema、角色成员或数据库创建权限，请检查 PostgreSQL 的 PUBLIC 授权")

func scramVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, e := pbkdf2.Key(sha256.New, password, salt, 4096, 32)
	if e != nil {
		return "", e
	}
	sign := func(label string) []byte { h := hmac.New(sha256.New, key); h.Write([]byte(label)); return h.Sum(nil) }
	stored := sha256.Sum256(sign("Client Key"))
	encode := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$4096:" + encode(salt) + "$" + encode(stored[:]) + ":" + encode(sign("Server Key")), nil
}
func provisionRole(ctx context.Context, tx pgx.Tx, schema, marker string, role MountRole, fresh bool) error {
	ident := pgx.Identifier{role.Name}.Sanitize()
	ns := pgx.Identifier{schema}.Sanitize()
	var db string
	if e := tx.QueryRow(ctx, "SELECT current_database()").Scan(&db); e != nil {
		return e
	}
	if fresh {
		var taken bool
		if e := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_roles WHERE rolname=$1)", role.Name).Scan(&taken); e != nil {
			return e
		}
		if taken {
			return errClaimConflict
		}
		verifier, e := scramVerifier(role.Password)
		if e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "CREATE ROLE "+ident+" LOGIN NOINHERIT NOCREATEDB NOCREATEROLE PASSWORD '"+verifier+"'"); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "COMMENT ON ROLE "+ident+" IS '"+marker+"'"); e != nil {
			return e
		}
		if _, e = tx.Exec(ctx, "GRANT CONNECT ON DATABASE "+pgx.Identifier{db}.Sanitize()+" TO "+ident); e != nil {
			return e
		}
		// New restricted accounts get schema access only after the object grants are verified.
		if !role.Managed {
			if _, e = tx.Exec(ctx, "GRANT USAGE, CREATE ON SCHEMA "+ns+" TO "+ident); e != nil {
				return e
			}
		}
		if _, e = tx.Exec(ctx, "ALTER ROLE "+ident+" IN DATABASE "+pgx.Identifier{db}.Sanitize()+" SET search_path TO "+ns); e != nil {
			return e
		}
	}
	var clean bool
	e := tx.QueryRow(ctx, `SELECT coalesce(shobj_description(r.oid,'pg_authid'),'')=$3 AND r.rolcanlogin AND NOT(r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls) AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member=r.oid) AND NOT has_database_privilege(r.oid,current_database(),'CREATE') AND ($4 OR has_schema_privilege(r.oid,$2::text,'USAGE')) AND (NOT $4 OR NOT has_schema_privilege(r.oid,$2::text,'CREATE')) AND NOT EXISTS (SELECT FROM pg_namespace WHERE nspname<>$2 AND nspname !~ '^pg_' AND nspname<>'information_schema' AND has_schema_privilege(r.oid,oid,'USAGE,CREATE')) FROM pg_roles r WHERE rolname=$1`, role.Name, schema, marker, role.Managed).Scan(&clean)
	if e != nil {
		return e
	}
	if !clean {
		return errPrivileges
	}
	return nil
}
