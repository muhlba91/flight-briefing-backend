package migrations

import (
	"embed"
	"io/fs"
)

//go:embed *.sql
var sqlFiles embed.FS

// SQLFiles returns the embedded SQL migrations filesystem.
func SQLFiles() fs.FS {
	return sqlFiles
}
