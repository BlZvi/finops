// Package store is the PostgreSQL persistence layer.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Env vars for the write pool and the read-only AI pool.
const (
	DatabaseURLEnv   = "FINOPS_DATABASE_URL"
	AIDatabaseURLEnv = "FINOPS_AI_DATABASE_URL"
)

// lockPoolSize bounds concurrently held advisory locks (each holds one session). It is a
// separate pool so held locks can never starve the work pool and deadlock a sync.
const lockPoolSize = 32

// Store wraps a pgx pool for queries and a second one dedicated to advisory locks.
type Store struct {
	Pool  *pgxpool.Pool
	locks *pgxpool.Pool
}

// Open connects using FINOPS_DATABASE_URL.
func Open(ctx context.Context) (*Store, error) { return OpenEnv(ctx, DatabaseURLEnv) }

// OpenEnv connects using the URL in the named env var.
func OpenEnv(ctx context.Context, env string) (*Store, error) {
	url := os.Getenv(env)
	if url == "" {
		return nil, fmt.Errorf("%s not set", env)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	lcfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		pool.Close()
		return nil, err
	}
	lcfg.MaxConns, lcfg.MinConns = lockPoolSize, 0
	locks, err := pgxpool.NewWithConfig(ctx, lcfg)
	if err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{Pool: pool, locks: locks}, nil
}

// Close releases both pools.
func (s *Store) Close() {
	s.locks.Close()
	s.Pool.Close()
}

// Migrate applies embedded migrations. Concurrent callers (several instances starting together,
// or a restart racing a CLI call) are serialized with an advisory lock: goose does not do this
// itself, and two runs on an empty database collide while creating its version table.
func (s *Store) Migrate(ctx context.Context) error {
	conn, err := s.locks.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	// Blocking (not try-): the loser waits, then finds nothing left to apply.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended('finops:migrate', 0))`); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtextextended('finops:migrate', 0))`)
	}()
	db := stdlib.OpenDBFromPool(s.Pool)
	defer func() { _ = db.Close() }()
	return migrateDB(ctx, db)
}

func migrateDB(ctx context.Context, db *sql.DB) error {
	goose.SetBaseFS(migrations)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	return goose.UpContext(ctx, db, "migrations")
}

var ErrNotFound = errors.New("not found")
