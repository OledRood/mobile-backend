package migrations

import "embed"

// Files contains the SQL shipped with this exact migrator build.
// Add schema changes as new numbered files; do not edit applied migrations.
//
//go:embed *.sql
var Files embed.FS
