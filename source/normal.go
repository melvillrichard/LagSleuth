package main

// Learned normal. Every target gets its own idea of "normal" from its last normal_learn_hours (24 h) of replies:
// the median, the typical range (5th-95th percentile) and an upper limit above which a reply is out of normal:
//
//	upper = max(p95 x normal_spread, median + deviation_min_delta_ms)      (1.5 and 10 ms by default)
//
// so a LAN host at 0.5 ms is out of normal above ~10 ms while an internet host at 15 ms is out above ~25 ms.
// Short stalls (well under 5% of the time) don't move the p95, so they don't teach the target that stalls are
// normal; a lasting change of route does become the new normal after some hours.
// It is re-learned every 10 minutes. Until there is normalMinSamples of history the old rule (median of the
// last few minutes x deviation_factor) is used.

import (
	"math"
	"sort"
	"time"
)

const normalMinSamples = 1800 // 30 minutes at one ping a second

type learnedNormal struct {
	Median  float64 `json:"median"`
	P5      float64 `json:"p5"`
	P95     float64 `json:"p95"`
	Upper   float64 `json:"upper"`
	Samples int     `json:"samples"`
	Hours   float64 `json:"hours"` // how much history it was learned from
}

// learnNormalFrom computes the normal from a 0.1 ms histogram of replies.
func learnNormalFrom(hist map[int]int, n int, hours, spread, minDelta float64) *learnedNormal {
	if n < normalMinSamples {
		return nil
	}
	keys := make([]int, 0, len(hist))
	for k := range hist {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	pct := func(p float64) float64 {
		need, acc := int(math.Ceil(float64(n)*p)), 0
		for _, k := range keys {
			acc += hist[k]
			if acc >= need {
				return float64(k) / 10
			}
		}
		return float64(keys[len(keys)-1]) / 10
	}
	l := &learnedNormal{Median: pct(0.5), P5: pct(0.05), P95: pct(0.95), Samples: n, Hours: hours}
	l.Upper = math.Max(l.P95*spread, l.Median+minDelta)
	return l
}

func learnNormal(target string, now float64) *learnedNormal {
	cfgMu.Lock()
	hours, spread, minDelta := cfg.NormalLearnHours, cfg.NormalSpread, cfg.DeviationMinDeltaMs
	cfgMu.Unlock()
	if hours <= 0 {
		return nil
	}
	if spread < 1 {
		spread = 1
	}
	hist := map[int]int{}
	n := 0
	first := 0.0
	Scan(target, now-hours*3600, now, func(s Sample) {
		if s.timeout() {
			return
		}
		if n == 0 {
			first = s.TS
		}
		hist[int(math.Round(s.RTT*10))]++
		n++
	})
	return learnNormalFrom(hist, n, math.Round((now-first)/360)/10, spread, minDelta)
}

// learnSem: at start-up every target learns at once; two at a time keeps that from reading all histories together.
var learnSem = make(chan struct{}, 2)

func (m *Monitor) learn() {
	learnSem <- struct{}{}
	defer func() { <-learnSem }()
	l := learnNormal(m.target, float64(time.Now().Unix()))
	m.mu.Lock()
	m.learned = l
	m.updateBaseline()
	m.mu.Unlock()
}

func normalLearner() {
	for {
		monitorsMu.Lock()
		ms := make([]*Monitor, 0, len(monitors))
		for _, m := range monitors {
			ms = append(ms, m)
		}
		monitorsMu.Unlock()
		// spread the 24 h re-reads over the 10 minutes instead of all at once (many targets = one big spike)
		gap := 10 * time.Minute
		if len(ms) > 0 {
			gap /= time.Duration(len(ms))
		}
		if len(ms) == 0 {
			time.Sleep(gap)
		}
		for _, m := range ms {
			time.Sleep(gap)
			m.learn()
		}
	}
}

// sustained: enough of the last pings were out of normal (or lost) that the board shows the target in alert.
// Call with m.mu held.
func (m *Monitor) sustained() bool {
	need, of := alertRule()
	n, dev := len(m.recent), 0
	for i := n - 1; i >= 0 && i >= n-of; i-- {
		if m.recent[i].Dev {
			dev++
		}
	}
	return dev >= need
}

func alertRule() (need, of int) {
	need, of = cfg.AlertPings, cfg.AlertOfLast
	if need < 1 {
		need = 1
	}
	if of < need {
		of = need
	}
	return need, of
}

// lastSustained finds the last time in rec when the alert rule was met (0 if never), so a restart doesn't
// forget that a target was in alert a minute ago.
func lastSustained(rec []Sample) float64 {
	need, of := alertRule()
	dev, last := 0, 0.0
	for i, s := range rec {
		if s.Dev {
			dev++
		}
		if i >= of && rec[i-of].Dev {
			dev--
		}
		if dev >= need {
			last = s.TS
		}
	}
	return last
}
