package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie      = "signplex_session"
	sessionIdleTTL     = 12 * time.Hour
	sessionAbsoluteTTL = 7 * 24 * time.Hour
	sessionRenewEvery  = time.Minute
)

type adminSession struct {
	expiresAt         time.Time
	absoluteExpiresAt time.Time
	renewedAt         time.Time
}

func (s adminSession) valid(now time.Time) bool {
	return now.Before(s.expiresAt) && now.Before(s.absoluteExpiresAt)
}

type sessionStatus struct {
	Authenticated     bool  `json:"authenticated"`
	Protected         bool  `json:"protected"`
	ServerTime        int64 `json:"server_time"`
	ExpiresAt         int64 `json:"expires_at,omitempty"`
	AbsoluteExpiresAt int64 `json:"absolute_expires_at,omitempty"`
	RenewAfterSeconds int64 `json:"renew_after_seconds"`
}

func (s adminSession) status(now time.Time) sessionStatus {
	wait := max(0, s.renewedAt.Add(sessionRenewEvery).Sub(now))
	return sessionStatus{
		Authenticated: true, Protected: true, ServerTime: now.Unix(),
		ExpiresAt: s.expiresAt.Unix(), AbsoluteExpiresAt: s.absoluteExpiresAt.Unix(),
		RenewAfterSeconds: int64((wait + time.Second - 1) / time.Second),
	}
}

type access struct {
	token    string
	mu       sync.Mutex
	sessions map[string]adminSession
	now      func() time.Time
}

func newAccess(token string) *access {
	return &access{token: token, sessions: make(map[string]adminSession), now: time.Now}
}

func loopback(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.EqualFold(host, "localhost") || net.ParseIP(strings.Trim(host, "[]")).IsLoopback()
}

func (a *access) guardHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.token == "" && (!loopback(r.Host) || !loopback(r.RemoteAddr) || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Forwarded-Host") != "") {
			fail(w, http.StatusForbidden, "远程访问需要配置管理令牌")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *access) authenticated(r *http.Request) bool {
	return a.inspect(r, false).Authenticated
}

// Validation and renewal share the logout lock. An expired/deleted session can
// never be recreated by a delayed activity request. Ordinary requests only read.
func (a *access) inspect(r *http.Request, renew bool) sessionStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	status := sessionStatus{Protected: a.token != "", ServerTime: now.Unix()}
	if a.token == "" {
		status.Authenticated = true
		return status
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return status
	}
	s, ok := a.sessions[c.Value]
	if !ok || !s.valid(now) {
		delete(a.sessions, c.Value)
		return status
	}
	if renew && !now.Before(s.renewedAt.Add(sessionRenewEvery)) {
		s.renewedAt = now
		s.expiresAt = now.Add(sessionIdleTTL)
		if s.absoluteExpiresAt.Before(s.expiresAt) {
			s.expiresAt = s.absoluteExpiresAt
		}
		a.sessions[c.Value] = s
	}
	return s.status(now)
}

func (a *access) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.authenticated(r) {
			fail(w, http.StatusUnauthorized, "请登录管理面板")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *access) session(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, a.inspect(r, false))
}

func (a *access) activity(w http.ResponseWriter, r *http.Request) {
	status := a.inspect(r, true)
	if !status.Authenticated {
		fail(w, http.StatusUnauthorized, "请登录管理面板")
		return
	}
	// Only login/logout write cookies, so late renewal responses cannot overwrite
	// a newer login's cookie or restore a cookie that logout has cleared.
	jsonResponse(w, http.StatusOK, status)
}

func (a *access) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &body) {
		return
	}
	got, want := sha256.Sum256([]byte(body.Token)), sha256.Sum256([]byte(a.token))
	if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		fail(w, http.StatusUnauthorized, "管理令牌不正确")
		return
	}
	status := sessionStatus{Authenticated: true, Protected: a.token != "", ServerTime: a.now().Unix()}
	if a.token != "" {
		id := rand.Text()
		a.mu.Lock()
		now := a.now()
		s := adminSession{expiresAt: now.Add(sessionIdleTTL), absoluteExpiresAt: now.Add(sessionAbsoluteTTL), renewedAt: now}
		for key, session := range a.sessions {
			if !session.valid(now) {
				delete(a.sessions, key)
			}
		}
		a.sessions[id] = s
		a.mu.Unlock()
		status = s.status(now)
		setSession(w, r, id, int(sessionAbsoluteTTL.Seconds()), s.absoluteExpiresAt)
	}
	jsonResponse(w, http.StatusOK, status)
}

func setSession(w http.ResponseWriter, r *http.Request, value string, age int, expires time.Time) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/api/v1", MaxAge: age, Expires: expires, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https://")})
}

func (a *access) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	setSession(w, r, "", -1, time.Unix(1, 0))
	w.WriteHeader(http.StatusNoContent)
}
