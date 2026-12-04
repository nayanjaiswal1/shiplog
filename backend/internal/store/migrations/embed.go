// Package migrations embeds shiplog's SQL schema.
package migrations

import "embed"

// FS holds the *.sql files, applied in lexical order by kit db.Migrate.
//
//go:embed *.sql
var FS embed.FS
