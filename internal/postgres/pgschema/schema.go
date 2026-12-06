// Package pgschema provisions PostgreSQL namespaces for JuiceFS volumes.
package pgschema

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"juicefs-console/internal/volumename"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"juicefs-console/internal/postgres"
)

var validClaim = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// Address selects exactly one schema and preserves the rest of the connection settings.
func Address(base, volume string) (string, error) {
	u, err := url.Parse(base)
	if !volumename.Valid(volume) {
		return "", errors.New("卷名无效，" + volumename.Rule)
	}
	if err != nil || u.Scheme != "postgres" {
		return "", errors.New("PostgreSQL 元数据地址无效")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", errors.New("PostgreSQL 地址参数无效")
	}
	q.Set("search_path", "jfs_"+strings.ReplaceAll(volume, "-", "_"))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Ensure only reuses a schema bearing this creation's persistent claim.
type MountRole struct {
	Name, Password string
	Service        postgres.Login
	Managed        bool
}

func RoleName(claim string) string { return "jfs_mount_" + strings.ToLower(claim) }

func Ensure(ctx context.Context, addr, volume, password, claim string, mount *MountRole) error {
	expected, err := Address(addr, volume)
	if err != nil || !validClaim.MatchString(claim) {
		return errors.New("卷的 schema 标识无效")
	}
	u, _ := url.Parse(addr)
	scoped, _ := url.Parse(expected)
	name := scoped.Query().Get("search_path")
	q := u.Query()
	if q.Get("search_path") != name {
		return errors.New("卷的 schema 地址不匹配")
	}
	for _, key := range []string{"search_path", "max_open_conns", "max_idle_conns", "max_idle_time", "max_life_time", "table_prefix"} {
		q.Del(key)
	}
	u.RawQuery = q.Encode()
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return errors.New("PostgreSQL 连接参数无效")
	}
	cfg.Password = password
	if mount != nil {
		service, err := mount.Service.ConnectionConfig()
		if err != nil || !strings.EqualFold(service.Host, cfg.Host) || service.Port != cfg.Port {
			return errors.New("业务数据库与 Console 状态库需要使用同一 PostgreSQL 实例地址")
		}
		// Keep the management connection's transport and credentials; select the volume database.
		admin := service.Copy()
		admin.Database = cfg.Database
		admin.RuntimeParams["search_path"] = "pg_catalog"
		cfg = admin
	}
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("无法连接 PostgreSQL，请检查地址、账号和密码")
	}
	defer db.Close(ctx)
	if mount != nil && (mount.Name != RoleName(claim) || mount.Password == "") {
		return errors.New("独立挂载账号无效")
	}
	marker := "juicefs-console:" + claim
	err = pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended($1, 0))", name); e != nil {
			return e
		}
		var comment string
		e := tx.QueryRow(ctx, "SELECT coalesce(pg_catalog.obj_description(oid,'pg_namespace'),'') FROM pg_catalog.pg_namespace WHERE nspname=$1", name).Scan(&comment)
		if e == nil {
			if comment != marker {
				return errClaimConflict
			}
			if mount != nil {
				return provisionRole(ctx, tx, name, marker, *mount, false)
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		ident := pgx.Identifier{name}.Sanitize()
		if _, e = tx.Exec(ctx, "CREATE SCHEMA "+ident); e != nil {
			return e
		}
		// The marker contains only the fixed prefix and a validated base32 claim.
		_, e = tx.Exec(ctx, "COMMENT ON SCHEMA "+ident+" IS '"+marker+"'")
		if e == nil && mount != nil {
			return provisionRole(ctx, tx, name, marker, *mount, true)
		}
		return e
	})
	if err == nil || errors.Is(err, errClaimConflict) || errors.Is(err, errPrivileges) {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42501" {
		return errors.New("PostgreSQL 账号缺少创建 schema 的权限")
	}
	return errors.New("PostgreSQL 创建或核对 schema 失败")
}

var errClaimConflict = errors.New("目标 schema 已存在，且不属于本次文件系统创建")
