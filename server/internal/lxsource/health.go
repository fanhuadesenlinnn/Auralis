package lxsource

import (
	"sync"
	"time"
)

const (
	healthCircuitThreshold = 5
	healthCircuitCooldown  = 2 * time.Minute
)

type routeHealth struct {
	successes   int
	failures    int
	consecFails int
	ewmaMs      float64
	cooldownTil time.Time
}

// healthTracker maintains lightweight adaptive routing statistics per
// (scriptID, platform, quality) so fast, reliable lossless routes are tried
// first and repeatedly failing/timed-out routes cool down briefly.
type healthTracker struct {
	mu     sync.RWMutex
	routes map[string]*routeHealth
}

func newHealthTracker() *healthTracker {
	return &healthTracker{routes: make(map[string]*routeHealth)}
}

func routeKey(scriptID, platform, quality string) string {
	return scriptID + "|" + platform + "|" + quality
}

func (h *healthTracker) record(scriptID, platform, quality string, ok bool, dur time.Duration) {
	if h == nil {
		return
	}
	k := routeKey(scriptID, platform, quality)
	ms := float64(dur.Milliseconds())
	if ms < 1 {
		ms = 1
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rh, exists := h.routes[k]
	if !exists {
		rh = &routeHealth{}
		h.routes[k] = rh
	}
	if ok {
		rh.successes++
		rh.consecFails = 0
		rh.cooldownTil = time.Time{}
		if rh.ewmaMs == 0 {
			rh.ewmaMs = ms
		} else {
			rh.ewmaMs = rh.ewmaMs*0.7 + ms*0.3
		}
	} else {
		rh.failures++
		rh.consecFails++
		if rh.consecFails >= healthCircuitThreshold {
			rh.cooldownTil = time.Now().Add(healthCircuitCooldown)
		}
	}
}

func (h *healthTracker) isCoolingDown(scriptID, platform, quality string) bool {
	if h == nil {
		return false
	}
	k := routeKey(scriptID, platform, quality)
	h.mu.RLock()
	rh, ok := h.routes[k]
	if !ok {
		h.mu.RUnlock()
		return false
	}
	til := rh.cooldownTil
	h.mu.RUnlock()
	return !til.IsZero() && time.Now().Before(til)
}

// score returns a higher value for healthier, faster routes.
func (h *healthTracker) score(scriptID, platform, quality string) float64 {
	if h == nil {
		return 0.5
	}
	k := routeKey(scriptID, platform, quality)
	h.mu.RLock()
	rh, ok := h.routes[k]
	if !ok {
		h.mu.RUnlock()
		return 0.55 // neutral prior for untested routes
	}
	succ := rh.successes
	fail := rh.failures
	ewma := rh.ewmaMs
	consec := rh.consecFails
	h.mu.RUnlock()

	total := succ + fail
	rate := 0.55
	if total > 0 {
		// Laplace-smoothed success rate
		rate = float64(succ+1) / float64(total+2)
	}
	latencyBonus := 0.0
	if ewma > 0 {
		// Prefer sub-1500ms routes
		latencyBonus = 0.15 / (1.0 + ewma/1500.0)
	}
	penalty := float64(consec) * 0.08
	return rate + latencyBonus - penalty
}
