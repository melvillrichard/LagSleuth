package main

// Branding for the board: a logo and a title, so the wall screen can carry the company's look without the
// logo being part of LagSleuth itself. Put logo.svg or logo.png in the data folder (next to config.json);
// "board_title" in config.json sets the title (default "LagSleuth").

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

var logoNames = []string{"logo.svg", "logo.png", "logo.webp", "logo.jpg"}

// logoFile returns the logo in the data folder, if any, and its modification time (for cache busting).
func logoFile() (path string, mod int64) {
	for _, n := range logoNames {
		p := filepath.Join(dataDir, n)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() < 8<<20 {
			return p, fi.ModTime().Unix()
		}
	}
	return "", 0
}

func brandRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/brand", func(w http.ResponseWriter, r *http.Request) {
		cfgMu.Lock()
		title := cfg.BoardTitle
		cfgMu.Unlock()
		if title == "" {
			title = "LagSleuth"
		}
		out := map[string]any{"title": title, "logo": nil}
		if p, mod := logoFile(); p != "" {
			out["logo"] = "/logo?v=" + strconv.FormatInt(mod, 10)
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /logo", func(w http.ResponseWriter, r *http.Request) {
		p, _ := logoFile()
		if p == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if filepath.Ext(p) == ".svg" {
			// an SVG can carry script: serve it only as an image, never as a page
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
		}
		http.ServeFile(w, r, p)
	})
}
