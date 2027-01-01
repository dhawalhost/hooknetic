// Package migrations holds the database schema, built into the binary.
package migrations

import "embed"

// FS contains every migration, named {version}_{name}.{up|down}.sql.
//
//go:embed *.sql
var FS embed.FS
