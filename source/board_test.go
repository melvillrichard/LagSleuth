package main

import (
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setupAuthTest gives a fresh config and data folder with two targets and no monitors running.
func setupAuthTest(t *testing.T) http.Handler {
	t.Helper()
	dataDir = t.TempDir()
	cfgPath = filepath.Join(dataDir, "config.json")
	cfg = defaultConfig()
	cfg.Targets = []string{"10.0.0.1", "10.0.0.2"}
	saveConfig()
	sessMu.Lock()
	sessions, fails = map[string]time.Time{}, map[string]*failInfo{}
	sessMu.Unlock()
	return routes()
}

func do(h http.Handler, method, path, remote, body string, hdr bool, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://lagsleuth:5055"+path, strings.NewReader(body))
	r.RemoteAddr = remote
	if hdr {
		r.Header.Set("X-LagSleuth", "1")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAdminPasswordHash(t *testing.T) {
	a := newAdminAccount("admin", "correct horse battery")
	if !a.check("admin", "correct horse battery") || !a.check("ADMIN", "correct horse battery") {
		t.Error("right password rejected")
	}
	if a.check("admin", "wrong") || a.check("other", "correct horse battery") {
		t.Error("wrong password or user accepted")
	}
	if strings.Contains(a.Hash, "correct") || a.Iter != pbkdfIter {
		t.Error("hash looks wrong")
	}
	var nilAcct *AdminAccount
	if nilAcct.check("admin", "") {
		t.Error("nil account accepted")
	}
}

func TestMutatingRoutesNeedAdmin(t *testing.T) {
	h := setupAuthTest(t)
	remote := "10.9.9.9:4000"
	mutating := []struct{ method, path, body string }{
		{"POST", "/api/targets", `{"target":"10.0.0.3"}`},
		{"PUT", "/api/targets/10.0.0.1", `{"label":"x"}`},
		{"POST", "/api/targets/order", `{"targets":["10.0.0.2","10.0.0.1"]}`},
		{"POST", "/api/targets/import", `{"text":"10.0.0.4, y"}`},
		{"DELETE", "/api/targets/10.0.0.2", ``},
		{"POST", "/api/settings", `{"metrics":false}`},
		{"POST", "/api/eventlogs/collect?key=1", ``},
	}
	// no admin password yet: remote browsers can't change anything, the server itself can
	for _, m := range mutating {
		if w := do(h, m.method, m.path, remote, m.body, true, nil); w.Code != 401 {
			t.Errorf("%s %s from a remote PC without admin: %d", m.method, m.path, w.Code)
		}
	}
	if w := do(h, "PUT", "/api/targets/10.0.0.1", "127.0.0.1:4000", `{"label":"Core"}`, true, nil); w.Code != 200 {
		t.Errorf("local edit before an admin exists: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PUT", "/api/targets/10.0.0.1", "127.0.0.1:4000", `{"label":"Core"}`, false, nil); w.Code != 403 {
		t.Errorf("edit without X-LagSleuth header: %d", w.Code)
	}

	cfg.Admin = newAdminAccount("admin", "a-long-test-password")
	saveConfig()
	for _, m := range mutating {
		if w := do(h, m.method, m.path, "127.0.0.1:4000", m.body, true, nil); w.Code != 401 {
			t.Errorf("%s %s without a session once an admin exists: %d", m.method, m.path, w.Code)
		}
	}
	// reading stays open
	for _, p := range []string{"/", "/investigate", "/api/board?span=300", "/api/targets/meta", "/api/me"} {
		if w := do(h, "GET", p, remote, "", false, nil); w.Code != 200 {
			t.Errorf("GET %s anonymously: %d", p, w.Code)
		}
	}
	if w := do(h, "POST", "/api/login", remote, `{"user":"admin","password":"a-long-test-password"}`, false, nil); w.Code != 403 {
		t.Errorf("login without header: %d", w.Code)
	}
	w := do(h, "POST", "/api/login", remote, `{"user":"admin","password":"a-long-test-password"}`, true, nil)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	var ck *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie {
			ck = c
		}
	}
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie missing or weak: %+v", ck)
	}
	if w := do(h, "PUT", "/api/targets/10.0.0.1", remote, `{"label":"Core switch","group":"DC","alert_ms":50}`, true, ck); w.Code != 200 {
		t.Errorf("signed-in edit: %d %s", w.Code, w.Body)
	}
	if m := cfg.TargetMeta["10.0.0.1"]; m.Label != "Core switch" || m.Group != "DC" || m.AlertMs != 50 {
		t.Errorf("meta not saved: %+v", m)
	}
	if w := do(h, "PUT", "/api/targets/10.0.0.1", remote, `{"label":"x"}`, false, ck); w.Code != 403 {
		t.Errorf("signed-in edit without header (CSRF): %d", w.Code)
	}
	if b, _ := os.ReadFile(filepath.Join(dataDir, "data", "audit.log")); !strings.Contains(string(b), "Core switch") {
		t.Errorf("audit log missing the edit: %q", b)
	}
	do(h, "POST", "/api/logout", remote, "", true, ck)
	if w := do(h, "PUT", "/api/targets/10.0.0.1", remote, `{"label":"x"}`, true, ck); w.Code != 401 {
		t.Errorf("edit after logout: %d", w.Code)
	}
}

func TestLoginLockout(t *testing.T) {
	if testing.Short() {
		t.Skip("each failure waits 1 s")
	}
	h := setupAuthTest(t)
	cfg.Admin = newAdminAccount("admin", "a-long-test-password")
	saveConfig()
	sessMu.Lock()
	fails["10.9.9.8"] = &failInfo{n: maxFailures - 1, until: time.Now().Add(lockoutFor)}
	sessMu.Unlock()
	if w := do(h, "POST", "/api/login", "10.9.9.8:1", `{"user":"admin","password":"nope"}`, true, nil); w.Code != 401 {
		t.Errorf("10th failure: %d", w.Code)
	}
	if w := do(h, "POST", "/api/login", "10.9.9.8:1", `{"user":"admin","password":"a-long-test-password"}`, true, nil); w.Code != 429 {
		t.Errorf("right password during lockout: %d", w.Code)
	}
	if w := do(h, "POST", "/api/login", "10.9.9.7:1", `{"user":"admin","password":"a-long-test-password"}`, true, nil); w.Code != 200 {
		t.Errorf("other IP locked out too: %d", w.Code)
	}
}

func TestPasswordSetElsewhereIsKept(t *testing.T) {
	setupAuthTest(t)
	// another process (-set-admin-password) writes the hash while this one runs with an old config in memory
	other := newAdminAccount("admin", "set-from-the-console")
	b, _ := os.ReadFile(cfgPath)
	var raw map[string]any
	json.Unmarshal(b, &raw)
	raw["admin"] = other
	b, _ = json.Marshal(raw)
	os.WriteFile(cfgPath, b, 0o644)
	reloadAdmin()
	saveConfig()
	b, _ = os.ReadFile(cfgPath)
	if !strings.Contains(string(b), other.Hash) {
		t.Error("admin hash lost by saveConfig after reload")
	}
}

func TestOldConfigLoads(t *testing.T) {
	dataDir = t.TempDir()
	cfgPath = filepath.Join(dataDir, "config.json")
	os.WriteFile(cfgPath, []byte(`{"targets":["8.8.8.8"],"port":5055}`), 0o644)
	loadConfig()
	if cfg.TLS {
		t.Error("an existing pre-1.7 config should stay on plain HTTP")
	}
	if cfg.TargetMeta == nil || cfg.BoardLossPct != 2 || len(cfg.Targets) != 1 {
		t.Errorf("defaults not filled: %+v", cfg)
	}
	os.Remove(cfgPath)
	loadConfig()
	if !cfg.TLS {
		t.Error("a new install should default to HTTPS")
	}
}

func TestParseImport(t *testing.T) {
	items, bad := parseImport("# PingPlotter export\n8.8.8.8, Google DNS, Internet\r\n\n10.0.0.1\tCore\tDC\t40\nhost.example\nbad host!, x\n")
	if len(items) != 3 || len(bad) != 1 {
		t.Fatalf("items %+v bad %v", items, bad)
	}
	if items[0] != (targetInfo{"8.8.8.8", "Google DNS", "Internet", 0}) || items[1] != (targetInfo{"10.0.0.1", "Core", "DC", 40}) {
		t.Errorf("parsed %+v", items)
	}
}

func TestBoardStatus(t *testing.T) {
	now := float64(time.Now().Unix())
	mk := func(rtts ...float64) *Monitor {
		m := &Monitor{}
		for i, r := range rtts {
			m.recent = append(m.recent, Sample{TS: now - float64(len(rtts)-i), RTT: r})
		}
		return m
	}
	nan := math.NaN()
	cases := []struct {
		name string
		m    *Monitor
		want string
	}{
		{"empty", mk(), stWaiting},
		{"ok", mk(1, 1, 1, 1, 1, 1), stOK},
		{"down", mk(1, nan, nan, nan, nan, nan), stDown},
		{"4 lost is loss, not down", mk(1, 1, nan, nan, nan, nan, 1), stAlert},
	}
	for _, c := range cases {
		if got, _, _, _ := monitorStatus(c.m, now, 2, 300); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
	m := mk(1, 1, 1)
	m.event = &Event{StartTS: now - 10}
	if got, _, since, _ := monitorStatus(m, now, 2, 300); got != stAlert || since == nil || *since != now-10 {
		t.Errorf("open event: %s %v", got, since)
	}
	m.event, m.lastEventEnd = nil, now-60
	if got, _, _, _ := monitorStatus(m, now, 2, 300); got != stRecovering {
		t.Errorf("recently recovered: %s", got)
	}
	m.lastEventEnd = now - 600
	if got, _, _, _ := monitorStatus(m, now, 2, 300); got != stOK {
		t.Errorf("recovered long ago: %s", got)
	}
}

func TestAlertMsDeviation(t *testing.T) {
	cfg = defaultConfig()
	m := &Monitor{alertMs: 30}
	if m.isDeviation(10) || !m.isDeviation(30) || !m.isDeviation(math.NaN()) {
		t.Error("alert_ms threshold not applied")
	}
}

func TestWindowSeries(t *testing.T) {
	start, end := setupSynthetic(t)
	pts, st := windowSeries("a", end-600, end, 60)
	if len(pts) != 10 || st.Sent != 60 || st.Loss != 0 || st.Avg == nil || *st.Avg != 1 || st.P95 == nil || *st.P95 != 1 {
		t.Errorf("points %d stats %+v", len(pts), st)
	}
	if *pts[0][4] != 6 { // 10 s spacing -> 6 pings per minute
		t.Errorf("bucket count %v", *pts[0][4])
	}
	_ = start
}

func TestPortFree(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port
	if portFree("0.0.0.0", busy) == nil {
		t.Errorf("port %d reported free while in use", busy)
	}
	ln2, _ := net.Listen("tcp", "127.0.0.1:0")
	free := ln2.Addr().(*net.TCPAddr).Port
	ln2.Close()
	if err := portFree("0.0.0.0", free); err != nil {
		t.Errorf("free port %d reported busy: %v", free, err)
	}
}
