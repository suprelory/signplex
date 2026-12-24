package verification

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func solverServer(t *testing.T, handler http.HandlerFunc) Platform {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	// A trailing slash in the saved address must not double the separator.
	return Platform{Provider: CloudflareSolver, BaseURL: s.URL + "/solver/", Key: "solver-secret"}
}

func TestParseBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"http://cloudflare-solver:3000":    "http://cloudflare-solver:3000",
		" https://Solver.Example/api/ ":    "https://Solver.Example/api",
		"HTTP://localhost:3000///":         "http://localhost:3000",
		"http://127.0.0.1:3000/a/solver/":  "http://127.0.0.1:3000/a/solver",
		"http://[::1]:3000":                "http://[::1]:3000",
		"https://solver.example/a%20b/":    "https://solver.example/a%20b",
		"http://192.168.1.20:3000/solver/": "http://192.168.1.20:3000/solver",
	} {
		if got, ok := ParseBaseURL(raw); !ok || got != want {
			t.Errorf("ParseBaseURL(%q) = %q, %t; want %q", raw, got, ok, want)
		}
	}
	for _, raw := range []string{
		"", "   ", "ftp://solver.example", "cloudflare-solver:3000", "//solver.example", "solver.example",
		"http://user:pass@solver.example", "http://@solver.example", "http://solver.example/?a=1", "http://solver.example?",
		"http://solver.example/#top", "http://solver.example#", "http:///solver", "http://:3000", "http://solver.example/a b",
		"http://solver.example:port", "javascript:alert(1)", "http://solver.example/\x00", "http://solver.example/" + strings.Repeat("a", 2048),
	} {
		if got, ok := ParseBaseURL(raw); ok {
			t.Errorf("ParseBaseURL(%q) accepted %q", raw, got)
		}
	}
}

func TestCloudflareSolverTaskProtocol(t *testing.T) {
	var calls atomic.Int32
	p := solverServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer solver-secret" || r.UserAgent() != "configured-UA" ||
			r.Header.Get("Cookie") != "" || strings.Contains(r.URL.RawQuery, "solver-secret") {
			t.Error("wrong Cloudflare Solver request contract")
		}
		q := r.URL.Query()
		switch n {
		case 1:
			if r.URL.Path != "/solver/turnstile" || q.Get("url") != "https://site.example/prefix/" || q.Get("sitekey") != "0x4-test" ||
				q.Get("action") != "checkin" || q.Get("cdata") != "data" || q.Get("timeout") != "90" || q.Has("proxy") || len(q) != 5 {
				t.Error("wrong task", r.URL)
			}
			fmt.Fprint(w, `{"errorId":0,"taskId":"18ee9164f540b6a4"}`)
		case 2:
			if r.URL.Path != "/solver/result" || q.Get("id") != "18ee9164f540b6a4" {
				t.Error("wrong poll", r.URL)
			}
			fmt.Fprint(w, `{"errorId":0,"status":"processing"}`)
		default:
			fmt.Fprint(w, `{"errorId":0,"status":"ready","solution":{"token":"solved-token"},"elapsed_time":4.23}`)
		}
	})
	checks := 0
	c := TaskClient{UserAgent: taskUA, PollInterval: time.Millisecond}
	token, o := c.Solve(t.Context(), p, Challenge{PageURL: "https://site.example/prefix/", SiteKey: "0x4-test", Action: "checkin", CData: "data"},
		func(context.Context) error { checks++; return nil })
	if o.Code != "ok" || o.Phase != "poll" || o.HTTP != 200 || token.Value != "solved-token" || token.UserAgent != "" || calls.Load() != 3 || checks != 3 {
		t.Fatal(o, token, calls.Load(), checks)
	}
}

func TestCloudflareSolverFailures(t *testing.T) {
	for _, tc := range []struct {
		name, want, phase string
		status            int
		poll              bool
		respond           func(http.ResponseWriter)
	}{
		{"unauthorized", "key_invalid", "create", 401, false, func(w http.ResponseWriter) {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"errorId":1,"errorCode":"ERROR_KEY_DOES_NOT_EXIST","errorDescription":"solver-secret"}`)
		}},
		{"invalid json", "invalid_response", "create", 200, false, func(w http.ResponseWriter) { fmt.Fprint(w, `{"errorId":0,"taskId":`) }},
		{"html", "invalid_response", "create", 200, false, func(w http.ResponseWriter) { fmt.Fprint(w, `<html>solver-secret</html>`) }},
		{"oversized", "invalid_response", "poll", 200, true, func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"errorId":0,"status":"processing"}`+strings.Repeat(" ", 64<<10))
		}},
		{"missing error marker", "invalid_response", "poll", 200, true, func(w http.ResponseWriter) { fmt.Fprint(w, `{"status":"processing"}`) }},
		{"empty token", "invalid_response", "poll", 200, true, func(w http.ResponseWriter) { fmt.Fprint(w, `{"errorId":0,"status":"ready","solution":{}}`) }},
		{"redirect", "redirect", "create", 302, false, func(w http.ResponseWriter) {
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(302)
		}},
		{"unknown path", "endpoint_not_found", "create", 404, false, func(w http.ResponseWriter) {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"errorId":1,"errorCode":"ERROR_WRONG_PAGEURL","errorDescription":"Not Found"}`)
		}},
		{"gateway", "platform_unavailable", "poll", 502, true, func(w http.ResponseWriter) {
			w.WriteHeader(502)
			fmt.Fprint(w, `<html>Bad Gateway</html>`)
		}},
		{"unsolvable", "unsolvable", "poll", 200, true, func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"errorId":1,"errorCode":"ERROR_CAPTCHA_UNSOLVABLE","errorDescription":"private browser error"}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls, redirected atomic.Int32
			p := solverServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/elsewhere" {
					redirected.Add(1)
					return
				}
				if calls.Add(1) == 1 && tc.poll {
					fmt.Fprint(w, `{"errorId":0,"taskId":"private-task-id"}`)
					return
				}
				tc.respond(w)
			})
			c := TaskClient{UserAgent: taskUA, PollInterval: time.Millisecond}
			token, o := c.Solve(t.Context(), p, Challenge{PageURL: "https://site.example/", SiteKey: "0x4-test"}, nil)
			wantCalls := int32(1)
			if tc.poll {
				wantCalls++
			}
			if token.Value != "" || o.Code != tc.want || o.HTTP != tc.status || o.Phase != tc.phase || calls.Load() != wantCalls || redirected.Load() != 0 ||
				strings.Contains(fmt.Sprint(o), "secret") || strings.Contains(fmt.Sprint(o), "private") {
				t.Fatal(o, calls.Load(), redirected.Load())
			}
		})
	}
}

func TestCloudflareSolverTimeoutFenceAndAddress(t *testing.T) {
	// Each scenario needs its own server: a poll abandoned by the timed-out
	// Solve can still reach the handler after Solve has returned.
	solver := func(calls *atomic.Int32) Platform {
		return solverServer(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				fmt.Fprint(w, `{"errorId":0,"taskId":"task-id"}`)
				return
			}
			fmt.Fprint(w, `{"errorId":0,"status":"processing"}`)
		})
	}
	c := TaskClient{UserAgent: taskUA, PollInterval: time.Millisecond, Timeout: 30 * time.Millisecond}
	challenge := Challenge{PageURL: "https://site.example/", SiteKey: "0x4-test"}
	var timed atomic.Int32
	if _, o := c.Solve(t.Context(), solver(&timed), challenge, nil); o.Code != "timeout" || o.Phase != "poll" {
		t.Fatal("waited past the task budget", o)
	}
	var fenced atomic.Int32
	_, o := c.Solve(t.Context(), solver(&fenced), challenge, func(context.Context) error {
		if fenced.Load() > 0 {
			return errors.New("changed")
		}
		return nil
	})
	if o.Code != "config_changed" || fenced.Load() != 1 {
		t.Fatal("polled after a configuration change", o, fenced.Load())
	}
	// The validate phase ends before the first request is built.
	for _, address := range []string{"", "ftp://solver.example", "http://user:pass@solver.example"} {
		p := Platform{Provider: CloudflareSolver, BaseURL: address, Key: "solver-secret"}
		if _, o := c.Solve(t.Context(), p, challenge, nil); o.Code != "invalid_url" || o.Phase != "validate" {
			t.Fatal("used an invalid address", address, o)
		}
	}
}

func TestCloudflareSolverConnectionCheck(t *testing.T) {
	for _, tc := range []struct {
		name, want, phase string
		status            int
		health, result    func(http.ResponseWriter)
	}{
		{"accepted", "ok", "auth", 200, nil, nil},
		{"key rejected", "key_invalid", "auth", 401, nil, func(w http.ResponseWriter) {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"errorId":1,"errorCode":"ERROR_KEY_DOES_NOT_EXIST","errorDescription":"Unauthorized"}`)
		}},
		{"existing task", "invalid_response", "auth", 200, nil, func(w http.ResponseWriter) { fmt.Fprint(w, `{"errorId":0,"status":"processing"}`) }},
		{"other error", "business_error", "auth", 200, nil, func(w http.ResponseWriter) {
			fmt.Fprint(w, `{"errorId":1,"errorCode":"ERROR_PRIVATE","errorDescription":"private"}`)
		}},
		{"unhealthy", "invalid_response", "health", 200, func(w http.ResponseWriter) { fmt.Fprint(w, `{"status":"starting"}`) }, nil},
		{"not a solver", "invalid_response", "health", 200, func(w http.ResponseWriter) { fmt.Fprint(w, `<html>private</html>`) }, nil},
		{"wrong prefix", "endpoint_not_found", "health", 404, func(w http.ResponseWriter) { w.WriteHeader(404) }, nil},
		{"redirect", "redirect", "health", 301, func(w http.ResponseWriter) {
			w.Header().Set("Location", "https://elsewhere.invalid/health")
			w.WriteHeader(301)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var results atomic.Int32
			p := solverServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/solver/health":
					if r.Header.Get("Authorization") != "" {
						t.Error("sent the key to the public health endpoint")
					}
					if tc.health != nil {
						tc.health(w)
						return
					}
					fmt.Fprint(w, `{"status":"ok","dyno":"local","capacity":8,"available":8,"active":0}`)
				case "/solver/result":
					results.Add(1)
					if id := r.URL.Query().Get("id"); r.Header.Get("Authorization") != "Bearer solver-secret" || !strings.HasPrefix(id, "signplex-probe-") || len(id) < 30 {
						t.Error("wrong key probe", r.URL)
					}
					if tc.result != nil {
						tc.result(w)
						return
					}
					fmt.Fprint(w, `{"errorId":1,"errorCode":"ERROR_WRONG_CAPTCHA_ID","errorDescription":"task not found, not yours, or expired"}`)
				default:
					t.Error("connection check reached", r.URL.Path)
				}
			})
			o := TaskClient{UserAgent: taskUA}.CheckConnection(t.Context(), p)
			wantResults := int32(1)
			if tc.phase == "health" {
				wantResults = 0
			}
			if o.Code != tc.want || o.Phase != tc.phase || o.HTTP != tc.status || results.Load() != wantResults || strings.Contains(fmt.Sprint(o), "private") {
				t.Fatal(o, results.Load())
			}
		})
	}
	s := httptest.NewServer(http.NotFoundHandler())
	s.Close()
	p := Platform{Provider: CloudflareSolver, BaseURL: s.URL, Key: "solver-secret"}
	if o := (TaskClient{UserAgent: taskUA}).CheckConnection(t.Context(), p); o.Code != "network" || o.Phase != "health" || o.NetworkCause == "" {
		t.Fatal("unreachable address", o)
	}
	for _, p := range []Platform{{Provider: PigeonW, Key: "key"}, {Provider: CloudflareSolver, BaseURL: "solver:3000", Key: "key"}} {
		if o := (TaskClient{UserAgent: taskUA}).CheckConnection(t.Context(), p); o.Phase != "validate" || o.Code == "ok" {
			t.Fatal("checked an unsupported configuration", o)
		}
	}
}
