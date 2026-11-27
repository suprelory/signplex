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

const sessionCookie = "signplex_session"

type access struct {
	token    string
	mu       sync.Mutex
	sessions map[string]time.Time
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
	if a.token == "" {
		return true
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Now().Before(a.sessions[c.Value])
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
	jsonResponse(w, http.StatusOK, map[string]bool{"authenticated": a.authenticated(r), "protected": a.token != ""})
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
	if a.token != "" {
		id := rand.Text()
		now := time.Now()
		expires := now.Add(12 * time.Hour)
		a.mu.Lock()
		for key, expiry := range a.sessions {
			if !now.Before(expiry) {
				delete(a.sessions, key)
			}
		}
		a.sessions[id] = expires
		a.mu.Unlock()
		setSession(w, r, id, int((12 * time.Hour).Seconds()))
	}
	jsonResponse(w, http.StatusOK, map[string]bool{"authenticated": true, "protected": a.token != ""})
}

func setSession(w http.ResponseWriter, r *http.Request, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: value, Path: "/api/v1", MaxAge: age, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || strings.HasPrefix(r.Header.Get("Origin"), "https://")})
}

func (a *access) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	setSession(w, r, "", -1)
	w.WriteHeader(http.StatusNoContent)
}
