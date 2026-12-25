package main

import (
	"embed"
	"net/http"
	"path"
)

//go:embed mind/*.js mind/*.css mind/vendor/*.js mind/vendor/*.woff2 mind/vendor/*.txt mind/vendor/*.bin mind/vendor/*.webp
var mindFiles embed.FS

func serveMindAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Use GET for a deck asset", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Path[len("/assets/"):]
	data, err := mindFiles.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	types := map[string]string{".js": "text/javascript", ".css": "text/css", ".woff2": "font/woff2", ".txt": "text/plain", ".bin": "application/octet-stream", ".webp": "image/webp"}
	w.Header().Set("Content-Type", types[path.Ext(name)])
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}
