package assessment

import (
	"database/sql"
	"embed"
	"path/filepath"

	"github.com/alekzonder/tariboy/internal/modkit"
)

// DatabaseName is the private database in the module workdir.
const DatabaseName = "assessments.db"

//go:embed migrations/*.sql
var migrations embed.FS

// OpenDB opens or initializes the assessment database under the SDK workdir lock.
func OpenDB(workdir string) (*sql.DB, error) {
	return modkit.OpenDB(filepath.Join(workdir, DatabaseName), migrations, "migrations")
}
