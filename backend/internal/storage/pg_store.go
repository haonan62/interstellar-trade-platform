package storage

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"interstellar-trade-platform/backend/internal/domain"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type pgStore struct {
	db *sql.DB
}

const pgTxTimeout = 30 * time.Second

// NewPGStore connects to PostgreSQL and applies pending migrations. schema is
// optional: when set, all objects live in (and the connection is pinned to)
// that schema, which is how tests get isolated databases.
func NewPGStore(ctx context.Context, dsn, schema string) (*Store, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if schema != "" {
		admin := stdlib.OpenDB(*cfg)
		_, err := admin.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS `+quoteIdent(schema))
		_ = admin.Close()
		if err != nil {
			return nil, fmt.Errorf("create schema: %w", err)
		}
		if cfg.RuntimeParams == nil {
			cfg.RuntimeParams = map[string]string{}
		}
		cfg.RuntimeParams["search_path"] = schema
	}
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	p := &pgStore{db: db}
	if err := p.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{pg: p}, nil
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Ping checks that the backing store is reachable (readiness probe).
func (s *Store) Ping(ctx context.Context) error {
	if s.pg != nil {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return s.pg.db.PingContext(ctx)
	}
	return nil
}

// Close releases the connection pool (PG backend only).
func (s *Store) Close() error {
	if s.pg != nil {
		return s.pg.db.Close()
	}
	return nil
}

// dropSchema removes a test schema.
// IsPostgres reports whether the store is backed by PostgreSQL.
func (s *Store) IsPostgres() bool { return s.pg != nil }

// DB is the PostgreSQL handle, nil for the file store.
func (s *Store) DB() *sql.DB {
	if s.pg == nil {
		return nil
	}
	return s.pg.db
}

// DueTrades lists, per colony, trades with an open offer past its expiry using the index (PostgreSQL only).
func (s *Store) DueTrades(now time.Time, limit int) (map[string][]string, error) {
	return s.pg.dueTrades(now, limit)
}

func (s *Store) DropSchema(ctx context.Context, schema string) error {
	_, err := s.pg.db.ExecContext(ctx, `DROP SCHEMA IF EXISTS `+quoteIdent(schema)+` CASCADE`)
	return err
}

func (p *pgStore) migrate(ctx context.Context) error {
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	// Serialise concurrent replicas starting at the same time.
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(727001)`); err != nil {
		return err
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock(727001)`) }()
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version int PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return err
	}
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		var version int
		if _, err := fmt.Sscanf(name, "%d_", &version); err != nil {
			return fmt.Errorf("bad migration name %q", name)
		}
		var done bool
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&done); err != nil {
			return err
		}
		if done {
			continue
		}
		body, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			return err
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// run executes fn against a state loaded for sc inside one transaction.
// Writes are persisted as a diff and committed atomically; any error rolls the
// whole request back (zero state change). Serialization failures and deadlocks
// are retried; with colony locks taken in sorted order they should not occur.
func (p *pgStore) run(sc Scope, write bool, fn func(*domain.AppState) error) error {
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		err = p.once(sc, write, fn)
		if !retryablePG(err) {
			break
		}
		time.Sleep(time.Duration(5+rand.Intn(20)*(attempt+1)) * time.Millisecond) //nolint:gosec // jitter only
	}
	return mapPGError(err)
}

func (p *pgStore) once(sc Scope, write bool, fn func(*domain.AppState) error) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), pgTxTimeout)
	defer cancel()
	opts := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	if !write {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, err := p.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if sc.Lock != "" {
		if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, sc.Lock); err != nil {
			return err
		}
	}
	st, orig, err := p.load(ctx, tx, sc, write)
	if err != nil {
		return err
	}
	if err = fn(st); err != nil {
		return err
	}
	if err = sc.checkResult(st); err != nil {
		return err
	}
	if write {
		if err = p.persist(ctx, tx, st, orig, sc); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func retryablePG(err error) bool {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code == "40001" || pe.Code == "40P01"
	}
	return false
}

// mapPGError turns constraint violations into the API's error types.
func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	var app *domain.AppError
	if errors.As(err, &app) {
		return err
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "23505":
			return domain.Conflict("already exists (" + pe.ConstraintName + ")")
		case "23514":
			return domain.Conflict("constraint violated (" + pe.ConstraintName + ")")
		case "23503":
			return domain.Conflict("referenced row missing (" + pe.ConstraintName + ")")
		}
	}
	return err
}

// dueTrades lists unaccepted offers whose expiry has passed (index-backed).
func (p *pgStore) dueTrades(now time.Time, limit int) (map[string][]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), pgTxTimeout)
	defer cancel()
	// Open offers past their expiry, and expired ones whose goods are still locked
	// after the settle-by date (written as RFC 3339 in UTC, so text compares).
	rows, err := p.db.QueryContext(ctx, `(SELECT colony_id, id FROM trade_records WHERE status IN ($1, $2) AND expires_at < $3 ORDER BY expires_at LIMIT $4)
		UNION ALL
		(SELECT colony_id, id FROM trade_records WHERE status = 'expired' AND doc->'goods_locked' = 'true' AND doc->>'settle_by' < $5 ORDER BY doc->>'settle_by' LIMIT $4)`,
		domain.StatusOffered, domain.StatusReceived, now.UTC(), limit, now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	due := map[string][]string{}
	for rows.Next() {
		var colony, id string
		if err := rows.Scan(&colony, &id); err != nil {
			return nil, err
		}
		due[colony] = append(due[colony], id)
	}
	return due, rows.Err()
}
