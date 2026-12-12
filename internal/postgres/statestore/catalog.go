package statestore

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"juicefs-console/internal/filesystem"
)

type Connection struct {
	Profile     filesystem.Profile
	Secret      []byte
	VolumeUUID  string `json:",omitempty"`
	Initialized bool   `json:",omitempty"`
}

type Catalog struct {
	Destroys        map[string]DestroyIntent
	MountTokens     map[string]MountTokenState
	Connections     map[string]Connection
	RetiredProfiles map[string]string
}

func (s *Store) Load(ctx context.Context) (Catalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := Catalog{Connections: make(map[string]Connection), RetiredProfiles: make(map[string]string)}
	tokens, err := s.loadTokens(ctx)
	if err != nil {
		return c, err
	}
	c.MountTokens = tokens
	c.Destroys, err = s.loadDestroys(ctx)
	if err != nil {
		return c, err
	}
	rows, err := s.conn.Query(ctx, "SELECT name, connection, retired_endpoint FROM "+s.table)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var conn *Connection
		var retired *string
		if err := rows.Scan(&name, &conn, &retired); err != nil {
			return c, err
		}
		if retired != nil {
			c.RetiredProfiles[name] = *retired
		} else if conn == nil {
			return c, errors.New("卷登记缺少连接信息")
		} else {
			c.Connections[name] = *conn
		}
	}
	return c, rows.Err()
}

func (s *Store) Register(ctx context.Context, c Connection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.conn.Exec(ctx, "INSERT INTO "+s.table+" (name, connection) VALUES ($1,$2) ON CONFLICT (name) DO UPDATE SET connection=EXCLUDED.connection, retired_endpoint=NULL", c.Profile.Name, c)
	return err
}

// A retired endpoint hides a destroyed volume still present in the deployment file.
func (s *Store) Unregister(ctx context.Context, name, retiredEndpoint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM "+s.destroys+" WHERE name=$1", name); err != nil {
			return err
		}
		if retiredEndpoint == "" {
			_, err := tx.Exec(ctx, "DELETE FROM "+s.table+" WHERE name=$1", name)
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO "+s.table+" (name, retired_endpoint) VALUES ($1,$2) ON CONFLICT (name) DO UPDATE SET connection=NULL, retired_endpoint=EXCLUDED.retired_endpoint", name, retiredEndpoint)
		return err
	})
}

const columns = " (name text PRIMARY KEY, connection jsonb, retired_endpoint text, CHECK ((connection IS NULL) <> (retired_endpoint IS NULL)))"

func (s *Store) prepareTable(ctx context.Context, tx pgx.Tx) error {
	var legacy bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_attribute WHERE attrelid=to_regclass($1) AND attname='part' AND NOT attisdropped)", s.table).Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		return s.migrate(ctx, tx)
	}
	_, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+s.table+columns)
	return err
}
