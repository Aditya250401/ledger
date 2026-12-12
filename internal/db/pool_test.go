package db_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Aditya250401/ledger/internal/config"
	"github.com/Aditya250401/ledger/internal/db"
)

// TestServersAreDurable checks the two settings every later guarantee rests on.
// With fsync off, a committed journal row can vanish in a power cut; with
// synchronous_commit off, it can vanish in a plain server crash. Either one
// would make "the step was recorded" a lie.
func TestServersAreDurable(t *testing.T) {
	servers := []struct{ name, url string }{
		{"runtime", os.Getenv(config.EnvRuntimeDBURL)},
		{"tool", os.Getenv(config.EnvToolDBURL)},
	}
	for _, s := range servers {
		if s.url == "" {
			t.Skipf("integration test: set %s and %s to run it (make up, then make test)",
				config.EnvRuntimeDBURL, config.EnvToolDBURL)
		}
	}

	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			pool, err := db.Connect(ctx, s.url)
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()

			for _, setting := range []string{"fsync", "synchronous_commit"} {
				var value string
				if err := pool.QueryRow(ctx, "SHOW "+setting).Scan(&value); err != nil {
					t.Fatalf("SHOW %s: %v", setting, err)
				}
				if value != "on" {
					t.Errorf("%s = %q, want on", setting, value)
				}
			}

			var version string
			if err := pool.QueryRow(ctx, "SHOW server_version").Scan(&version); err != nil {
				t.Fatalf("SHOW server_version: %v", err)
			}
			t.Logf("%s database: PostgreSQL %s", s.name, version)
		})
	}
}
