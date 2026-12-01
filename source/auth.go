package main

// Admin sign-in. Anyone who can reach the web page can view everything; changing anything (targets, settings,
// event log collection, credentials) needs the admin password.
//
// Only a salted PBKDF2-SHA256 hash of the admin password is stored (config.json "admin"); it is set on the server
// with  LagSleuth.exe -set-admin-password . Sessions are random tokens held in memory, so restarting LagSleuth
// signs everyone out. Until an admin password exists, changes are allowed only from a browser on the server itself.
//
// This is separate from the server credentials in creds.go, which are never written anywhere.

import (
	"bufio"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type AdminAccount struct {
	User string `json:"user"`
	Salt string `json:"salt"` // base64
	Hash string `json:"hash"` // base64 PBKDF2-SHA256
	Iter int    `json:"iter"`
}

const (
	pbkdfIter     = 600000
	sessionCookie = "ls_session"
	sessionTTL    = 12 * time.Hour
	maxFailures   = 10
	lockoutFor    = 5 * time.Minute
)

func hashPassword(pw string, salt []byte, iter int) []byte {
	k, err := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	if err != nil {
		panic(err) // only for invalid parameters, which are constants here
	}
	return k
}

func newAdminAccount(user, pw string) *AdminAccount {
	salt := make([]byte, 16)
	rand.Read(salt)
	return &AdminAccount{User: user, Salt: base64.StdEncoding.EncodeToString(salt),
		Hash: base64.StdEncoding.EncodeToString(hashPassword(pw, salt, pbkdfIter)), Iter: pbkdfIter}
}

func (a *AdminAccount) check(user, pw string) bool {
	if a == nil || a.Hash == "" {
		return false
	}
	salt, err1 := base64.StdEncoding.DecodeString(a.Salt)
	want, err2 := base64.StdEncoding.DecodeString(a.Hash)
	if err1 != nil || err2 != nil || a.Iter < 1 {
		return false
	}
	got := hashPassword(pw, salt, a.Iter)
	userOK := subtle.ConstantTimeCompare([]byte(strings.ToLower(user)), []byte(strings.ToLower(a.User))) == 1
	return subtle.ConstantTimeCompare(got, want) == 1 && userOK
}

func adminConfigured() bool {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	return cfg.Admin != nil && cfg.Admin.Hash != ""
}

// reloadAdmin picks up a password set with -set-admin-password while LagSleuth (e.g. the service) is running.
// A changed password signs out every existing session.
func reloadAdmin() {
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		return
	}
	var c struct {
		Admin *AdminAccount `json:"admin"`
	}
	if json.Unmarshal(b, &c) != nil || c.Admin == nil || c.Admin.Hash == "" {
		return
	}
	cfgMu.Lock()
	changed := cfg.Admin == nil || cfg.Admin.Hash != c.Admin.Hash || cfg.Admin.User != c.Admin.User
	if changed {
		cfg.Admin = c.Admin
	}
	cfgMu.Unlock()
	if changed {
		sessMu.Lock()
		sessions = map[string]time.Time{}
		sessMu.Unlock()
	}
}

// ---------------------------------------------------------------------------- sessions

var (
	sessMu   sync.Mutex
	sessions = map[string]time.Time{} // token -> expiry
	fails    = map[string]*failInfo{} // remote IP -> failed logins
)

type failInfo struct {
	n     int
	until time.Time
}

func newSession() string {
	b := make([]byte, 32)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	sessMu.Lock()
	sessions[tok] = time.Now().Add(sessionTTL)
	sessMu.Unlock()
	return tok
}

// sessionValid checks the cookie and slides its expiry.
func sessionValid(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	sessMu.Lock()
	defer sessMu.Unlock()
	exp, ok := sessions[c.Value]
	if !ok || time.Now().After(exp) {
		delete(sessions, c.Value)
		return false
	}
	sessions[c.Value] = time.Now().Add(sessionTTL)
	return true
}

func sessionSweeper() {
	for range time.Tick(10 * time.Minute) {
		now := time.Now()
		sessMu.Lock()
		for k, v := range sessions {
			if now.After(v) {
				delete(sessions, k)
			}
		}
		for k, f := range fails {
			if now.After(f.until) {
				delete(fails, k)
			}
		}
		sessMu.Unlock()
	}
}

func remoteIP(r *http.Request) string {
	if viaProxy(r) {
		return proxyClientIP(r)
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func isLoopbackReq(r *http.Request) bool {
	if viaProxy(r) {
		return false
	}
	ip := net.ParseIP(remoteIP(r))
	return ip != nil && ip.IsLoopback()
}

// canEdit: a signed-in admin, or (until an admin password is set) a browser on the server itself.
func canEdit(r *http.Request) bool {
	if adminConfigured() {
		return sessionValid(r)
	}
	return isLoopbackReq(r)
}

// adminGate lets every GET through and requires canEdit plus the X-LagSleuth header (which a cross-site form or
// image can't send) for anything that changes state.
func adminGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/login" || r.URL.Path == "/api/logout" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("X-LagSleuth") != "1" {
			w.WriteHeader(403)
			writeJSON(w, map[string]string{"error": "missing X-LagSleuth header"})
			return
		}
		if cfgError != "" { // changes couldn't be saved, and the broken file must not be overwritten
			w.WriteHeader(409)
			writeJSON(w, map[string]string{"error": "config.json on the server has an error (" + cfgError + "). Fix it and restart before making changes."})
			return
		}
		syncFromDisk() // a password or title set by hand meanwhile must not be lost by the next saveConfig
		if !canEdit(r) {
			w.WriteHeader(401)
			msg := "Sign in as admin to make changes"
			if !adminConfigured() {
				msg = "No admin password is set yet: changes are only allowed on the server itself. Run " + exeName() + " -set-admin-password there."
			}
			writeJSON(w, map[string]string{"error": msg})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// auditf records who changed what in <data>/data/audit.log (and the console / service log).
func auditf(r *http.Request, format string, args ...any) {
	who := "admin"
	if !adminConfigured() {
		who = "local"
	} else {
		cfgMu.Lock()
		if cfg.Admin != nil {
			who = cfg.Admin.User
		}
		cfgMu.Unlock()
	}
	line := fmt.Sprintf("%s %s from %s: %s", time.Now().Format("2006-01-02 15:04:05"), who, remoteIP(r), fmt.Sprintf(format, args...))
	log.Print(line)
	p := filepath.Join(dataDir, "data", "audit.log")
	os.MkdirAll(filepath.Dir(p), 0o755)
	if f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		f.WriteString(line + "\r\n")
		f.Close()
	}
}

func authRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		reloadAdmin()
		configured := adminConfigured()
		user := ""
		if configured && sessionValid(r) {
			cfgMu.Lock()
			user = cfg.Admin.User
			cfgMu.Unlock()
		}
		writeJSON(w, map[string]any{"admin": user != "", "user": user, "configured": configured,
			"can_edit": canEdit(r), "version": version})
	})

	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-LagSleuth") != "1" {
			w.WriteHeader(403)
			writeJSON(w, map[string]string{"error": "missing X-LagSleuth header"})
			return
		}
		ip := remoteIP(r)
		sessMu.Lock()
		f := fails[ip]
		locked := f != nil && f.n >= maxFailures && time.Now().Before(f.until)
		sessMu.Unlock()
		if locked {
			w.WriteHeader(429)
			writeJSON(w, map[string]string{"error": "Too many failed sign-ins. Try again in a few minutes."})
			return
		}
		var body struct {
			User     string `json:"user"`
			Password string `json:"password"`
		}
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
		reloadAdmin()
		cfgMu.Lock()
		acct := cfg.Admin
		cfgMu.Unlock()
		if acct == nil {
			w.WriteHeader(400)
			writeJSON(w, map[string]string{"error": "No admin password is set. Run LagSleuth.exe -set-admin-password on the server."})
			return
		}
		if !acct.check(body.User, body.Password) {
			sessMu.Lock()
			if fails[ip] == nil {
				fails[ip] = &failInfo{}
			}
			fails[ip].n++
			fails[ip].until = time.Now().Add(lockoutFor)
			sessMu.Unlock()
			log.Printf("failed admin sign-in from %s", ip)
			time.Sleep(time.Second)
			w.WriteHeader(401)
			writeJSON(w, map[string]string{"error": "Wrong user name or password"})
			return
		}
		sessMu.Lock()
		delete(fails, ip)
		sessMu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: newSession(), Path: "/", HttpOnly: true,
			Secure: r.TLS != nil || viaProxy(r), SameSite: http.SameSiteStrictMode})
		auditf(r, "signed in")
		writeJSON(w, map[string]any{"ok": true, "user": acct.User})
	})

	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookie); err == nil {
			sessMu.Lock()
			delete(sessions, c.Value)
			sessMu.Unlock()
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
			Secure: r.TLS != nil || viaProxy(r), SameSite: http.SameSiteStrictMode})
		writeJSON(w, map[string]any{"ok": true})
	})
}

// ---------------------------------------------------------------------------- -set-admin-password

func setAdminPasswordCLI(user string) int {
	user = strings.TrimSpace(user)
	if user == "" {
		user = "admin"
	}
	fmt.Printf("Setting the LagSleuth admin password for user %q\n(config: %s)\n\n", user, cfgPath)
	in := bufio.NewReader(os.Stdin)
	pw1, err := readSecret("New password: ", in)
	if err != nil {
		fmt.Println("\nCould not read the password:", err)
		return 1
	}
	if len([]rune(pw1)) < 10 {
		fmt.Println("Use at least 10 characters.")
		return 1
	}
	pw2, _ := readSecret("Repeat password: ", in)
	if pw1 != pw2 {
		fmt.Println("The passwords don't match - nothing changed.")
		return 1
	}
	cfgMu.Lock()
	cfg.Admin = newAdminAccount(user, pw1)
	saveConfig()
	cfgMu.Unlock()
	if _, err := os.Stat(cfgPath); err != nil {
		fmt.Println("Could not write", cfgPath, "- run this as Administrator.")
		return 1
	}
	fmt.Printf("Saved. Sign in on the board with user %q. A running LagSleuth picks it up at the next sign-in.\n", user)
	return 0
}

// ---------------------------------------------------------------------------- behind IIS

type proxyKey struct{}

// viaProxyHandler marks requests that came in on the proxy port (IIS forwarding networkmonitor.<domain>).
// They arrive from 127.0.0.1 but are really from office PCs, so they never count as "on the server".
func viaProxyHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proxyKey{}, true)))
	})
}

func viaProxy(r *http.Request) bool { v, _ := r.Context().Value(proxyKey{}).(bool); return v }

// proxyClientIP is the office PC's address from IIS's X-Forwarded-For ("1.2.3.4" or "1.2.3.4:5678";
// IIS appends, so the last entry is the one IIS itself saw).
func proxyClientIP(r *http.Request) string {
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return "via-proxy"
	}
	parts := strings.Split(xff, ",")
	v := strings.TrimSpace(parts[len(parts)-1])
	if h, _, err := net.SplitHostPort(v); err == nil {
		v = h
	}
	v = strings.Trim(v, "[]")
	if net.ParseIP(v) == nil {
		return "via-proxy"
	}
	return v
}

// startProxyListener serves the same site as plain HTTP on 127.0.0.1:<proxy_port>, for IIS to forward
// https://networkmonitor.<domain> to. Loopback only: nothing else on the network can reach it.
func startProxyListener() {
	cfgMu.Lock()
	port := cfg.ProxyPort
	cfgMu.Unlock()
	if port <= 0 {
		return
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		log.Printf("proxy port %d: %v", port, err)
		return
	}
	srv := &http.Server{Handler: viaProxyHandler(routes()), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
}
