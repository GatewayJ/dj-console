// Package postgres owns the connection settings shared by the PostgreSQL adapters.
package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

type Login struct{ URL, Password string }

func (l Login) ConnectionConfig() (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(l.URL)
	if err != nil {
		return nil, errors.New("PostgreSQL 连接参数无效")
	}
	cfg.Password = l.Password
	return cfg, nil
}

// Verify checks the supplied credentials without acquiring the active catalog's lock.
func (l Login) Verify(ctx context.Context) error {
	cfg, err := l.ConnectionConfig()
	if err != nil {
		return err
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	return conn.Close(ctx)
}
