package statestore

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// DestroyIntent survives the interval between the JuiceFS operation and catalog removal.
type DestroyIntent struct {
	Endpoint, UUID, Claim string
	MetadataGone          bool
}

func destroyTable(c Config) string {
	name := fmt.Sprintf("destroy_%x", sha256.Sum256([]byte(c.Table)))[:45]
	return pgx.Identifier{c.Schema, name}.Sanitize()
}

func (s *Store) loadDestroys(ctx context.Context) (map[string]DestroyIntent, error) {
	rows, err := s.conn.Query(ctx, "SELECT name, intent FROM "+s.destroys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]DestroyIntent)
	for rows.Next() {
		var name string
		var intent DestroyIntent
		if err := rows.Scan(&name, &intent); err != nil {
			return nil, err
		}
		result[name] = intent
	}
	return result, rows.Err()
}

func (s *Store) SaveDestroy(ctx context.Context, name string, intent DestroyIntent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.conn.Exec(ctx, "INSERT INTO "+s.destroys+" (name,intent) VALUES ($1,$2) ON CONFLICT (name) DO UPDATE SET intent=EXCLUDED.intent", name, intent)
	return err
}
