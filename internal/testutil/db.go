// Package testutil gives every integration test a database of its own, so
// tests can run in parallel without seeing each other's rows.
//
// A migrated test database is a copy of a template database. Copying with
// CREATE DATABASE ... TEMPLATE takes a fraction of a second; running every
// migration for every test would not, once there are many migrations.
package testutil

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Aditya250401/ledger/internal/config"
	"github.com/Aditya250401/ledger/internal/db"
)

const (
	testPrefix     = "ledger_t_"
	templatePrefix = "ledger_tmpl_"
	setupTimeout   = time.Minute
)

// AdminURL returns the URL of the server that hosts test databases (the
// runtime server). It skips the test when the URL is not set, so plain
// `go test ./...` runs without containers.
func AdminURL(tb testing.TB) string {
	tb.Helper()
	url := os.Getenv(config.EnvRuntimeDBURL)
	if url == "" {
		tb.Skipf("integration test: set %s to run it (make up, then make test)", config.EnvRuntimeDBURL)
	}
	return url
}

// EmptyDatabase creates an empty database for tb and drops it when tb ends.
func EmptyDatabase(tb testing.TB) *pgxpool.Pool {
	tb.Helper()
	return newDatabase(tb, AdminURL(tb), "")
}

// MigratedDatabase creates a database for tb holding every migration in fsys,
// and drops it when tb ends.
//
// It copies a template database whose name carries a hash of the migration
// files. The template is built at most once per test binary, and reused by
// later runs for as long as the files do not change.
func MigratedDatabase(tb testing.TB, fsys fs.FS) *pgxpool.Pool {
	tb.Helper()
	adminURL := AdminURL(tb)
	tmpl, err := templateFor(adminURL, fsys)
	if err != nil {
		tb.Fatalf("testutil: template database: %v", err)
	}
	return newDatabase(tb, adminURL, tmpl)
}

// newDatabase creates a uniquely named database, from template when it is not
// empty, and registers its removal.
func newDatabase(tb testing.TB, adminURL, template string) *pgxpool.Pool {
	tb.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()

	name := testPrefix + randomHex(6)
	create := "CREATE DATABASE " + pgx.Identifier{name}.Sanitize()
	if template != "" {
		create += " TEMPLATE " + pgx.Identifier{template}.Sanitize()
	}
	if err := adminExec(ctx, adminURL, create); err != nil {
		tb.Fatalf("testutil: %v", err)
	}

	pool, err := openDatabase(ctx, adminURL, name)
	if err != nil {
		tb.Fatalf("testutil: %v", err)
	}
	tb.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
		defer cancel()
		// FORCE ends any session a test left behind, so a leaked connection
		// cannot keep the database alive.
		if err := adminExec(ctx, adminURL, "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			tb.Errorf("testutil: %v", err)
		}
	})
	return pool
}

// One entry per migration set: the template is built at most once per binary.
var templates struct {
	sync.Mutex
	byName map[string]*templateResult
}

type templateResult struct {
	once sync.Once
	err  error
}

func templateFor(adminURL string, fsys fs.FS) (string, error) {
	name, err := templateName(fsys)
	if err != nil {
		return "", err
	}
	templates.Lock()
	if templates.byName == nil {
		templates.byName = map[string]*templateResult{}
	}
	r, ok := templates.byName[name]
	if !ok {
		r = &templateResult{}
		templates.byName[name] = r
	}
	templates.Unlock()

	r.once.Do(func() { r.err = ensureTemplate(adminURL, name, fsys) })
	return name, r.err
}

// templateName hashes every migration's version and text, so any change to
// the files gives a new template.
func templateName(fsys fs.FS) (string, error) {
	migs, err := db.LoadMigrations(fsys)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, m := range migs {
		_ = binary.Write(h, binary.BigEndian, m.Version)
		_ = binary.Write(h, binary.BigEndian, int64(len(m.SQL)))
		h.Write([]byte(m.SQL))
	}
	return templatePrefix + hex.EncodeToString(h.Sum(nil))[:16], nil
}

// ensureTemplate builds the template if no other run has built it yet.
//
// Several test binaries may start at once, so the check and the build happen
// under an advisory lock on the admin database. The template is built under a
// temporary name and renamed only when every migration has succeeded: a build
// that dies halfway leaves a stray "_build_" database, never a template that
// looks complete but is not.
func ensureTemplate(adminURL, name string, fsys fs.FS) error {
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return fmt.Errorf("connect to admin database: %w", err)
	}
	defer admin.Close(ctx) // closing the session also releases the lock

	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1, 0))", name); err != nil {
		return fmt.Errorf("lock %s: %w", name, err)
	}

	var exists bool
	if err := admin.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return fmt.Errorf("look up %s: %w", name, err)
	}
	if exists {
		return nil
	}

	build := name + "_build_" + randomHex(4)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{build}.Sanitize()); err != nil {
		return fmt.Errorf("create %s: %w", build, err)
	}
	if err := migrateDatabase(ctx, adminURL, build, fsys); err != nil {
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{build}.Sanitize()+" WITH (FORCE)")
		return err
	}
	if _, err := admin.Exec(ctx, "ALTER DATABASE "+pgx.Identifier{build}.Sanitize()+" RENAME TO "+pgx.Identifier{name}.Sanitize()); err != nil {
		return fmt.Errorf("publish %s: %w", name, err)
	}
	return nil
}

func migrateDatabase(ctx context.Context, adminURL, name string, fsys fs.FS) error {
	pool, err := openDatabase(ctx, adminURL, name)
	if err != nil {
		return err
	}
	// Every connection must be gone before the database can be renamed or
	// used as a template.
	defer pool.Close()
	if _, err := db.Migrate(ctx, pool, fsys); err != nil {
		return fmt.Errorf("migrate %s: %w", name, err)
	}
	return nil
}

func openDatabase(ctx context.Context, adminURL, name string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(adminURL)
	if err != nil {
		return nil, fmt.Errorf("parse admin URL: %w", err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	return pool, nil
}

func adminExec(ctx context.Context, adminURL, sql string) error {
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return fmt.Errorf("connect to admin database: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("%s: %w", sql, err)
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
