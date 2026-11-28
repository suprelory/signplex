package routersession

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestCookieImportAndPersistedScope(t *testing.T) {
	for _, invalid := range []string{"", "opaque", "Set-Cookie: session=a", "session=a; session=b", "session=a\nX-Test: 1", "a=x\x00y", "a=b\t", "Cookie: " + strings.Repeat("z", 16384)} {
		if _, err := ImportCookie(invalid); err == nil {
			t.Errorf("accepted malformed cookie of length %d", len(invalid))
		}
	}
	state, err := ImportCookie(" Cookie: session=a==; user_id=42 ")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	parse := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	base := parse("https://router.example.com:8443/panel")
	target := parse(base.String() + "/api/user/self")
	cookies := func(raw string) string {
		req := http.Request{Header: http.Header{}}
		for _, c := range state.Cookies(base, parse(raw), now) {
			req.AddCookie(c)
		}
		return req.Header.Get("Cookie")
	}
	if cookies(target.String()) != "session=a==; user_id=42" || CandidateID(state.Cookies(base, target, now)) != 42 {
		t.Fatal("header was not preserved")
	}
	for _, other := range []string{"https://router.example.com/panel/a", "http://router.example.com:8443/panel/a", "https://other.example.com:8443/panel/a", "https://router.example.com:8443/panel2/a"} {
		if cookies(other) != "" {
			t.Fatal("cookie outside deployment")
		}
	}
	merge := func(headers ...string) {
		r := http.Response{Header: http.Header{"Set-Cookie": headers}}
		if _, err := state.Merge(base, target, r.Cookies(), now); err != nil {
			t.Fatal(err)
		}
	}
	merge("session=b==; Secure; Max-Age=60", "foreign=x; Domain=other.example.com; Path=/", "suffix=x; Domain=com; Path=/", "wide=ok; Domain=example.com; Path=/")
	var saved State
	if err := json.Unmarshal([]byte(state.Encode()), &saved); err != nil {
		t.Fatal(err)
	}
	state = saved
	if got := cookies(target.String()); !strings.HasPrefix(got, "session=b==;") || strings.Contains(got, "a==") || strings.Contains(got, "=x") {
		t.Fatal("invalid rotation or domain acceptance")
	}
	if got := cookies(base.String() + "/other"); strings.Contains(got, "session=") || !strings.Contains(got, "wide=ok") {
		t.Fatal("default path widened on restart")
	}
	merge("session=gone; Path=/panel/api/user; Max-Age=0")
	now = now.Add(2 * time.Hour)
	if strings.Contains(cookies(target.String()), "session=") {
		t.Fatal("deleted cookie resurrected")
	}
	merge("short=1; Path=/; Max-Age=1")
	now = now.Add(2 * time.Second)
	if strings.Contains(cookies(target.String()), "short=") {
		t.Fatal("expired cookie sent")
	}
}
