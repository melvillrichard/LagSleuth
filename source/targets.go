package main

// Target list editing: add / remove / label / group / reorder / bulk import. Every route here changes
// config.json, so adminGate (auth.go) only lets them through for a signed-in admin.

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
)

type targetInfo struct {
	Target  string  `json:"target"`
	Label   string  `json:"label"`
	Group   string  `json:"group"`
	AlertMs float64 `json:"alert_ms"`
	Servers bool    `json:"server_metrics"`
}

func targetInfos() []targetInfo {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	out := make([]targetInfo, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		m := cfg.TargetMeta[t]
		out = append(out, targetInfo{t, m.Label, m.Group, m.AlertMs, m.Servers})
	}
	return out
}

func cleanText(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

func cleanMeta(m TargetMeta) TargetMeta {
	m.Label, m.Group = cleanText(m.Label, 80), cleanText(m.Group, 60)
	if math.IsNaN(m.AlertMs) || m.AlertMs < 0 {
		m.AlertMs = 0
	}
	m.AlertMs = math.Min(m.AlertMs, 60000)
	return m
}

// addTargets adds hosts (already validated) with optional metadata; existing hosts get the metadata updated
// only where the new value is non-empty. Returns the hosts that were new.
func addTargets(items []targetInfo) []string {
	var added []string
	cfgMu.Lock()
	for _, it := range items {
		found := false
		for _, t := range cfg.Targets {
			if t == it.Target {
				found = true
			}
		}
		if !found {
			cfg.Targets = append(cfg.Targets, it.Target)
			added = append(added, it.Target)
		}
		m := cfg.TargetMeta[it.Target]
		n := cleanMeta(TargetMeta{Label: it.Label, Group: it.Group, AlertMs: it.AlertMs, Servers: it.Servers})
		if n.Label != "" {
			m.Label = n.Label
		}
		if n.Group != "" {
			m.Group = n.Group
		}
		if n.AlertMs > 0 {
			m.AlertMs = n.AlertMs
		}
		if n.Servers {
			m.Servers = true
		}
		if m != (TargetMeta{}) {
			cfg.TargetMeta[it.Target] = m
		}
	}
	saveConfig()
	cfgMu.Unlock()
	for _, it := range items {
		startMonitor(it.Target)
		setMonitorAlert(it.Target)
	}
	return added
}

func setMonitorAlert(t string) {
	a := targetMeta(t).AlertMs
	monitorsMu.Lock()
	m := monitors[t]
	monitorsMu.Unlock()
	if m != nil {
		m.mu.Lock()
		m.alertMs = a
		m.mu.Unlock()
	}
}

func splitHosts(s string) []string {
	return strings.FieldsFunc(s, func(c rune) bool {
		return c == ',' || c == ';' || c == ' ' || c == '\n' || c == '\r' || c == '\t'
	})
}

// parseImport reads one target per line: "host", "host, label", "host, label, group" or
// "host, label, group, alert_ms" (comma or tab separated). Blank lines and # comments are skipped.
func parseImport(text string) (items []targetInfo, bad []string) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		sep := ","
		if strings.Contains(line, "\t") {
			sep = "\t"
		}
		f := strings.Split(line, sep)
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		it := targetInfo{Target: f[0]}
		if !hostRE.MatchString(it.Target) {
			bad = append(bad, line)
			continue
		}
		if len(f) > 1 {
			it.Label = f[1]
		}
		if len(f) > 2 {
			it.Group = f[2]
		}
		if len(f) > 3 {
			it.AlertMs, _ = strconv.ParseFloat(f[3], 64)
		}
		items = append(items, it)
	}
	return items, bad
}

func badRequest(w http.ResponseWriter, msg string) {
	w.WriteHeader(400)
	writeJSON(w, map[string]string{"error": msg})
}

func targetRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/targets/meta", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, targetInfos()) })

	// POST /api/targets {"target": "1.2.3.4, host2", "label": "...", "group": "..."}
	mux.HandleFunc("POST /api/targets", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Target  string  `json:"target"`
			Label   string  `json:"label"`
			Group   string  `json:"group"`
			AlertMs float64 `json:"alert_ms"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		hosts := splitHosts(body.Target)
		var bad []string
		for _, h := range hosts {
			if !hostRE.MatchString(h) {
				bad = append(bad, h)
			}
		}
		if len(hosts) == 0 || len(bad) > 0 {
			if len(bad) == 0 {
				bad = []string{"(empty)"}
			}
			badRequest(w, "Invalid host name or IP: "+strings.Join(bad, ", "))
			return
		}
		items := make([]targetInfo, len(hosts))
		for i, h := range hosts {
			items[i] = targetInfo{h, body.Label, body.Group, body.AlertMs, false}
		}
		addTargets(items)
		auditf(r, "added %s", strings.Join(hosts, ", "))
		writeJSON(w, map[string]any{"ok": true, "added": hosts})
	})

	// POST /api/targets/import {"text": "host, label, group\n..."}
	mux.HandleFunc("POST /api/targets/import", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text string `json:"text"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		items, bad := parseImport(body.Text)
		if len(bad) > 0 {
			badRequest(w, "Not a valid host name or IP on line(s): "+strings.Join(bad, " | "))
			return
		}
		if len(items) == 0 {
			badRequest(w, "Nothing to import")
			return
		}
		added := addTargets(items)
		auditf(r, "imported %d targets (%d new)", len(items), len(added))
		writeJSON(w, map[string]any{"ok": true, "count": len(items), "added": added})
	})

	// PUT /api/targets/{t} {"label": "...", "group": "...", "alert_ms": 0} -> replaces the metadata
	mux.HandleFunc("PUT /api/targets/{t}", func(w http.ResponseWriter, r *http.Request) {
		t := r.PathValue("t")
		var m TargetMeta
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			badRequest(w, "invalid JSON")
			return
		}
		m = cleanMeta(m)
		cfgMu.Lock()
		known := false
		for _, x := range cfg.Targets {
			known = known || x == t
		}
		if known {
			if m == (TargetMeta{}) {
				delete(cfg.TargetMeta, t)
			} else {
				cfg.TargetMeta[t] = m
			}
			saveConfig()
		}
		cfgMu.Unlock()
		if !known {
			w.WriteHeader(404)
			writeJSON(w, map[string]string{"error": "unknown target"})
			return
		}
		setMonitorAlert(t)
		auditf(r, "edited %s: label=%q group=%q alert_ms=%g", t, m.Label, m.Group, m.AlertMs)
		writeJSON(w, map[string]any{"ok": true})
	})

	// POST /api/targets/order {"targets": [...]} -> new order; unknown names ignored, missing ones kept at the end
	mux.HandleFunc("POST /api/targets/order", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Targets []string `json:"targets"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		cfgMu.Lock()
		have := map[string]bool{}
		for _, t := range cfg.Targets {
			have[t] = true
		}
		var out []string
		for _, t := range body.Targets {
			if have[t] {
				out = append(out, t)
				delete(have, t)
			}
		}
		for _, t := range cfg.Targets {
			if have[t] {
				out = append(out, t)
			}
		}
		cfg.Targets = out
		saveConfig()
		cfgMu.Unlock()
		auditf(r, "reordered targets")
		writeJSON(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("DELETE /api/targets/{t}", func(w http.ResponseWriter, r *http.Request) {
		t := r.PathValue("t")
		cfgMu.Lock()
		kept := make([]string, 0, len(cfg.Targets))
		for _, x := range cfg.Targets {
			if x != t {
				kept = append(kept, x)
			}
		}
		cfg.Targets = kept
		delete(cfg.TargetMeta, t)
		saveConfig()
		cfgMu.Unlock()
		stopMonitor(t)
		auditf(r, "removed %s", t)
		writeJSON(w, map[string]bool{"ok": true})
	})
}
