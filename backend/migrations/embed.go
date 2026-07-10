package migrations

import "embed"

// FS contains all schema migrations shipped with the binary.
//
//go:embed *.sql
var FS embed.FS
