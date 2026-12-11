//go:build !nopg

package meta

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/url"
	"runtime"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"xorm.io/xorm"
	"xorm.io/xorm/core"
	"xorm.io/xorm/dialects"
)

// A mount server owns its pools. Only database/sql connections are shared.
// Each mount has its own xorm schema, caches, transactions and JuiceFS SID.
type mountPool struct {
	mu      sync.Mutex
	limit   int
	serial  uint64
	entries map[mountPoolKey]*mountDatabase
}

type mountPoolKey struct {
	dsn, password                             [sha256.Size]byte
	host, user, database, params, tablePrefix string
	port                                      uint16
	timeout                                   time.Duration
	tls                                       bool
	options                                   sqlPoolOptions
}

type mountDatabase struct {
	id            uint64
	db            *sql.DB
	refs          int
	parallelDumps chan struct{}
}

func newMountPool(maxOpenConns int) *mountPool {
	if maxOpenConns <= 0 {
		maxOpenConns = 32
	}
	return &mountPool{limit: maxOpenConns, entries: make(map[mountPoolKey]*mountDatabase)}
}

func (p *mountPool) newMeta(ctx context.Context, addr string, conf *Config) (Meta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return newSQLMetaWithPool(ctx, "postgres", addr, conf, p.acquire)
}

func (p *mountPool) acquire(addr, tablePrefix string, opts sqlPoolOptions) (*xorm.Engine, *sqlMountLease, error) {
	cfg, err := pgx.ParseConfig(addr)
	if err != nil {
		return nil, nil, errors.New("invalid PostgreSQL connection settings")
	}
	dialect, err := dialects.OpenDialect("pgx", addr)
	if err != nil {
		return nil, nil, err
	}
	// pgx also resolves authentication and startup parameters from the
	// environment, service files and .pgpass. Capture them at acquisition.
	params := make(url.Values, len(cfg.RuntimeParams))
	for name, value := range cfg.RuntimeParams {
		params.Set(name, value)
	}
	key := mountPoolKey{
		dsn: sha256.Sum256([]byte(addr)), password: sha256.Sum256([]byte(cfg.Password)),
		host: cfg.Host, port: cfg.Port, user: cfg.User, database: cfg.Database, params: params.Encode(),
		timeout: cfg.ConnectTimeout, tls: cfg.TLSConfig != nil, tablePrefix: tablePrefix, options: opts,
	}
	p.mu.Lock()
	entry := p.entries[key]
	if entry == nil {
		p.serial++
		entry = &mountDatabase{id: p.serial, db: stdlib.OpenDB(*cfg)}
		if opts.maxOpen <= 0 || opts.maxOpen > p.limit {
			opts.maxOpen = p.limit
		}
		entry.parallelDumps = make(chan struct{}, opts.maxOpen-1)
		opts.apply(entry.db)
		p.entries[key] = entry
	}
	entry.refs++
	p.mu.Unlock()

	release := sync.OnceValue(func() error {
		p.mu.Lock()
		entry.refs--
		if entry.refs != 0 {
			p.mu.Unlock()
			return nil
		}
		delete(p.entries, key)
		p.mu.Unlock()
		return entry.db.Close()
	})
	engine, err := xorm.NewEngineWithDialectAndDB("pgx", addr, dialect, core.FromDB(entry.db))
	if err != nil {
		_ = release()
		return nil, nil, err
	}
	// xorm installs a finalizer that closes the underlying sql.DB. Only the
	// last lease may close it, even if GC collects an earlier mount first.
	runtime.SetFinalizer(engine, nil)
	return engine, &sqlMountLease{
		release: release, parallelDumps: entry.parallelDumps,
		readNode:   mountNodeReader(entry.db, tablePrefix),
		readXattr:  mountXattrReader(entry.db, tablePrefix),
		dirFetcher: (*dbMeta).mountDirFetcher,
	}, nil
}
