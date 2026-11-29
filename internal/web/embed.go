// Package web holds the panel's pages, built into the program so there is
// nothing else to install.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

//go:embed static
var files embed.FS

// Handler serves the single-page app: real files by path, index.html otherwise.
// For working on the interface, OWN_WEB_DIR serves the files from a folder
// instead (such as internal/web/static), so a reload shows each change.
func Handler() http.Handler {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	if dir := os.Getenv("OWN_WEB_DIR"); dir != "" {
		sub = os.DirFS(dir)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/" || !strings.Contains(path.Base(p), ".") {
			b, err := fs.ReadFile(sub, "index.html")
			if err != nil {
				http.Error(w, "page missing", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(b)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		if strings.HasSuffix(p, ".woff2") {
			w.Header().Set("Content-Type", "font/woff2") // not in Go's built-in list
		}
		fileServer.ServeHTTP(w, r)
	})
}
