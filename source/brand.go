package main

// Branding: a logo and a name, so the wall screen carries the company's look and none of LagSleuth's.
// - logo.svg / logo.png in the data folder (next to config.json) shows top left
// - "board_title" (set in Edit targets on the board, or in config.json) replaces the name "LagSleuth" on
//   every page: board, dashboard, report, page titles, tooltips, the saved graph image

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// cleanTitle keeps a title safe to drop into HTML and JavaScript text: no markup, quotes or template syntax.
func cleanTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune("<>\"'`\\${}", r) || r < 32 {
			return -1
		}
		return r
	}, s)
	return cleanText(s, 60)
}

// appName is the name shown to people: the board title, or LagSleuth when none is set.
func appName() string {
	cfgMu.Lock()
	t := cfg.BoardTitle
	cfgMu.Unlock()
	if t = cleanTitle(t); t == "" {
		return "LagSleuth"
	}
	return t
}

// exeName is this program's file name, for "run X -set-admin-password" hints.
func exeName() string {
	if p, err := os.Executable(); err == nil {
		return filepath.Base(p)
	}
	return "LagSleuth.exe"
}

// brandPage swaps the name LagSleuth for the board title in a page, leaving the X-LagSleuth header names
// and the exe name intact.
func brandPage(b []byte) []byte {
	name := appName()
	exe := exeName()
	if name == "LagSleuth" && exe == "LagSleuth.exe" {
		return b
	}
	const hdr, exeMark = "\x00HDR\x00", "\x00EXE\x00"
	s := string(b)
	s = strings.ReplaceAll(s, "X-LagSleuth", hdr)
	s = strings.ReplaceAll(s, "LagSleuth.exe", exeMark)
	s = strings.ReplaceAll(s, "LagSleuth's", name+"'s")
	s = strings.ReplaceAll(s, "LagSleuth", name)
	s = strings.ReplaceAll(s, "`lagsleuth_", "`"+fileSlug()+"_") // saved graph images
	s = strings.ReplaceAll(s, exeMark, exe)
	s = strings.ReplaceAll(s, hdr, "X-LagSleuth")
	return bytes.Clone([]byte(s))
}

func brandRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/brand", func(w http.ResponseWriter, r *http.Request) {
		syncFromDisk()
		cfgMu.Lock()
		custom := cleanTitle(cfg.BoardTitle) != ""
		cfgMu.Unlock()
		out := map[string]any{"title": appName(), "custom": custom, "logo": nil, "exe": exeName(), "config_error": nil}
		if cfgError != "" {
			out["config_error"] = cfgError
		}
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

// fileSlug is the name used for downloaded files: "network_monitor_samples.csv" rather than lagsleuth_….
func fileSlug() string {
	var b strings.Builder
	for _, r := range strings.ToLower(appName()) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "_") {
			b.WriteByte('_')
		}
	}
	if s := strings.Trim(b.String(), "_"); s != "" {
		return s
	}
	return "lagsleuth"
}
