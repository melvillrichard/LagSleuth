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
	Target   string  `json:"target"`
	Label    string  `json:"label"`
	Group    string  `json:"group"`
	AlertMs  float64 `json:"alert_ms"`
	Servers  bool    `json:"server_metrics"`
	Headroom float64 `json:"headroom_pct"`
}

func targetInfos() []targetInfo {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	out := make([]targetInfo, 0, len(cfg.Targets))
	for _, t := range cfg.Targets {
		m := cfg.TargetMeta[t]
		out = append(out, targetInfo{Target: t, Label: m.Label, Group: m.Group, AlertMs: m.AlertMs, Servers: m.Servers, Headroom: m.Headroom})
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
	m.Headroom = cleanHeadroom(m.Headroom)
	return m
}

// cleanHeadroom: 0-300 %, whole steps of 5 (what the slider offers)
func cleanHeadroom(h float64) float64 {
	if math.IsNaN(h) || h < 0 {
		return 0
	}
	return math.Min(maxHeadroom, math.Round(h/5)*5)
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

// setMonitorAlert applies a target's alert settings (alert_ms, headroom) to its running monitor; when they
// changed, the last 10 minutes are re-judged at once (and the board's cached answer dropped).
func setMonitorAlert(t string) {
	meta := targetMeta(t)
	monitorsMu.Lock()
	m := monitors[t]
	monitorsMu.Unlock()
	if m == nil {
		return
	}
	m.mu.Lock()
	changed := m.alertMs != meta.AlertMs || m.headroom != meta.Headroom
	if changed {
		m.alertMs, m.headroom = meta.AlertMs, meta.Headroom
		m.updateBaseline()
		m.reassess()
	}
	m.mu.Unlock()
	if changed {
		clearBoardCache()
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
			items[i] = targetInfo{Target: h, Label: body.Label, Group: body.Group, AlertMs: body.AlertMs}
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
	// (headroom_pct is kept unless the body has it: the edit table doesn't show the slider's setting)
	mux.HandleFunc("PUT /api/targets/{t}", func(w http.ResponseWriter, r *http.Request) {
		t := r.PathValue("t")
		var body struct {
			TargetMeta
			Headroom *float64 `json:"headroom_pct"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			badRequest(w, "invalid JSON")
			return
		}
		m := body.TargetMeta
		cfgMu.Lock()
		known := false
		for _, x := range cfg.Targets {
			known = known || x == t
		}
		if body.Headroom != nil {
			m.Headroom = *body.Headroom
		} else {
			m.Headroom = cfg.TargetMeta[t].Headroom
		}
		m = cleanMeta(m)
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
		auditf(r, "edited %s: label=%q group=%q alert_ms=%g headroom=%g%%", t, m.Label, m.Group, m.AlertMs, m.Headroom)
		writeJSON(w, map[string]any{"ok": true})
	})

	// PUT /api/targets/{t}/headroom {"headroom_pct": 40} -> only the slider's setting
	mux.HandleFunc("PUT /api/targets/{t}/headroom", func(w http.ResponseWriter, r *http.Request) {
		t := r.PathValue("t")
		var body struct {
			Headroom *float64 `json:"headroom_pct"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Headroom == nil {
			badRequest(w, "send {\"headroom_pct\": 0-300}")
			return
		}
		h := cleanHeadroom(*body.Headroom)
		cfgMu.Lock()
		known := false
		for _, x := range cfg.Targets {
			known = known || x == t
		}
		if known {
			m := cfg.TargetMeta[t]
			m.Headroom = h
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
		auditf(r, "set %s alert headroom to +%g%%", t, h)
		writeJSON(w, map[string]any{"ok": true, "headroom_pct": h})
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
