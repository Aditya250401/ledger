package db

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration is one numbered SQL file.
type Migration struct {
	Version int64
	Name    string // file name, for error messages
	SQL     string
}

var migrationName = regexp.MustCompile(`^([0-9]+)_[a-z0-9_]+\.sql$`)

// LoadMigrations reads the migration files at the top level of fsys and
// returns them in version order. Files are named NNNN_description.sql.
// Files that do not end in .sql (a README, say) are ignored; a .sql file with
// a malformed name or a version used twice is an error, so a typo cannot
// silently skip a migration.
func LoadMigrations(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("db: read migrations: %w", err)
	}
	var migs []Migration
	seen := map[int64]string{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !isSQL(name) {
			continue
		}
		m := migrationName.FindStringSubmatch(name)
		if m == nil {
			return nil, fmt.Errorf("db: migration %q: name must look like 0001_description.sql", name)
		}
		version, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("db: migration %q: version must be a positive number", name)
		}
		if other, dup := seen[version]; dup {
			return nil, fmt.Errorf("db: migrations %q and %q share version %d", other, name, version)
		}
		seen[version] = name
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("db: read migration %q: %w", name, err)
		}
		migs = append(migs, Migration{Version: version, Name: name, SQL: string(body)})
	}
	slices.SortFunc(migs, func(a, b Migration) int { return int(a.Version - b.Version) })
	return migs, nil
}

func isSQL(name string) bool {
	return len(name) > 4 && name[len(name)-4:] == ".sql"
}

// migrationLockKey names the advisory lock that serialises migration runs.
// Advisory locks are scoped to one database, so the runtime and tool databases
// (and every per-test database) each have their own lock under this key.
const migrationLockKey int64 = 0x6c6564676572 // "ledger" in ASCII

// Migrate applies, in version order, every migration in fsys that the
// database has not recorded yet, and returns the versions it applied.
//
// Each file runs in its own transaction together with the row that records
// it, so a file is either fully applied and recorded, or not applied at all:
// a failing file leaves no half-created tables and no version row, and the
// next run tries it again.
//
// The whole run holds a session-level advisory lock on one connection. If two
// processes start at once, the second waits for the lock, then reads the
// versions the first recorded and applies nothing twice.
func Migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS) (applied []int64, err error) {
	migs, err := LoadMigrations(fsys)
	if err != nil {
		return nil, err
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("db: acquire connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLockKey); err != nil {
		return nil, fmt.Errorf("db: take migration lock: %w", err)
	}
	defer func() {
		// Unlock even if ctx was cancelled. If unlocking fails, close the
		// connection instead: the server drops a session's locks when the
		// session ends, and the pool must not reuse a connection that might
		// still hold the lock.
		if _, uerr := conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLockKey); uerr != nil {
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
			err = errors.Join(err, fmt.Errorf("db: release migration lock: %w", uerr))
		}
	}()

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    bigint PRIMARY KEY,
		applied_at timestamptz NOT NULL DEFAULT clock_timestamp()
	)`); err != nil {
		return nil, fmt.Errorf("db: create schema_migrations: %w", err)
	}

	done, err := recordedVersions(ctx, conn.Conn())
	if err != nil {
		return nil, err
	}

	for _, m := range migs {
		if done[m.Version] {
			continue
		}
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			// No arguments, so pgx sends this with the simple protocol, which
			// accepts several statements in one file.
			if _, err := tx.Exec(ctx, m.SQL); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", m.Version)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("db: migration %s: %w", m.Name, err)
		}
		applied = append(applied, m.Version)
	}
	return applied, nil
}

func recordedVersions(ctx context.Context, conn *pgx.Conn) (map[int64]bool, error) {
	rows, err := conn.Query(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("db: read schema_migrations: %w", err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("db: read schema_migrations: %w", err)
	}
	done := make(map[int64]bool, len(versions))
	for _, v := range versions {
		done[v] = true
	}
	return done, nil
}
