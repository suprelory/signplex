package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

const (
	loginWindow       = time.Minute
	maxFailuresPerIP  = 5
	maxFailuresGlobal = 60
	maxAdminSessions  = 64
)

type loginFailure struct {
	source netip.Addr
	until  time.Time
}

func peerIP(r *http.Request) netip.Addr {
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return ap.Addr().Unmap().WithZone("")
	}
	addr, _ := netip.ParseAddr(r.RemoteAddr)
	return addr.Unmap().WithZone("")
}

func (a *access) trustedProxy(peer netip.Addr) bool {
	return slices.ContainsFunc(a.trustedProxies, func(prefix netip.Prefix) bool {
		return prefix.Contains(peer)
	})
}

// Only a configured immediate peer may supply a single, rewritten client IP.
// Missing, ambiguous or invalid headers share the peer's budget.
func (a *access) loginSource(r *http.Request) netip.Addr {
	peer := peerIP(r)
	if a.trustedProxy(peer) {
		values := r.Header.Values("X-Forwarded-For")
		if len(values) == 1 {
			if ip, err := netip.ParseAddr(strings.TrimSpace(values[0])); err == nil && ip.Zone() == "" {
				return ip.Unmap()
			}
		}
	}
	return peer
}

// One chronological window bounds all source state, including one-off IPs.
// Called under a.mu. Rejected requests do not extend the window.
func (a *access) loginWait(source netip.Addr, now time.Time) time.Duration {
	a.failures = slices.DeleteFunc(a.failures, func(f loginFailure) bool { return !now.Before(f.until) })
	var wait time.Duration
	if len(a.failures) >= maxFailuresGlobal {
		wait = a.failures[0].until.Sub(now)
	}
	var first time.Time
	count := 0
	for _, f := range a.failures {
		if f.source == source {
			if count == 0 {
				first = f.until
			}
			count++
		}
	}
	if count >= maxFailuresPerIP {
		wait = max(wait, first.Sub(now))
	}
	return wait
}

func (a *access) tryLogin(source netip.Addr, token string) (string, sessionStatus, time.Duration) {
	got := sha256.Sum256([]byte(token))
	want := sha256.Sum256([]byte(a.token))
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.token != "" {
		if wait := a.loginWait(source, now); wait > 0 {
			return "", sessionStatus{}, wait
		}
	}
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		if a.token != "" {
			a.failures = append(a.failures, loginFailure{source, now.Add(loginWindow)})
		}
		return "", sessionStatus{}, 0
	}
	if a.token == "" {
		return "", sessionStatus{Authenticated: true, ServerTime: now.Unix()}, 0
	}

	var oldest string
	for key, session := range a.sessions {
		if !session.valid(now) {
			delete(a.sessions, key)
		} else if oldest == "" || session.renewedAt.Before(a.sessions[oldest].renewedAt) {
			oldest = key
		}
	}
	if len(a.sessions) >= maxAdminSessions {
		delete(a.sessions, oldest)
	}
	id := rand.Text()
	s := adminSession{expiresAt: now.Add(sessionIdleTTL), absoluteExpiresAt: now.Add(sessionAbsoluteTTL), renewedAt: now}
	a.sessions[id] = s
	return id, s.status(now), 0
}
