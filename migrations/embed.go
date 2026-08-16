// Package migrations embeds the SQL migration files into the binary so the
// migrate command doesn't need them mounted or copied separately into its
// runtime image.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
