// Package migrations provides the initial schema of a private Tasks database.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
