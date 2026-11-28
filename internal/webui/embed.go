package webui

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed static/*
var embeddedFiles embed.FS

// Handler returns an http.Handler serving the offline-ready local Web Console.
func Handler() http.Handler {
	sub, err := fs.Sub(embeddedFiles, "static")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})
}
