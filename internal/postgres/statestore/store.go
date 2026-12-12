// Package statestore stores volume registrations in PostgreSQL.
package statestore

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"juicefs-console/internal/postgres"
)

type Config struct {
	URL      string `json:"url"`
	Password string `json:"-"`
	Schema   string `json:"schema"`
	Table    string `json:"table"`
	KeyFile  string `json:"key_file"`
}
type Store struct {
	mu       sync.Mutex
	conn     *pgx.Conn
	table    string
	tokens   string
	destroys string
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

func (c Config) Login() postgres.Login { return postgres.Login{URL: c.URL, Password: c.Password} }
func Open(ctx context.Context, c Config) (*Store, error) {
	if !identifier.MatchString(c.Schema) || !identifier.MatchString(c.Table) || strings.HasPrefix(c.Schema, "pg_") || c.Schema == "public" || c.Schema == "information_schema" || c.URL == "" || c.KeyFile == "" {
		return nil, errors.New("请配置 state_store 的 PostgreSQL 地址、专用 schema、表名和凭证加密密钥文件")
	}
	cfg, e := c.Login().ConnectionConfig()
	if e != nil {
		return nil, e
	}
	conn, e := pgx.ConnectConfig(ctx, cfg)
	if e != nil {
		return nil, errors.New("无法连接 Console 状态数据库")
	}
	schema := pgx.Identifier{c.Schema}.Sanitize()
	tab := pgx.Identifier{c.Schema, c.Table}.Sanitize()
	s := &Store{conn: conn, table: tab, tokens: tokenTable(c), destroys: destroyTable(c)}
	var got bool
	e = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1,0))", "juicefs-console-store:"+tab).Scan(&got)
	if e != nil || !got {
		conn.Close(ctx)
		return nil, errors.New("无法独占 Console 状态表")
	}
	e = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, e := tx.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+schema); e != nil {
			return e
		}
		var private bool
		if e := tx.QueryRow(ctx, `SELECT nspowner=current_user::regrole AND NOT EXISTS (SELECT FROM aclexplode(coalesce(nspacl,acldefault('n',nspowner))) a WHERE a.grantee<>nspowner) FROM pg_namespace WHERE nspname=$1`, c.Schema).Scan(&private); e != nil || !private {
			return errors.New("state_store 需要当前账号独占的 schema")
		}
		if err := s.prepareTable(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+s.destroys+" (name text PRIMARY KEY, intent jsonb NOT NULL)"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+s.tokens+" (binding text PRIMARY KEY, generation text NOT NULL CHECK(generation <> ''), revoked boolean NOT NULL)")
		return err
	})
	if e != nil {
		conn.Close(ctx)
		return nil, fmt.Errorf("准备 Console 状态表失败: %w", e)
	}
	return s, nil
}
func (s *Store) Close() { s.mu.Lock(); defer s.mu.Unlock(); s.conn.Close(context.Background()) }

// Check the same session that holds the catalog writer lock.
func (s *Store) Ping(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.conn.Ping(check)
}
