// Package routersession handles cookies and identity headers scoped to a router deployment.
package routersession

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

// State belongs to a single configured origin and deployment. Domain cookies are never sent to another host.
type State []cookieEntry

type cookieEntry struct {
	Name, Value, Domain, Path string
	Expires                   int64 `json:",omitempty"`
	Secure, Quoted, Imported  bool  `json:",omitempty"`
}

var errCookie = errors.New("请填写单行 Cookie 请求头值，例如 session=…；每个名称只能出现一次")

func ImportCookie(raw string) (State, error) {
	if len(raw) > 16384 || strings.IndexFunc(raw, func(r rune) bool { return r < 32 || r >= 127 }) >= 0 {
		return nil, errCookie
	}
	raw = strings.TrimSpace(raw)
	if len(raw) >= 7 && strings.EqualFold(raw[:7], "Cookie:") {
		raw = strings.TrimSpace(raw[7:])
	}
	entries, err := http.ParseCookie(raw)
	if err != nil || len(entries) == 0 || len(entries) > 128 {
		return nil, errCookie
	}
	if !slices.ContainsFunc(entries, func(c *http.Cookie) bool { return c.Value != "" }) {
		return nil, errCookie
	}
	state := State{}
	seen := map[string]bool{}
	for _, c := range entries {
		if seen[c.Name] || c.Valid() != nil {
			return nil, errCookie
		}
		seen[c.Name] = true
		state = append(state, cookieEntry{Name: c.Name, Value: c.Value, Quoted: c.Quoted, Path: "/", Imported: true})
	}
	sort.Slice(state, func(i, j int) bool { return state[i].Name < state[j].Name })
	return state, nil
}

func (s State) Encode() string {
	b, _ := json.Marshal(s)
	return string(b)
}

func pathMatch(path, scope string) bool {
	return path == scope || strings.HasPrefix(path, scope) && (strings.HasSuffix(scope, "/") || len(path) > len(scope) && path[len(scope)] == '/')
}

func InScope(base, target *url.URL) bool {
	return target.Scheme == base.Scheme && target.Host == base.Host && pathMatch(target.Path, strings.TrimSuffix(base.Path, "/"))
}

func (s State) Cookies(base, target *url.URL, now time.Time) []*http.Cookie {
	if !InScope(base, target) {
		return nil
	}
	var matching State
	for _, e := range s {
		if e.Expires != 0 && now.Unix() >= e.Expires || e.Secure && target.Scheme != "https" || !pathMatch(target.Path, e.Path) {
			continue
		}
		matching = append(matching, e)
	}
	sort.SliceStable(matching, func(i, j int) bool { return len(matching[i].Path) > len(matching[j].Path) })
	var out []*http.Cookie
	for _, e := range matching {
		out = append(out, &http.Cookie{Name: e.Name, Value: e.Value, Quoted: e.Quoted})
	}
	return out
}

func cookieDomain(host, raw string) (string, bool) {
	host = strings.ToLower(host)
	if raw == "" {
		return host, true
	}
	domain := strings.ToLower(strings.TrimPrefix(raw, "."))
	if domain == host {
		return host, true
	}
	if net.ParseIP(host) != nil || domain == "" || strings.HasSuffix(domain, ".") || !strings.HasSuffix(host, "."+domain) {
		return "", false
	}
	suffix, _ := publicsuffix.PublicSuffix(domain)
	return domain, domain != suffix
}

// Merge retains creation order for equal paths. The first server-issued scope replaces
// an imported same-name value, whose original attributes were absent from the request header.
func (s *State) Merge(base, target *url.URL, cookies []*http.Cookie, now time.Time) (bool, error) {
	if !InScope(base, target) || len(cookies) == 0 {
		return false, nil
	}
	original := slices.Clone(*s)
	next := slices.DeleteFunc(slices.Clone(*s), func(e cookieEntry) bool { return e.Expires != 0 && e.Expires <= now.Unix() })
	for _, c := range cookies {
		domain, ok := cookieDomain(target.Hostname(), c.Domain)
		if !ok || c.Valid() != nil || c.Secure && target.Scheme != "https" {
			continue
		}
		path := c.Path
		if !strings.HasPrefix(path, "/") {
			path = "/"
			if last := strings.LastIndex(target.Path, "/"); last > 0 {
				path = target.Path[:last]
			}
		}
		if !pathMatch(path, base.Path) && !pathMatch(base.Path, path) {
			continue
		}
		idx := slices.IndexFunc(next, func(e cookieEntry) bool {
			return e.Name == c.Name && e.Path == path && e.Domain == domain
		})
		if idx < 0 && pathMatch(target.Path, path) {
			idx = slices.IndexFunc(next, func(e cookieEntry) bool { return e.Name == c.Name && e.Imported })
		}
		exp := int64(0)
		if c.MaxAge > 0 {
			exp = now.Unix() + min(int64(c.MaxAge), int64(253402300799)-now.Unix())
		} else if !c.Expires.IsZero() {
			exp = c.Expires.Unix()
		}
		if c.MaxAge < 0 || !c.Expires.IsZero() && c.MaxAge == 0 && !c.Expires.After(now) {
			if idx >= 0 {
				next = slices.Delete(next, idx, idx+1)
			}
			continue
		}
		e := cookieEntry{Name: c.Name, Value: c.Value, Path: path, Domain: domain, Expires: exp, Secure: c.Secure, Quoted: c.Quoted}
		if idx >= 0 {
			next[idx] = e
		} else {
			next = append(next, e)
		}
	}
	if len(next) > 256 || len(next.Encode()) > 96<<10 {
		return false, errors.New("会话 Cookie 超过容量限制")
	}
	*s = next
	return !slices.Equal(original, next), nil
}

// CandidateID only considers explicit user-ID cookies applicable to the profile request.
func CandidateID(cookies []*http.Cookie) int64 {
	var id int64
	for _, c := range cookies {
		switch strings.ToLower(c.Name) {
		case "user_id", "userid", "user-id", "uid", "new-api-user":
			n, err := strconv.ParseInt(c.Value, 10, 64)
			if err != nil || n <= 0 || id != 0 && id != n {
				return 0
			}
			id = n
		}
	}
	return id
}
