package statestore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5"
)

func (s *Store) importCatalog(ctx context.Context, tx pgx.Tx, data []byte) error {
	var old struct {
		Connections     json.RawMessage
		RetiredProfiles map[string]string
		Jobs            []struct{ Volume, Action, State string }
	}
	if err := json.Unmarshal(data, &old); err != nil {
		return err
	}
	if old.Connections == nil && old.RetiredProfiles == nil && old.Jobs == nil {
		return errors.New("无法识别旧卷登记")
	}
	var connections map[string]Connection
	if old.Connections != nil {
		if err := json.Unmarshal(old.Connections, &connections); err != nil {
			return err
		}
	}
	for _, j := range old.Jobs {
		c, exists := connections[j.Volume]
		if exists && j.Action == "format" {
			c.Initialized = j.State == "succeeded"
			connections[j.Volume] = c
		}
	}
	for name, connection := range connections {
		if name != connection.Profile.Name || len(connection.Secret) == 0 {
			return errors.New("旧卷登记缺少卷名或加密凭证")
		}
		if _, err := tx.Exec(ctx, "INSERT INTO "+s.table+" (name, connection) VALUES ($1,$2)", name, connection); err != nil {
			return err
		}
	}
	for name, endpoint := range old.RetiredProfiles {
		if _, err := tx.Exec(ctx, "INSERT INTO "+s.table+" (name, retired_endpoint) VALUES ($1,$2)", name, endpoint); err != nil {
			return err
		}
	}
	return nil
}

// Convert only the old Console layout. Keep the relation itself and its grants.
// The caller runs the conversion and imports the registrations in one transaction.
func (s *Store) migrate(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, "LOCK TABLE "+s.table+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
	var supported bool
	if err := tx.QueryRow(ctx, `SELECT array_agg(attname::text || ':' || atttypid::regtype::text ORDER BY attnum)
		= ARRAY['key:text','part:integer','payload:bytea'] FROM pg_attribute
		WHERE attrelid=to_regclass($1) AND attnum>0 AND NOT attisdropped`, s.table).Scan(&supported); err != nil || !supported {
		return errors.New("无法识别旧版卷登记表结构")
	}
	var unknown bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM "+s.table+" WHERE key <> 'records.json' AND key NOT LIKE 'history/%' AND key NOT LIKE 'backups/%' AND key NOT LIKE 'recovery-%.json')").Scan(&unknown); err != nil || unknown {
		return errors.New("旧版卷登记表包含无法识别的记录")
	}
	var data []byte
	if err := tx.QueryRow(ctx, "SELECT string_agg(payload, ''::bytea ORDER BY part) FROM "+s.table+" WHERE key='records.json'").Scan(&data); err != nil {
		return err
	}
	for _, sql := range []string{
		"DELETE FROM " + s.table,
		"ALTER TABLE " + s.table + " RENAME COLUMN key TO name",
		"ALTER TABLE " + s.table + " DROP COLUMN part, DROP COLUMN payload",
		"ALTER TABLE " + s.table + " ADD PRIMARY KEY (name), ADD COLUMN connection jsonb, ADD COLUMN retired_endpoint text, ADD CHECK ((connection IS NULL) <> (retired_endpoint IS NULL))",
	} {
		if _, err := tx.Exec(ctx, sql); err != nil {
			return err
		}
	}
	if data != nil {
		return s.importCatalog(ctx, tx, data)
	}
	return nil
}

func (s *Store) Import(ctx context.Context, dir string) error {
	path := filepath.Join(dir, "records.json")
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("旧卷登记必须为普通文件")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error {
		var populated bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM "+s.table+")").Scan(&populated); err != nil {
			return err
		}
		if populated {
			return errors.New("目标卷登记表已有数据")
		}
		return s.importCatalog(ctx, tx, data)
	})
}
