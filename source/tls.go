package main

// HTTPS. With "cert_file" / "key_file" in config.json LagSleuth uses that certificate (e.g. one from the
// internal CA); otherwise it makes a self-signed one on first run, valid for this machine's names and IPs,
// and keeps it in the data folder (tls-cert.pem / tls-key.pem). Delete both files to make a new one.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func loadTLS() (*tls.Config, error) {
	cfgMu.Lock()
	certFile, keyFile := cfg.CertFile, cfg.KeyFile
	cfgMu.Unlock()
	if certFile == "" || keyFile == "" {
		certFile, keyFile = filepath.Join(dataDir, "tls-cert.pem"), filepath.Join(dataDir, "tls-key.pem")
		if !certUsable(certFile) {
			if err := makeSelfSigned(certFile, keyFile); err != nil {
				return nil, fmt.Errorf("creating a self-signed certificate: %w", err)
			}
			log.Printf("created self-signed HTTPS certificate %s", certFile)
		}
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("loading %s / %s: %w", certFile, keyFile, err)
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}, nil
}

// certUsable: the file exists, parses and is valid for at least another week.
func certUsable(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return false
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	return err == nil && time.Now().Add(7*24*time.Hour).Before(c.NotAfter)
}

func localNames() (dns []string, ips []net.IP) {
	dns = []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" {
		dns = append(dns, h, strings.ToLower(h))
		if cname, err := net.LookupCNAME(h); err == nil {
			if f := strings.TrimSuffix(cname, "."); f != "" && !strings.EqualFold(f, h) {
				dns = append(dns, f)
			}
		}
		if dom := os.Getenv("USERDNSDOMAIN"); dom != "" {
			dns = append(dns, strings.ToLower(h+"."+dom))
		}
	}
	ips = []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				ips = append(ips, n.IP)
			}
		}
	}
	seen := map[string]bool{}
	out := dns[:0]
	for _, d := range dns {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out, ips
}

func makeSelfSigned(certFile, keyFile string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	dns, ips := localNames()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: dns[len(dns)-1], Organization: []string{appName() + " (self-signed)"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return err
	}
	restrictKeyFile(keyFile)
	return os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

// restrictKeyFile limits the private key to SYSTEM, Administrators and the current user on Windows
// (0600 does that elsewhere).
func restrictKeyFile(path string) {
	if runtime.GOOS != "windows" {
		return
	}
	args := []string{path, "/inheritance:r", "/grant:r", "*S-1-5-18:F", "/grant:r", "*S-1-5-32-544:F"}
	if u := os.Getenv("USERNAME"); u != "" && !strings.HasSuffix(u, "$") {
		args = append(args, "/grant:r", u+":F")
	}
	if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
		log.Printf("could not restrict %s: %v %s", path, err, out)
	}
}

// httpRedirect sends plain-http visitors on port `from` to the HTTPS port.
func httpRedirect(from, to int) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		http.Redirect(w, r, "https://"+host+":"+strconv.Itoa(to)+r.URL.RequestURI(), http.StatusMovedPermanently)
	})
	srv := &http.Server{Addr: net.JoinHostPort(cfg.Host, strconv.Itoa(from)), Handler: h, ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		log.Printf("http redirect on port %d: %v", from, err)
	}
}
