package web

import (
	"embed"
	"io/fs"
)

//go:embed all:static
var embedded embed.FS

func StaticFS() (fs.FS, error) {
	return fs.Sub(embedded, "static")
}
