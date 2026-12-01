package main

// GET /api/diag?target=<host> - why a target's graph is empty: what the live monitor has, what is on disk
// (file sizes, record counts, first/last time, records out of time order or in the future), and any write
// errors. Read-only, plain JSON, meant to be opened in a browser and pasted into a support question.

import (
	"encoding/binary"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type diagFile struct {
	Name        string  `json:"name"`
	Bytes       int64   `json:"bytes"`
	Records     int64   `json:"records"`
	Aligned     bool    `json:"aligned"` // size is a whole number of 13-byte records
	First       string  `json:"first,omitempty"`
	Last        string  `json:"last,omitempty"`
	LastAgeS    float64 `json:"last_age_s,omitempty"`
	OutOfOrder  int     `json:"out_of_order"`   // records older than the one before (clock stepped back)
	Future      int     `json:"future"`         // records later than now (clock was ahead)
	BiggestJump float64 `json:"biggest_back_s"` // largest backwards step, seconds
}

func diagTarget(t string) map[string]any {
	now := float64(time.Now().UnixNano()) / 1e9
	out := map[string]any{"target": t, "server_time": time.Now().Format("2006-01-02 15:04:05 MST"), "dir": targetDir(t)}
	known := false
	for _, x := range targetList() {
		known = known || x == t
	}
	out["configured"] = known

	monitorsMu.Lock()
	m := monitors[t]
	monitorsMu.Unlock()
	if m != nil {
		m.mu.Lock()
		mon := map[string]any{"running": true, "samples_in_memory": len(m.recent)}
		if n := len(m.recent); n > 0 {
			last := m.recent[n-1]
			mon["last_sample"] = fmtTS(last.TS)
			mon["last_sample_age_s"] = math.Round((now-last.TS)*10) / 10
			mon["last_rtt_ms"] = rttPtr(last.RTT)
		}
		mon["learned_normal"] = m.learned
		m.mu.Unlock()
		out["monitor"] = mon
	} else {
		out["monitor"] = map[string]any{"running": false}
	}

	storageErrMu.Lock()
	if e, ok := storageErrs[t]; ok {
		out["last_write_error"] = e
	}
	storageErrMu.Unlock()

	var files []diagFile
	entries, _ := os.ReadDir(targetDir(t))
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".bin") || len(files) >= 3 {
			continue
		}
		files = append(files, readDiagFile(filepath.Join(targetDir(t), e.Name()), now))
	}
	out["files_newest_first"] = files
	return out
}

func readDiagFile(path string, now float64) diagFile {
	d := diagFile{Name: filepath.Base(path)}
	b, err := os.ReadFile(path)
	if err != nil {
		d.First = "cannot read: " + err.Error()
		return d
	}
	d.Bytes, d.Records, d.Aligned = int64(len(b)), int64(len(b)/recSize), len(b)%recSize == 0
	prev, first, last := math.Inf(-1), 0.0, 0.0
	for i := 0; i+recSize <= len(b); i += recSize {
		ts := math.Float64frombits(binary.LittleEndian.Uint64(b[i:]))
		if i == 0 {
			first = ts
		}
		if ts < prev {
			d.OutOfOrder++
			d.BiggestJump = math.Max(d.BiggestJump, math.Round(prev-ts))
		}
		if ts > now+5 {
			d.Future++
		}
		prev, last = ts, ts
	}
	if d.Records > 0 {
		d.First, d.Last = fmtTS(first), fmtTS(last)
		d.LastAgeS = math.Round((now-last)*10) / 10
	}
	return d
}

func diagRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/diag", func(w http.ResponseWriter, r *http.Request) {
		t := strings.TrimSpace(r.URL.Query().Get("target"))
		if t == "" {
			list := []map[string]any{}
			for _, x := range targetList() {
				list = append(list, diagTarget(x))
			}
			writeJSON(w, map[string]any{"memory": memoryStats(), "targets": list})
			return
		}
		writeJSON(w, diagTarget(t))
	})
}

// memoryStats: how much memory LagSleuth is using and on what, for /api/diag and /api/health.
func memoryStats() map[string]any {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	mb := func(b uint64) float64 { return math.Round(float64(b)/(1<<20)*10) / 10 }
	monitorsMu.Lock()
	nmon := len(monitors)
	monitorsMu.Unlock()
	collectorsMu.Lock()
	ncol := len(collectors)
	collectorsMu.Unlock()
	eventsMu.Lock()
	nev := len(events)
	eventsMu.Unlock()
	cfgMu.Lock()
	limit := cfg.MemoryLimitMB
	cfgMu.Unlock()
	return map[string]any{
		"in_use_mb": mb(ms.HeapInuse + ms.StackInuse), "from_windows_mb": mb(ms.Sys - ms.HeapReleased),
		"limit_mb": limit, "goroutines": runtime.NumGoroutine(), "gc_runs": ms.NumGC,
		"targets_pinging": nmon, "server_metric_collectors": ncol, "deviation_events_in_memory": nev,
	}
}
