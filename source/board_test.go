package main

import (
	"context"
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
	if cfg.TargetMeta == nil || cfg.BoardLossPct != 0 || cfg.AlertAfterS != 30 || cfg.FlapBreaches != 5 || len(cfg.Targets) != 1 {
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
	if items[0] != (targetInfo{Target: "8.8.8.8", Label: "Google DNS", Group: "Internet"}) || items[1] != (targetInfo{Target: "10.0.0.1", Label: "Core", Group: "DC", AlertMs: 40}) {
		t.Errorf("parsed %+v", items)
	}
}

func TestBoardStatus(t *testing.T) {
	cfg = defaultConfig()
	now := float64(time.Now().Unix())
	const hi = 500.0 // an out-of-normal reply
	nan := math.NaN()
	rep := func(n int, v float64) []float64 {
		s := make([]float64, n)
		for i := range s {
			s[i] = v
		}
		return s
	}
	cat := func(parts ...[]float64) []float64 {
		var out []float64
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	// mk feeds one ping a second, ending now, through the same tracking the live monitor uses
	mk := func(rtts ...float64) *Monitor {
		m := &Monitor{}
		for i, r := range rtts {
			m.recent = append(m.recent, Sample{TS: now - float64(len(rtts)-1-i), RTT: r, Dev: math.IsNaN(r) || r == hi})
		}
		m.replayAlerts()
		return m
	}
	// a flapping pattern: n bursts of 2 slow pings, each followed by 20 normal ones
	flaps := func(n int) []float64 {
		var out []float64
		for i := 0; i < n; i++ {
			out = append(out, hi, hi)
			out = append(out, rep(20, 1)...)
		}
		return out
	}
	cases := []struct {
		name string
		rtts []float64
		want string
	}{
		{"empty", nil, stWaiting},
		{"ok", rep(60, 1), stOK},
		{"no reply for 10 s: not yet down", cat(rep(60, 1), rep(10, nan)), stOK},
		{"no reply for 40 s: down", cat(rep(60, 1), rep(40, nan)), stDown},
		{"one spike stays ok", cat(rep(60, 1), []float64{hi}, rep(5, 1)), stOK},
		{"slow for 15 s: not yet", cat(rep(60, 1), rep(15, hi)), stOK},
		{"slow for 40 s: alert", cat(rep(60, 1), rep(40, hi)), stAlert},
		{"bad spell with good pings mixed in still counts", cat(rep(60, 1), func() []float64 {
			var o []float64
			for i := 0; i < 20; i++ {
				o = append(o, hi, 1)
			}
			return o
		}()), stAlert},
		{"5 breaches in 10 min: not flapping", cat(rep(30, 1), flaps(5)), stOK},
		{"6 breaches in 10 min: flapping", cat(rep(30, 1), flaps(6)), stAlert},
		{"single stray slow pings are not breaches", cat(rep(30, 1), func() []float64 {
			var o []float64
			for i := 0; i < 12; i++ {
				o = append(o, hi)
				o = append(o, rep(20, 1)...)
			}
			return o
		}()), stOK},
	}
	for _, c := range cases {
		if got, why, _, _ := monitorStatus(mk(c.rtts...), now, 0, 300); got != c.want {
			t.Errorf("%s: got %s (%s) want %s", c.name, got, why, c.want)
		}
	}
	// recovered: an alert 40 s long that ended 2 minutes ago, then fine; long ago -> ok
	m := mk(cat(rep(60, 1), rep(40, hi), rep(120, 1))...)
	if got, _, _, _ := monitorStatus(m, now, 0, 300); got != stRecovering {
		t.Errorf("recently recovered: %s", got)
	}
	old := mk(cat(rep(60, 1), rep(40, hi), rep(400, 1))...) // ended 400 s ago, past the 300 s "recovered" time
	if got, _, _, _ := monitorStatus(old, now, 0, 300); got != stOK {
		t.Errorf("recovered long ago: %s", got)
	}
	// the old loss trigger only when configured
	lossy := mk(cat(rep(60, 1), func() []float64 {
		var o []float64
		for i := 0; i < 20; i++ {
			o = append(o, nan)
			o = append(o, rep(9, 1)...)
		}
		return o
	}())...)
	if got, _, _, _ := monitorStatus(lossy, now, 0, 300); got != stOK {
		t.Errorf("10%% scattered single losses with loss trigger off: %s", got)
	}
	if got, _, _, _ := monitorStatus(lossy, now, 5, 300); got != stAlert {
		t.Errorf("loss trigger set to 5%%: %s", got)
	}
}

func TestLearnedNormal(t *testing.T) {
	// LAN host: mostly 0.5 ms with jitter to 1 ms and rare stalls -> out of normal above ~10 ms
	lan := map[int]int{5: 3000, 6: 500, 10: 300, 4000: 10}
	l := learnNormalFrom(lan, 3810, 24, 1.5, 10)
	if l == nil || l.Median != 0.5 || l.P95 != 1 || l.Upper != 10.5 {
		t.Errorf("lan normal %+v", l)
	}
	// internet host: 15 ms, p95 22 ms -> out above 33 ms, not 25
	inet := map[int]int{150: 3000, 170: 500, 220: 300}
	if l := learnNormalFrom(inet, 3800, 24, 1.5, 10); l == nil || l.Median != 15 || l.Upper != 33 {
		t.Errorf("internet normal %+v", l)
	}
	if learnNormalFrom(lan, 100, 1, 1.5, 10) != nil {
		t.Error("learned from too little history")
	}
	// the learned normal drives deviation detection
	cfg = defaultConfig()
	m := &Monitor{learned: learnNormalFrom(inet, 3800, 24, 1.5, 10)}
	m.updateBaseline()
	if *m.baseline != 15 || m.isDeviation(30) || !m.isDeviation(34) {
		t.Errorf("baseline %v threshold %v", *m.baseline, *m.threshold)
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
	if pts[0][4] != 6 { // 10 s spacing -> 6 pings per minute
		t.Errorf("bucket count %v", pts[0][4])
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

func TestBrokenConfigIsNotOverwritten(t *testing.T) {
	dataDir = t.TempDir()
	cfgPath = filepath.Join(dataDir, "config.json")
	broken := "{\n  \"targets\": [\"8.8.8.8\", \"1.1.1.1\"]\n  \"board_title\": \"Network Monitor\"\n}\n" // missing comma
	os.WriteFile(cfgPath, []byte(broken), 0o644)
	loadConfig()
	defer func() { cfgError = "" }()
	if cfgError == "" || !strings.Contains(cfgError, "line 3") {
		t.Errorf("error not reported with its line: %q", cfgError)
	}
	saveConfig()
	if b, _ := os.ReadFile(cfgPath); string(b) != broken {
		t.Error("broken config.json was overwritten")
	}
	h := routes()
	if w := do(h, "POST", "/api/settings", "127.0.0.1:1", `{"board_title":"x"}`, true, nil); w.Code != 409 {
		t.Errorf("change accepted while config.json is broken: %d", w.Code)
	}
}

func TestBoardTitleEverywhere(t *testing.T) {
	setupAuthTest(t)
	page := []byte(`<title>LagSleuth Board</title><h1>LagSleuth</h1> headers:{'X-LagSleuth':'1'} run LagSleuth.exe -x · LagSleuth's memory · a.download = ` + "`lagsleuth_${x}.png`")
	if got := string(brandPage(page)); got != string(page) && exeName() == "LagSleuth.exe" {
		t.Errorf("page changed without a title: %s", got)
	}
	// set by hand in config.json while running: picked up without a restart and not lost by the next save
	b, _ := os.ReadFile(cfgPath)
	var raw map[string]any
	json.Unmarshal(b, &raw)
	raw["board_title"] = `Network <b>Monitor</b>"`
	b, _ = json.Marshal(raw)
	os.WriteFile(cfgPath, b, 0o644)
	syncFromDisk()
	if appName() != "Network bMonitor/b" {
		t.Errorf("title not cleaned / picked up: %q", appName())
	}
	cfg.BoardTitle = "Network Monitor"
	saveConfig()
	got := string(brandPage(page))
	for _, bad := range []string{">LagSleuth", "LagSleuth Board", "LagSleuth's", "lagsleuth_"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q still in page: %s", bad, got)
		}
	}
	if !strings.Contains(got, "'X-LagSleuth'") || !strings.Contains(got, "<title>Network Monitor Board</title>") ||
		!strings.Contains(got, "network_monitor_${x}.png") || !strings.Contains(got, exeName()+" -x") {
		t.Errorf("unexpected page: %s", got)
	}
	if fileSlug() != "network_monitor" {
		t.Errorf("slug %q", fileSlug())
	}
}

func TestScanSurvivesClockStepBack(t *testing.T) {
	dataDir = t.TempDir()
	store = &Store{files: map[string]*os.File{}, days: map[string]string{}}
	now := float64(time.Now().Unix())
	base := now - 1800
	// normal for 10 min, then the clock runs 20 min ahead for 2 min, then it is stepped back and carries on
	for i := 0.0; i < 600; i++ {
		store.Append("x", Sample{TS: base + i, RTT: 1})
	}
	for i := 0.0; i < 120; i++ {
		store.Append("x", Sample{TS: base + 600 + 1200 + i + 600, RTT: 1})
	}
	for i := 0.0; i < 900; i++ {
		store.Append("x", Sample{TS: base + 600 + i, RTT: 1})
	}
	store.Close("x")
	n, last := 0, 0.0
	Scan("x", now-1800, now, func(s Sample) {
		if s.TS <= now {
			n++
			last = math.Max(last, s.TS)
		}
	})
	if n != 1500 || last != base+1499 {
		t.Errorf("read %d samples up to %v, want 1500 up to %v", n, last, base+1499)
	}
	d := diagTarget("x")
	f := d["files_newest_first"].([]diagFile)
	if len(f) == 0 || f[0].OutOfOrder != 1 || f[0].Future != 120 || !f[0].Aligned {
		t.Errorf("diag: %+v", f)
	}
}

func TestProxyRequestsAreRemote(t *testing.T) {
	setupAuthTest(t) // no admin password yet: only the server itself may change things
	direct := routes()
	proxied := viaProxyHandler(routes())
	send := func(h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:8096"+path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:50000" // IIS connects from the server itself
		r.Header.Set("X-LagSleuth", "1")
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	xff := map[string]string{"X-Forwarded-For": "10.1.2.3:51234"}
	if w := send(proxied, "PUT", "/api/targets/10.0.0.1", `{"label":"x"}`, xff); w.Code != 401 {
		t.Errorf("office PC through IIS could edit without signing in: %d", w.Code)
	}
	if w := send(direct, "PUT", "/api/targets/10.0.0.1", `{"label":"x"}`, nil); w.Code != 200 {
		t.Errorf("browser on the server itself refused: %d", w.Code)
	}
	if w := send(proxied, "POST", "/api/credentials", `{"host":"10.0.0.1","user":"a","password":"b"}`, map[string]string{"Host": "localhost"}); w.Code < 400 {
		t.Errorf("credentials accepted through IIS: %d", w.Code)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-For", "spoofed, 10.9.8.7:1234")
	r = r.WithContext(context.WithValue(r.Context(), proxyKey{}, true))
	if ip := remoteIP(r); ip != "10.9.8.7" {
		t.Errorf("client address from IIS = %q", ip)
	}
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "10.5.5.5:1"
	r2.Header.Set("X-Forwarded-For", "127.0.0.1")
	if ip := remoteIP(r2); ip != "10.5.5.5" {
		t.Errorf("X-Forwarded-For trusted on a direct connection: %q", ip)
	}
}

func TestConfigUpgrade(t *testing.T) {
	dataDir = t.TempDir()
	cfgPath = filepath.Join(dataDir, "config.json")
	// a 1.7 board config: 30-day retention written by the old default, no metrics_auto / config_version
	os.WriteFile(cfgPath, []byte(`{"targets":["10.0.0.1"],"retention_days":30,"tls":true,"target_meta":{}}`), 0o644)
	loadConfig()
	if cfg.RetentionDays != 90 || cfg.MetricsAuto || cfg.ConfigVersion != configVersion {
		t.Errorf("board config not upgraded: retention %d auto %v version %d", cfg.RetentionDays, cfg.MetricsAuto, cfg.ConfigVersion)
	}
	if serverMetricsFor("10.0.0.1") {
		t.Error("server metrics on without the target being ticked")
	}
	cfg.TargetMeta["10.0.0.1"] = TargetMeta{Servers: true}
	if !serverMetricsFor("10.0.0.1") || serverMetricsFor("8.8.8.8") {
		t.Error("server metrics tick not honoured")
	}
	// an original investigation-tool config keeps polling every private host, and a chosen retention stays
	os.WriteFile(cfgPath, []byte(`{"targets":["10.0.0.1"],"retention_days":14}`), 0o644)
	loadConfig()
	if !cfg.MetricsAuto || cfg.RetentionDays != 14 {
		t.Errorf("old config changed: auto %v retention %d", cfg.MetricsAuto, cfg.RetentionDays)
	}
}

func TestAuditTrimAndLogRotation(t *testing.T) {
	dataDir = t.TempDir()
	os.MkdirAll(filepath.Join(dataDir, "data"), 0o755)
	p := filepath.Join(dataDir, "data", "audit.log")
	old := time.Now().AddDate(0, -4, 0).Format("2006-01-02 15:04:05")
	recent := time.Now().Format("2006-01-02 15:04:05")
	os.WriteFile(p, []byte(old+" admin from x: old\r\n"+recent+" admin from x: new\r\n"), 0o644)
	trimAuditLog(float64(time.Now().AddDate(0, 0, -90).Unix()))
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "old") || !strings.Contains(string(b), "new") {
		t.Errorf("audit log after trim: %q", b)
	}
	lp := filepath.Join(dataDir, "lagsleuth.log")
	l, err := newRotatingLog(lp)
	if err != nil {
		t.Fatal(err)
	}
	chunk := []byte(strings.Repeat("x", 1<<20))
	for i := 0; i < 12; i++ {
		l.Write(chunk)
	}
	l.f.Close()
	a, _ := os.Stat(lp)
	b, _ := os.Stat(lp + ".1")
	if a == nil || b == nil || a.Size() > logRotateBytes || b.Size() > logRotateBytes {
		t.Errorf("log not rotated: %v %v", a, b)
	}
}

func TestConfigUpgradeLossTrigger(t *testing.T) {
	dataDir = t.TempDir()
	cfgPath = filepath.Join(dataDir, "config.json")
	// a 1.8.0 config: version 2, the old 2% loss trigger written out by the old default
	os.WriteFile(cfgPath, []byte(`{"targets":["10.0.0.1"],"board_loss_pct":2,"config_version":2,"target_meta":{}}`), 0o644)
	loadConfig()
	if cfg.BoardLossPct != 0 || cfg.AlertAfterS != 30 || cfg.ConfigVersion != configVersion {
		t.Errorf("not upgraded: loss %v after %v version %d", cfg.BoardLossPct, cfg.AlertAfterS, cfg.ConfigVersion)
	}
	// someone's own value is kept
	os.WriteFile(cfgPath, []byte(`{"targets":["10.0.0.1"],"board_loss_pct":7,"config_version":2,"target_meta":{}}`), 0o644)
	loadConfig()
	if cfg.BoardLossPct != 7 {
		t.Errorf("own loss trigger lost: %v", cfg.BoardLossPct)
	}
}

// Headroom raises the alert level above the learned one, and re-judging the last minutes clears an alert that
// only the old level caused.
func TestHeadroom(t *testing.T) {
	cfg = defaultConfig()
	now := float64(time.Now().Unix())
	m := &Monitor{learned: &learnedNormal{Median: 20, P95: 22, Upper: 33}}
	m.updateBaseline()
	if *m.threshold != 33 || *m.rawThreshold != 33 {
		t.Fatalf("no headroom: threshold %v raw %v, want 33", *m.threshold, *m.rawThreshold)
	}
	// 2 minutes at 40 ms: out of normal at 33 ms
	for i := 0; i < 120; i++ {
		rtt := 40.0
		m.recent = append(m.recent, Sample{TS: now - float64(119-i), RTT: rtt, Dev: m.isDeviation(rtt)})
	}
	m.replayAlerts()
	if st, _, _ := m.al.state(now, currentAlertRules()); st != stAlert {
		t.Fatalf("before: status %s, want alert", st)
	}
	m.headroom = 50 // 33 ms + 50 % = 49.5 ms
	m.updateBaseline()
	m.reassess()
	if *m.threshold != 49.5 || *m.rawThreshold != 33 {
		t.Fatalf("+50%%: threshold %v raw %v, want 49.5 / 33", *m.threshold, *m.rawThreshold)
	}
	if st, _, _ := m.al.state(now, currentAlertRules()); st != "" {
		t.Fatalf("after +50%%: status %q, want none", st)
	}
	if cleanHeadroom(1000) != maxHeadroom || cleanHeadroom(-5) != 0 || cleanHeadroom(42) != 40 || cleanHeadroom(math.NaN()) != 0 {
		t.Fatal("cleanHeadroom limits")
	}
}
