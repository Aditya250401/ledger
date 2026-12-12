// Package migrations embeds the numbered SQL files of both databases, so the
// worker and tool binaries carry their schema with them.
package migrations

import (
	"embed"
	"io/fs"
)

//go:embed runtime toolsim
var files embed.FS

// Runtime returns the migrations of the runtime database (workflows, journal,
// leases).
func Runtime() fs.FS { return sub("runtime") }

// Toolsim returns the migrations of the simulated tool's database.
func Toolsim() fs.FS { return sub("toolsim") }

func sub(dir string) fs.FS {
	fsys, err := fs.Sub(files, dir)
	if err != nil {
		panic(err) // dir is a constant that the embed directive guarantees
	}
	return fsys
}
