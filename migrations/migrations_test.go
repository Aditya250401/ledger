package migrations_test

import (
	"io/fs"
	"testing"

	"github.com/Aditya250401/ledger/internal/db"
	"github.com/Aditya250401/ledger/migrations"
)

// The embedded files must always load: a badly named file would otherwise
// only show up when a worker starts.
func TestEmbeddedMigrationsLoad(t *testing.T) {
	for name, fsys := range map[string]fs.FS{
		"runtime": migrations.Runtime(),
		"toolsim": migrations.Toolsim(),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := db.LoadMigrations(fsys); err != nil {
				t.Fatal(err)
			}
		})
	}
}
