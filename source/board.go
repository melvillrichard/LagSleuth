package main

// The board: one row per target with its recent latency, for a wall screen or a quick look. GET /api/board
// returns everything the page needs in one request; results are cached briefly so many viewers cost the same
// as one.

import (
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"
)

// board statuses, worst first
const (
	stDown       = "down"       // no reply for alert_after_s (see alert.go)
	stAlert      = "alert"      // out of normal for alert_after_s, or flapping (alert.go); or board_loss_pct if set
	stRecovering = "recovering" // was Down / Alert within board_sticky_s
	stOK         = "ok"
	stWaiting    = "waiting" // no samples yet
)

type boardStats struct {
	Min  *float64 `json:"min"`
	Avg  *float64 `json:"avg"`
	Max  *float64 `json:"max"`
	P95  *float64 `json:"p95"`
	Loss float64  `json:"loss"` // % of pings in the window that timed out
	Sent int      `json:"sent"`
	Dev  int      `json:"dev"` // deviating pings in the window
}

type boardRow struct {
	targetInfo
	Order     int      `json:"order"`
	Status    string   `json:"status"`
	Reason    string   `json:"reason,omitempty"`
	Since     *float64 `json:"since,omitempty"` // start of the current problem
	LastRTT   *float64 `json:"last_rtt"`
	LastTS    *float64 `json:"last_ts"`
	Baseline  *float64 `json:"baseline"`
	Threshold *float64 `json:"threshold"` // out of normal above this (learned upper + headroom ms, or alert_ms if lower)
	// for the headroom slider: the alert level at 0 ms headroom, and the most it can be (high_ms / alert_ms)
	ThresholdLearned *float64       `json:"threshold_learned"`
	ThresholdCap     *float64       `json:"threshold_cap,omitempty"`
	Normal           *learnedNormal `json:"normal"` // learned from history; null while still learning
	Loss5m           float64        `json:"loss_5m"`
	Stats            boardStats     `json:"stats"`
	// points: [bucket start ts, min, avg, max, pings, timeouts, deviating]; min/avg/max are null when every
	// ping in the bucket timed out
	Points []point `json:"points"`
}

// monitorStatus works out a target's board status from its live monitor.
func monitorStatus(m *Monitor, now, lossPct, stickyS float64) (status, reason string, since *float64, loss5m float64) {
	rules := currentAlertRules()
	m.mu.Lock()
	rec := m.recent
	n := len(rec)
	var tot, lost int
	for _, s := range rec {
		if s.TS >= now-300 {
			tot++
			if s.timeout() {
				lost++
			}
		}
	}
	st, why, from := m.al.state(now, rules)
	lastAlert := m.al.lastAlert
	m.mu.Unlock()
	if tot > 0 {
		loss5m = float64(lost) / float64(tot) * 100
	}

	switch {
	case n == 0:
		return stWaiting, "no replies yet", nil, 0
	case st != "":
		return st, why, fptr(from), loss5m
	case lossPct > 0 && loss5m >= lossPct:
		return stAlert, "packet loss " + strconv.FormatFloat(math.Round(loss5m*10)/10, 'f', -1, 64) + "%", nil, loss5m
	case lastAlert > 0 && now-lastAlert < stickyS:
		return stRecovering, "recovered", fptr(lastAlert), loss5m
	}
	return stOK, "", nil, loss5m
}

func boardBucket(span float64, width int) float64 {
	for _, b := range niceBuckets {
		if span/b <= float64(width) {
			return b
		}
	}
	return niceBuckets[len(niceBuckets)-1]
}

// windowSeries scans one target's history into fixed-size buckets plus window statistics.
func windowSeries(target string, start, end, size float64) ([]point, boardStats) {
	var st boardStats
	nb := int(math.Ceil((end - start) / size))
	first := math.Floor(start/size) * size
	type acc struct {
		min, max, sum float64
		n, ok, to, d  int
	}
	bs := make([]acc, nb+1)
	hist := map[int]int{} // rtt in 0.1 ms -> count, for the percentile
	var sum float64
	var ok int
	Scan(target, start, end, func(s Sample) {
		st.Sent++
		if s.Dev {
			st.Dev++
		}
		i := int((s.TS - first) / size)
		if i < 0 || i >= len(bs) {
			return
		}
		b := &bs[i]
		b.n++
		if s.Dev {
			b.d++
		}
		if s.timeout() {
			b.to++
			return
		}
		if b.ok == 0 || s.RTT < b.min {
			b.min = s.RTT
		}
		if b.ok == 0 || s.RTT > b.max {
			b.max = s.RTT
		}
		b.ok++
		b.sum += s.RTT
		ok++
		sum += s.RTT
		hist[int(math.Round(s.RTT*10))]++
		if st.Min == nil || s.RTT < *st.Min {
			st.Min = fptr(s.RTT)
		}
		if st.Max == nil || s.RTT > *st.Max {
			st.Max = fptr(s.RTT)
		}
	})
	if st.Sent > 0 {
		st.Loss = float64(st.Sent-ok) / float64(st.Sent) * 100
	}
	if ok > 0 {
		st.Avg = fptr(sum / float64(ok))
		keys := make([]int, 0, len(hist))
		for k := range hist {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		need, acc := int(math.Ceil(float64(ok)*0.95)), 0
		for _, k := range keys {
			acc += hist[k]
			if acc >= need {
				st.P95 = fptr(float64(k) / 10)
				break
			}
		}
	}
	pts := make([]point, 0, nb)
	nan := math.NaN()
	for i, b := range bs {
		if b.n == 0 {
			continue
		}
		p := point{first + float64(i)*size, nan, nan, nan, float64(b.n), float64(b.to), float64(b.d)}
		if b.ok > 0 {
			p[1], p[2], p[3] = b.min, b.sum/float64(b.ok), b.max
		}
		pts = append(pts, p)
	}
	return pts, st
}

// point is one graph slot: [start ts, min, avg, max, pings, timeouts, deviating]. NaN = null (every ping in
// the slot timed out). A flat array keeps a board of hundreds of targets to one allocation per row.
type point [7]float64

func (p point) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, 64)
	b = append(b, '[')
	for i, v := range p {
		if i > 0 {
			b = append(b, ',')
		}
		switch {
		case math.IsNaN(v) || math.IsInf(v, 0):
			b = append(b, "null"...)
		case i == 0:
			b = strconv.AppendFloat(b, v, 'f', -1, 64)
		default: // ms to 0.01 is plenty and keeps the reply small
			b = strconv.AppendFloat(b, math.Round(v*100)/100, 'f', -1, 64)
		}
	}
	return append(b, ']'), nil
}

// The board is cached as finished JSON for a couple of seconds, so many viewers cost one build. Only a few
// views are kept (each wall screen / browser asks for one), oldest dropped first.
var (
	boardCacheMu sync.Mutex
	boardCache   = map[string]boardCached{}
)

const boardCacheMax = 6

// clearBoardCache: after a change of alert settings the next board shows it at once
func clearBoardCache() {
	boardCacheMu.Lock()
	clear(boardCache)
	boardCacheMu.Unlock()
}

type boardCached struct {
	at   time.Time
	data []byte
}

func boardAPI(span float64, width int) []byte {
	key := strconv.FormatFloat(span, 'f', 0, 64) + "/" + strconv.Itoa(width)
	boardCacheMu.Lock()
	defer boardCacheMu.Unlock() // also serialises concurrent rebuilds of the same view
	ttl := 2 * time.Second
	if span > 3*3600 {
		ttl = 20 * time.Second
	}
	if c, ok := boardCache[key]; ok && time.Since(c.at) < ttl {
		return c.data
	}
	now := float64(time.Now().UnixNano()) / 1e9
	start := now - span
	size := boardBucket(span, width)
	cfgMu.Lock()
	lossPct, sticky := cfg.BoardLossPct, cfg.BoardStickyS
	cfgMu.Unlock()

	infos := targetInfos()
	rows := make([]boardRow, len(infos))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, ti := range infos {
		wg.Add(1)
		go func(i int, ti targetInfo) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			row := boardRow{targetInfo: ti, Order: i, Status: stWaiting}
			monitorsMu.Lock()
			m := monitors[ti.Target]
			monitorsMu.Unlock()
			if m != nil {
				row.Status, row.Reason, row.Since, row.Loss5m = monitorStatus(m, now, lossPct, sticky)
				m.mu.Lock()
				if n := len(m.recent); n > 0 {
					row.LastRTT, row.LastTS = rttPtr(m.recent[n-1].RTT), fptr(m.recent[n-1].TS)
				}
				row.Baseline, row.Threshold, row.Normal = m.baseline, m.threshold, m.learned
				row.ThresholdLearned = m.rawThreshold
				if m.alertMs > 0 && (row.Threshold == nil || m.alertMs < *row.Threshold) {
					row.Threshold = fptr(m.alertMs)
				}
				if c := math.Min(nz(cfg.HighMs), nz(m.alertMs)); !math.IsInf(c, 1) {
					row.ThresholdCap = fptr(c)
				}
				m.mu.Unlock()
			}
			row.Points, row.Stats = windowSeries(ti.Target, start, now, size)
			rows[i] = row
		}(i, ti)
	}
	wg.Wait()
	out, _ := json.Marshal(map[string]any{"now": now, "start": start, "end": now, "bucket_s": size, "targets": rows,
		"loss_pct": lossPct, "sticky_s": sticky, "version": version})
	boardCache[key] = boardCached{time.Now(), out}
	for k, c := range boardCache {
		if time.Since(c.at) > time.Minute {
			delete(boardCache, k)
		}
	}
	for len(boardCache) > boardCacheMax {
		oldest := ""
		for k, c := range boardCache {
			if oldest == "" || c.at.Before(boardCache[oldest].at) {
				oldest = k
			}
		}
		delete(boardCache, oldest)
	}
	return out
}

func boardRoutes(mux *http.ServeMux) {
	// GET /api/board?span=1800&width=600
	mux.HandleFunc("GET /api/board", func(w http.ResponseWriter, r *http.Request) {
		span, _ := strconv.ParseFloat(r.URL.Query().Get("span"), 64)
		if span < 60 || math.IsNaN(span) {
			span = 1800
		}
		span = math.Min(span, 7*86400)
		width, _ := strconv.Atoi(r.URL.Query().Get("width"))
		width = min(max(width, 60), 1500)
		// round the width so slightly different window sizes share the cache
		width = width / 50 * 50
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-LagSleuth-Time", strconv.FormatFloat(float64(time.Now().UnixMilli())/1000, 'f', 3, 64))
		w.Write(boardAPI(span, width))
	})
}

// nz: a setting where 0 means "off" as +Inf, for taking the lowest of several limits
func nz(v float64) float64 {
	if v <= 0 {
		return math.Inf(1)
	}
	return v
}
