package db_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Aditya250401/ledger/internal/db"
	"github.com/Aditya250401/ledger/internal/testutil"
)

func sqlFiles(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func TestLoadMigrations(t *testing.T) {
	t.Run("sorted by version, other files ignored", func(t *testing.T) {
		migs, err := db.LoadMigrations(sqlFiles(map[string]string{
			"0010_late.sql":   "SELECT 10",
			"0002_second.sql": "SELECT 2",
			"0001_first.sql":  "SELECT 1",
			"README.md":       "not a migration",
		}))
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, m := range migs {
			got = append(got, m.Version)
		}
		if want := []int64{1, 2, 10}; !slices.Equal(got, want) {
			t.Errorf("versions = %v, want %v", got, want)
		}
	})

	for name, files := range map[string]map[string]string{
		"duplicate version": {"0001_a.sql": "", "001_b.sql": ""},
		"malformed name":    {"1-create.sql": ""},
		"upper-case name":   {"0003_Create.sql": ""},
		"version zero":      {"0000_nothing.sql": ""},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := db.LoadMigrations(sqlFiles(files)); err == nil {
				t.Error("want an error")
			}
		})
	}
}

func recorded(t *testing.T, pool *pgxpool.Pool) []int64 {
	t.Helper()
	rows, err := pool.Query(context.Background(), "SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	return versions
}

func count(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMigrateTwiceAppliesEachFileOnce(t *testing.T) {
	pool := testutil.EmptyDatabase(t)
	ctx := context.Background()
	files := sqlFiles(map[string]string{
		"0001_items.sql": "CREATE TABLE items (id int PRIMARY KEY)",
		// Two statements in one file.
		"0002_seed.sql": "INSERT INTO items VALUES (1); INSERT INTO items VALUES (2);",
	})

	first, err := db.Migrate(ctx, pool, files)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(first, []int64{1, 2}) {
		t.Errorf("first run applied %v, want [1 2]", first)
	}

	second, err := db.Migrate(ctx, pool, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 0 {
		t.Errorf("second run applied %v, want nothing", second)
	}
	if got := recorded(t, pool); !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("schema_migrations = %v, want [1 2]", got)
	}
	if n := count(t, pool, "items"); n != 2 {
		t.Errorf("items has %d rows, want 2 (seed ran more than once?)", n)
	}
}

func TestMigrateBrokenFileRollsBack(t *testing.T) {
	pool := testutil.EmptyDatabase(t)
	ctx := context.Background()
	files := sqlFiles(map[string]string{
		"0001_good.sql": "CREATE TABLE good (id int)",
		// The first statement succeeds, the second is a syntax error.
		"0002_broken.sql": "CREATE TABLE half_done (id int); SELEC 1;",
	})

	applied, err := db.Migrate(ctx, pool, files)
	if err == nil {
		t.Fatal("want an error from the broken file")
	}
	if !strings.Contains(err.Error(), "0002_broken.sql") {
		t.Errorf("error %q does not name the broken file", err)
	}
	if !slices.Equal(applied, []int64{1}) {
		t.Errorf("applied = %v, want [1]", applied)
	}
	if got := recorded(t, pool); !slices.Equal(got, []int64{1}) {
		t.Errorf("schema_migrations = %v, want only [1]", got)
	}
	var exists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass('half_done') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("table half_done exists: the broken file was partly applied")
	}

	// Fix the file: the next run applies it.
	files["0002_broken.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE half_done (id int)")}
	again, err := db.Migrate(ctx, pool, files)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again, []int64{2}) {
		t.Errorf("after the fix applied %v, want [2]", again)
	}
}

func TestConcurrentRunnersApplyEachFileOnce(t *testing.T) {
	pool := testutil.EmptyDatabase(t)
	ctx := context.Background()
	files := sqlFiles(map[string]string{
		"0001_hits.sql": "CREATE TABLE hits (n int)",
		// Slow enough that the two runners overlap.
		"0002_hit.sql": "SELECT pg_sleep(0.3); INSERT INTO hits VALUES (1);",
	})

	// A second pool stands in for a second process: its own connections.
	other, err := pgxpool.NewWithConfig(ctx, pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	var (
		wg      sync.WaitGroup
		results [2][]int64
		errs    [2]error
	)
	for i, p := range []*pgxpool.Pool{pool, other} {
		wg.Go(func() { results[i], errs[i] = db.Migrate(ctx, p, files) })
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("runner %d: %v", i, err)
		}
	}
	all := append(slices.Clone(results[0]), results[1]...)
	slices.Sort(all)
	if !slices.Equal(all, []int64{1, 2}) {
		t.Errorf("runners applied %v and %v; together want exactly [1 2]", results[0], results[1])
	}
	if n := count(t, pool, "hits"); n != 1 {
		t.Errorf("hits has %d rows, want 1", n)
	}
	if got := recorded(t, pool); !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("schema_migrations = %v, want [1 2]", got)
	}
}
