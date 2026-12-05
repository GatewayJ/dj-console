// Package web serves the Vue application built by Vite.
package web

import (
	"embed"
	"io/fs"
)

//go:embed dist
var bundle embed.FS

func Files() fs.FS {
	files, err := fs.Sub(bundle, "dist")
	if err != nil {
		panic(err)
	}
	return files
}
