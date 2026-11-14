// Package migrations holds the SQL files of Meet's database, built into the binary so
// that `meet migrate` needs nothing beside it.
package migrations

import "embed"

//go:embed *.sql
var Files embed.FS
