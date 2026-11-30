package main

import (
	"log"
	"os"
	"path/filepath"
)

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
