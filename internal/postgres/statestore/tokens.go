package statestore

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// A binding is a digest of the volume identity. Only the random generation
// and revocation state are stored. No bearer credential is persisted here.
type MountTokenState struct {
	Generation string
	Revoked    bool
}

func tokenTable(c Config) string {
	// Keep catalogs in the same private schema independent, even for long names.
	name := fmt.Sprintf("mount_tokens_%x", sha256.Sum256([]byte(c.Table)))[:45]
	return pgx.Identifier{c.Schema, name}.Sanitize()
}

func (s *Store) loadTokens(ctx context.Context) (map[string]MountTokenState, error) {
	states := make(map[string]MountTokenState)
	rows, err := s.conn.Query(ctx, "SELECT binding,generation,revoked FROM "+s.tokens)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var state MountTokenState
		if err := rows.Scan(&key, &state.Generation, &state.Revoked); err != nil {
			return nil, err
		}
		states[key] = state
	}
	return states, rows.Err()
}

func (s *Store) SetMountToken(ctx context.Context, binding string, state MountTokenState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.conn.Exec(ctx, "INSERT INTO "+s.tokens+
		" (binding,generation,revoked) VALUES ($1,$2,$3) ON CONFLICT (binding) DO UPDATE SET generation=EXCLUDED.generation, revoked=EXCLUDED.revoked",
		binding, state.Generation, state.Revoked)
	return err
}
