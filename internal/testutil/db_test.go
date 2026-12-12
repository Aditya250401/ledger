package testutil_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"

	"github.com/Aditya250401/ledger/internal/testutil"
)

var itemsSchema = fstest.MapFS{
	"0001_items.sql": {Data: []byte("CREATE TABLE items (id int PRIMARY KEY)")},
}

// Two tests running at the same time insert the same primary key. Each has
// its own database, so neither sees a conflict, and both databases are gone
// once the tests end.
func TestDatabasesAreIsolated(t *testing.T) {
	adminURL := testutil.AdminURL(t)

	var (
		mu    sync.Mutex
		names []string
	)
	t.Run("parallel", func(t *testing.T) {
		for i := range 2 {
			t.Run(strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				pool := testutil.MigratedDatabase(t, itemsSchema)

				mu.Lock()
				names = append(names, pool.Config().ConnConfig.Database)
				mu.Unlock()

				if _, err := pool.Exec(context.Background(), "INSERT INTO items VALUES (1)"); err != nil {
					t.Fatalf("insert: %v", err)
				}
			})
		}
	})
	// t.Run returns only after both parallel subtests and their cleanups ran.

	if len(names) != 2 || names[0] == names[1] {
		t.Fatalf("databases = %v, want two different ones", names)
	}

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var left int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname = ANY($1)", names).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Errorf("%d of %v still exist after cleanup", left, names)
	}
}

func TestEmptyDatabaseHasNoTables(t *testing.T) {
	pool := testutil.EmptyDatabase(t)
	var n int
	err := pool.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_tables WHERE schemaname = 'public'").Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("empty database has %d tables", n)
	}
}
