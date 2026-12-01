package main

// When the board turns a target red (and chimes). Built to ignore short blips and catch real or repeating
// problems:
//
//	Down      no reply at all for alert_after_s (30 s)
//	Alert     out of normal continuously for alert_after_s (30 s). "Out of normal" = at least alert_pings (3)
//	          of the last alert_of_last (10) pings were slow or lost, so one good ping in the middle of a bad
//	          spell doesn't restart the clock.
//	          or flapping: more than flap_breaches (5) separate breaches within flap_window_s (600 s), a breach
//	          being a burst of at least breach_min_pings (2) slow or lost pings (a burst ends after 5 normal
//	          pings in a row). One stray slow ping never counts.
//	Recovered was Down or Alert within board_sticky_s (5 min)
//
// The state is updated on every ping (track), and rebuilt from the last 10 minutes of history when LagSleuth
// starts, so a restart doesn't forget a problem that is under way.

import (
	"fmt"
	"math"
)

const burstEndsAfter = 5 // normal pings in a row that end a burst of slow / lost pings

type alertState struct {
	firstTS      float64   // first ping seen (for a target that has never replied)
	lastReply    float64   // last ping that got a reply
	problemSince float64   // start of the current out-of-normal spell, 0 = none
	burstDev     int       // slow / lost pings in the current burst
	burstOK      int       // normal pings since the last slow / lost one
	burstCounted bool      // the current burst has been counted as a breach
	breaches     []float64 // start of each breach within the flap window
	lastAlert    float64   // last moment the target was Down or Alert (for "Recovered")
}

type alertRules struct {
	afterS, flapWindowS float64
	flapBreaches        int
	minPings            int
}

func currentAlertRules() alertRules {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	r := alertRules{cfg.AlertAfterS, cfg.FlapWindowS, cfg.FlapBreaches, cfg.BreachMinPings}
	if r.afterS <= 0 {
		r.afterS = 30
	}
	if r.flapWindowS <= 0 {
		r.flapWindowS = 600
	}
	if r.minPings < 1 {
		r.minPings = 1
	}
	return r
}

// track updates the alert state with the newest sample (already appended to m.recent). Call with m.mu held.
func (m *Monitor) track(s Sample, r alertRules) {
	a := &m.al
	if a.firstTS == 0 {
		a.firstTS = s.TS
	}
	if !s.timeout() {
		a.lastReply = s.TS
	}
	if m.sustained() {
		if a.problemSince == 0 {
			a.problemSince = s.TS
		}
	} else {
		a.problemSince = 0
	}
	if s.Dev {
		a.burstDev++
		a.burstOK = 0
		if a.burstDev >= r.minPings && !a.burstCounted {
			a.breaches = append(a.breaches, s.TS)
			a.burstCounted = true
		}
	} else if a.burstDev > 0 {
		if a.burstOK++; a.burstOK >= burstEndsAfter {
			a.burstDev, a.burstOK, a.burstCounted = 0, 0, false
		}
	}
	a.prune(s.TS, r)
	if st, _, _ := a.state(s.TS, r); st != "" {
		a.lastAlert = s.TS
	}
}

func (a *alertState) prune(now float64, r alertRules) {
	i := 0
	for i < len(a.breaches) && a.breaches[i] < now-r.flapWindowS {
		i++
	}
	if i > 0 {
		a.breaches = append(a.breaches[:0], a.breaches[i:]...)
	}
}

// state says whether the target is Down or Alert right now ("" = neither), why, and since when.
func (a *alertState) state(now float64, r alertRules) (status, reason string, since float64) {
	if a.firstTS == 0 {
		return "", "", 0
	}
	lastOK := a.lastReply
	if lastOK == 0 {
		lastOK = a.firstTS
	}
	if now-lastOK >= r.afterS {
		return stDown, "no reply for " + fmtDur(now-lastOK), lastOK
	}
	if a.problemSince > 0 && now-a.problemSince >= r.afterS {
		return stAlert, "out of normal for " + fmtDur(now-a.problemSince), a.problemSince
	}
	n, first := 0, 0.0
	for _, b := range a.breaches {
		if b >= now-r.flapWindowS {
			if n == 0 {
				first = b
			}
			n++
		}
	}
	if r.flapBreaches > 0 && n > r.flapBreaches {
		return stAlert, fmt.Sprintf("flapping: %d spikes in %s", n, fmtDur(r.flapWindowS)), first
	}
	return "", "", 0
}

func fmtDur(s float64) string {
	switch {
	case s < 90:
		return fmt.Sprintf("%.0f s", math.Max(s, 0))
	case s < 5400:
		return fmt.Sprintf("%.0f min", s/60)
	default:
		return fmt.Sprintf("%.1f h", s/3600)
	}
}

// replayAlerts rebuilds the alert state from the samples loaded at start-up. Call with m.mu held.
func (m *Monitor) replayAlerts() {
	r := currentAlertRules()
	all := m.recent
	m.recent = make([]Sample, 0, len(all))
	m.al = alertState{}
	for _, s := range all {
		m.recent = append(m.recent, s)
		m.track(s, r)
	}
}
