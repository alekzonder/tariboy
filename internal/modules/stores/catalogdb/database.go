// Package catalogdb owns the Stores module's private SQLite schema.
package catalogdb

import (
	"database/sql"
	"embed"
	"path/filepath"

	"github.com/alekzonder/tariboy/internal/modkit"
)

// DatabaseName names both the catalog and its nightly snapshot.
const DatabaseName = "stores.db"

//go:embed migrations/*.sql
var migrations embed.FS

// OpenDB opens or initializes the catalog while the module holds the SDK workdir lock.
func OpenDB(workdir string) (*sql.DB, error) {
	return modkit.OpenDB(filepath.Join(workdir, DatabaseName), migrations, "migrations")
}
