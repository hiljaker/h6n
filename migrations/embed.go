// Package migrations embeds SQL migrations for the h6n binary.
package migrations

import "embed"

// FS contains every *.sql migration file.
//
//go:embed *.sql
var FS embed.FS
