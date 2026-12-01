package main

// Keeping LagSleuth small and tidy when it runs for months with many targets:
// - memory: a soft memory limit (memory_limit_mb, default 300) and a tighter garbage collector, unused memory
//   handed back to Windows, and the deviation list capped. Ping history itself is never held in memory:
//   it goes straight to the data folder, and only the last 10 minutes per target are kept in RAM.
// - disk: everything older than retention_days (90 = 3 months) is deleted - ping history, deviation and
//   incident lists, event logs collected for incidents, monitor stalls, the audit log - and the service log
//   rotates at 10 MB. Server metrics / processes keep metrics_retention_days (7) at most.

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const maxEventsInMemory = 50000 // newest deviation events kept; older ones still count in the saved history until retention

func applyMemoryLimit() {
	cfgMu.Lock()
	mb := cfg.MemoryLimitMB
	cfgMu.Unlock()
	if mb <= 0 {
		return
	}
	debug.SetMemoryLimit(int64(mb) << 20)
	debug.SetGCPercent(50) // collect a little more often: steadier, smaller footprint for a long-running service
}

func retentionDays() int {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	if cfg.RetentionDays <= 0 {
		return 90
	}
	return cfg.RetentionDays
}

// tidyLoop runs hourly: retention for the lists LagSleuth keeps (events, incident logs, stalls, audit log),
// removes folders of deleted targets once empty, and returns free memory to Windows.
func tidyLoop() {
	for {
		days := retentionDays()
		cut := float64(time.Now().AddDate(0, 0, -days).Unix())

		eventsMu.Lock()
		if over := len(events) - maxEventsInMemory; over > 0 {
			events = append(events[:0:0], events[over:]...)
			eventsDirty = true
		}
		eventsMu.Unlock()

		logStoreMu.Lock()
		logStoreDirty = true // saveLogs drops incidents older than retention
		logStoreMu.Unlock()
		saveLogs()
		stallsMu.Lock()
		stallsDirty = true
		stallsMu.Unlock()
		saveStalls()

		trimAuditLog(cut)
		removeEmptyTargetDirs()
		debug.FreeOSMemory()
		time.Sleep(time.Hour)
	}
}

// trimAuditLog drops audit.log lines older than the cut-off (lines start "2006-01-02 15:04:05").
func trimAuditLog(cut float64) {
	p := filepath.Join(dataDir, "data", "audit.log")
	b, err := os.ReadFile(p)
	if err != nil || len(b) == 0 {
		return
	}
	var keep bytes.Buffer
	dropped := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if len(line) >= 19 {
			if t, err := time.ParseInLocation("2006-01-02 15:04:05", line[:19], time.Local); err == nil && float64(t.Unix()) < cut {
				dropped = true
				continue
			}
		}
		keep.WriteString(strings.TrimRight(line, "\r") + "\r\n")
	}
	if dropped {
		tmp := p + ".tmp"
		if os.WriteFile(tmp, keep.Bytes(), 0o644) == nil {
			os.Rename(tmp, p)
		}
	}
}

// removeEmptyTargetDirs deletes data\<target> folders that are empty and not a current target.
func removeEmptyTargetDirs() {
	current := map[string]bool{}
	for _, t := range targetList() {
		current[safeName(t)] = true
	}
	for _, root := range []string{"data", "metrics", "processes"} {
		dirs, _ := os.ReadDir(filepath.Join(dataDir, root))
		for _, d := range dirs {
			if !d.IsDir() || current[d.Name()] || d.Name() == "_local" {
				continue
			}
			p := filepath.Join(dataDir, root, d.Name())
			if files, err := os.ReadDir(p); err == nil && len(files) == 0 {
				os.Remove(p)
			}
		}
	}
}

// rotatingLog is the service log: lagsleuth.log, moved to lagsleuth.log.1 when it passes 10 MB, so the two
// files never take more than ~20 MB.
type rotatingLog struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
}

const logRotateBytes = 10 << 20

func newRotatingLog(path string) (*rotatingLog, error) {
	l := &rotatingLog{path: path}
	return l, l.open()
}

func (l *rotatingLog) open() error {
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	l.f = f
	if fi, err := f.Stat(); err == nil {
		l.size = fi.Size()
	}
	return nil
}

func (l *rotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size+int64(len(p)) > logRotateBytes && l.f != nil {
		l.f.Close()
		os.Remove(l.path + ".1")
		os.Rename(l.path, l.path+".1")
		if err := l.open(); err != nil {
			return 0, err
		}
		l.size = 0
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}
