package main

import (
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// portFree reports whether LagSleuth could listen on host:port right now.
// Something already answering on localhost counts as in use too (Windows can let a wildcard listen succeed
// alongside a program bound to one specific address).
func portFree(host string, port int) error {
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 500*time.Millisecond); err == nil {
		c.Close()
		return errors.New("another program is answering on it")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return ln.Close()
}

// logToFile sends log output to <data>\lagsleuth.log (a service has no console). The previous log is kept as
// lagsleuth.log.1 once it passes 10 MB.
func logToFile() {
	p := filepath.Join(dataDir, "lagsleuth.log")
	if fi, err := os.Stat(p); err == nil && fi.Size() > 10<<20 {
		os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(f)
}
