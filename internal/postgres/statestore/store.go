// Package statestore stores the console catalog and artifacts in a configured PostgreSQL table.
package statestore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
	mu    sync.Mutex
	conn  *pgx.Conn
	table string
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
	s := &Store{conn: conn, table: tab}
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
		_, e := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+tab+" (key text NOT NULL, part integer NOT NULL, payload bytea NOT NULL, PRIMARY KEY(key,part))")
		return e
	})
	if e != nil {
		conn.Close(ctx)
		return nil, fmt.Errorf("准备 Console 状态表失败: %w", e)
	}
	return s, nil
}
func (s *Store) Close() { s.mu.Lock(); defer s.mu.Unlock(); s.conn.Close(context.Background()) }

func (s *Store) write(ctx context.Context, tx pgx.Tx, key string, r io.Reader) error {
	if _, e := tx.Exec(ctx, "DELETE FROM "+s.table+" WHERE key=$1", key); e != nil {
		return e
	}
	chunk := make([]byte, 1<<20)
	for i := 0; ; i++ {
		n, e := io.ReadFull(r, chunk)
		if e != nil && e != io.EOF && e != io.ErrUnexpectedEOF {
			return e
		}
		if n > 0 || i == 0 {
			if _, err := tx.Exec(ctx, "INSERT INTO "+s.table+" (key,part,payload) VALUES($1,$2,$3)", key, i, chunk[:n]); err != nil {
				return err
			}
		}
		if e != nil {
			return nil
		}
	}
}
func (s *Store) Put(ctx context.Context, key string, r io.Reader) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error { return s.write(ctx, tx, key, r) })
}
func (s *Store) Get(ctx context.Context, key string, w io.Writer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, e := s.conn.Query(ctx, "SELECT payload FROM "+s.table+" WHERE key=$1 ORDER BY part", key)
	if e != nil {
		return e
	}
	defer rows.Close()
	seen := false
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return e
		}
		if _, e = w.Write(b); e != nil {
			return e
		}
		seen = true
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if !seen {
		return os.ErrNotExist
	}
	return nil
}
func (s *Store) ReadJSON(key string, v any) error {
	var b bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Get(ctx, key, &b); err != nil {
		return err
	}
	return json.Unmarshal(b.Bytes(), v)
}
func (s *Store) WriteJSON(key string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.Put(ctx, key, bytes.NewReader(b))
}
func (s *Store) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, e := s.conn.Exec(ctx, "DELETE FROM "+s.table+" WHERE key=$1", key)
	return e
}
func (s *Store) Import(ctx context.Context, dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error {
		var populated bool
		if e := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM "+s.table+")").Scan(&populated); e != nil {
			return e
		}
		if populated {
			return errors.New("目标状态表已有数据")
		}
		return filepath.WalkDir(dir, func(path string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() {
				return nil
			}
			key, e := filepath.Rel(dir, path)
			if e != nil {
				return e
			}
			key = filepath.ToSlash(key)
			if key != "records.json" && !strings.HasPrefix(key, "history/") && !strings.HasPrefix(key, "backups/") && !(strings.HasPrefix(key, "recovery-") && strings.HasSuffix(key, ".json")) {
				return nil
			}
			if !d.Type().IsRegular() {
				return errors.New("旧状态必须为普通文件")
			}
			f, e := os.Open(path)
			if e != nil {
				return e
			}
			defer f.Close()
			return s.write(ctx, tx, key, f)
		})
	})
}

// Check the same session that holds the catalog writer lock.
func (s *Store) Ping(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.conn.Ping(check)
}
