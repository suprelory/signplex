package agentrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"signplex/internal/outbound"
)

func TestLogNeedsPositiveDatedEvidenceForThisAccount(t *testing.T) {
	tests := []struct {
		content            string
		kind, stamp, owner any
		match              bool
	}{
		{"每日签到成功，增加额度", json.Number("4"), "128", "9", true},
		{"Daily Check-In SUCCESS", "4", json.Number("128"), nil, true},
		{"Daily checkin successful", "4", "128", nil, true},
		{"未签到成功", "4", "128", nil, false},
		{"不是每日签到成功记录", "4", "128", nil, false},
		{"daily check-in success: false", "4", "128", nil, false},
		{"daily check-in success failed", "4", "128", nil, false},
		{"充值成功", "4", "128", nil, false},
		{"签到成功", "5", "128", nil, false},
		{"签到成功", "4.0", "128", nil, false},
		{"签到成功", "4", "128", "10", false},
		{"签到成功", "4", "128", "9.0", false},
		{"签到成功", "4", "128.0", nil, false},
		{"签到成功", "4", "128000", nil, false},
		{"签到成功", "4", "99", nil, false},
		{"签到成功", "4", "201", nil, false},
	}
	for _, tc := range tests {
		row := map[string]any{"content": tc.content, "type": tc.kind, "created_at": tc.stamp}
		if tc.owner != nil {
			row["user_id"] = tc.owner
		}
		if _, ok := matchLog(row, 9, 100, 200); ok != tc.match {
			t.Errorf("match=%v for %+v", ok, tc)
		}
	}
}

func TestLogRewardUSD(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    string
	}{
		{"每日签到成功，增加额度 ＄25.000000 额度。", "25.000000"},
		{"每日签到成功，增加额度 $0.000001 额度。", "0.000001"},
		{"每日签到成功，增加额度＄25额度。", "25"},
		{"每日签到成功，增加额度\u3000＄\u00a025.000000\u3000额度。", "25.000000"},
		{"每日签到成功，增加额度 $0.000000 额度。", "0.000000"},
		{"每日签到成功，增加额度 $9007199254740993.000001 额度。", "9007199254740993.000001"},
		{"每日签到成功，余额 $100，增加额度 ＄25.000000 额度。", "25.000000"},
		{"每日签到成功，增加额度", ""},
		{"每日签到成功，余额 $25.000000", ""},
		{"每日签到成功，增加额度 25.000000 额度。", ""},
		{"每日签到成功，增加额度 ￥25.000000 额度。", ""},
		{"每日签到成功，增加额度 $-25.000000 额度。", ""},
		{"每日签到成功，增加额度 $25.0.1 额度。", ""},
		{"每日签到成功，增加额度 $25e3 额度。", ""},
		{"每日签到成功，增加额度 $1,250.000000 额度。", ""},
		{"每日签到成功，增加额度 $25 额度，增加额度 $50 额度。", ""},
		{"每日签到成功，增加额度 $" + strings.Repeat("1", 129) + " 额度。", ""},
	} {
		t.Run(tc.content, func(t *testing.T) {
			got := rewardUSD(tc.content)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("rewardUSD(%q) = %q, want nil", tc.content, *got)
				}
				return
			}
			if got == nil || *got != tc.want {
				t.Fatalf("rewardUSD(%q) = %v, want %q", tc.content, got, tc.want)
			}
		})
	}
}

func TestLogRewardBelongsToDatedAccountEvidence(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, content, want string
		found               bool
	}{
		{"reward", "每日签到成功，增加额度 ＄25.000000 额度。", "25.000000", true},
		{"missing reward", "每日签到成功", "", true},
		{"invalid reward", "每日签到成功，增加额度 ＄25.0.1 额度。", "", true},
		{"negative evidence", "未签到成功，增加额度 ＄25.000000 额度。", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := func(kind, owner, at int64, content string) map[string]any {
				return map[string]any{"type": kind, "user_id": owner, "created_at": at, "content": content}
			}
			var items []any
			if tc.found {
				// A later matching row must not supply the reward for the earlier evidence.
				items = append(items, row(4, 9, start.Unix()+2, "每日签到成功，增加额度 $99 额度。"))
			}
			items = append(items,
				row(4, 9, start.Unix()+1, tc.content),
				row(4, 10, start.Unix(), "每日签到成功，增加额度 $999 额度。"),
				row(4, 9, start.Unix()-1, "每日签到成功，增加额度 $999 额度。"),
				row(5, 9, start.Unix(), "每日签到成功，增加额度 $999 额度。"),
				row(4, 9, start.Unix(), "未签到成功，增加额度 $999 额度。"),
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewEncoder(w).Encode(map[string]any{"success": true, "items": items})
			}))
			defer srv.Close()
			noop := func(context.Context) *outbound.Failure { return nil }
			c := New(srv.URL, outbound.Route{}, func(context.Context) (string, error) { return "example", nil }, func() time.Time { return start.Add(time.Hour) }, noop, nil)
			e, f := c.Logs(t.Context(), &Session{ID: 9, Bearer: "read-only"}, "2026-12-01", time.UTC)
			if f != nil || e.Found != tc.found || e.Found && e.At != start.Unix()+1 {
				t.Fatal(e, f)
			}
			if tc.want == "" {
				if e.RewardUSD != nil {
					t.Fatal("reward leaked from another record", *e.RewardUSD)
				}
			} else if e.RewardUSD == nil || *e.RewardUSD != tc.want {
				t.Fatal("wrong reward for matching record", e)
			}
		})
	}
}

func TestLogPaginationAndHistoricalDSTDay(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	end := start.Add(25*time.Hour).Unix() - 1
	for _, when := range []int{2, 4} {
		t.Run(strconv.Itoa(when), func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				if r.Method != "GET" || r.URL.Path != "/app/api/log/self/" || q.Get("p") != strconv.Itoa(calls) || q.Get("page_size") != "20" || q.Get("type") != "4" || q.Get("start_timestamp") != fmt.Sprint(start.Unix()) || q.Get("end_timestamp") != fmt.Sprint(end) {
					t.Error("incorrect window or page")
				}
				items := []any{}
				if calls == when {
					items = append(items, map[string]any{"type": 4, "content": "签到成功", "created_at": end})
				}
				json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"items": items, "total": 200}})
			}))
			defer srv.Close()
			noop := func(context.Context) *outbound.Failure { return nil }
			c := New(srv.URL+"/app", outbound.Route{}, func(context.Context) (string, error) { return "example", nil }, func() time.Time { return start.AddDate(0, 0, 2) }, noop, nil)
			e, f := c.Logs(t.Context(), &Session{ID: 9, Bearer: "read-only"}, "2026-11-01", loc)
			if f != nil || calls != min(when, 3) || e.Found != (when <= 3) || e.Found && e.At != end {
				t.Fatal(e, f, calls)
			}
		})
	}
}

func TestLogRedirectOnlyFollowsSameOriginCanonicalPathOnce(t *testing.T) {
	const original = "/app" + LogPath
	const canonical = "/app/api/log/self"
	foreign := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("contacted the foreign redirect target")
	}))
	defer foreign.Close()
	for _, tc := range []struct {
		name, location    string
		status, followups int
		failure, detail   string
	}{
		{"same origin", canonical, 301, 1, "", "301"},
		{"equivalent query", canonical, 308, 1, "", "308"},
		{"narrow cookie", canonical, 301, 0, "session_scope", "301"},
		{"loop", canonical, 301, 1, "redirect", "301"},
		{"temporary redirect", canonical, 302, 0, "redirect", "站内"},
		{"other login", "/app/login?next=private-value", 301, 0, "redirect", "登录页"},
		{"foreign", foreign.URL + canonical, 301, 0, "redirect", "其他来源"},
		{"wrong deployment", "/api/log/self", 301, 0, "redirect", "站内"},
		{"changed query", canonical + "?type=private-value", 301, 0, "redirect", "站内"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			var query string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || r.Header.Get("New-Api-User") != "9" {
					t.Error("wrong method or identity")
				}
				switch r.URL.Path {
				case original:
					query = r.URL.RawQuery
					if _, err := r.Cookie("log_session"); err != nil {
						t.Error("initial GET lost its path-scoped cookie")
					}
					location := tc.location
					if tc.name == "equivalent query" {
						location += "?" + r.URL.Query().Encode()
					}
					if tc.name != "narrow cookie" {
						http.SetCookie(w, &http.Cookie{Name: "session", Value: "rotated", Path: "/app"})
					}
					w.Header().Set("Location", location)
					w.WriteHeader(tc.status)
				case canonical:
					cookie, err := r.Cookie("session")
					if err != nil || cookie.Value != "rotated" || r.URL.RawQuery != query || query == "" {
						t.Error("canonical GET did not preserve query and session rotation")
					}
					if _, err := r.Cookie("log_session"); err == nil {
						t.Error("path-scoped cookie escaped its scope")
					}
					if tc.name == "loop" {
						w.Header().Set("Location", original)
						w.WriteHeader(301)
						return
					}
					fmt.Fprint(w, `{"success":true,"items":[]}`)
				default:
					t.Errorf("unexpected redirect to %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			now := time.Now().UTC()
			base, _ := url.Parse(srv.URL + "/app")
			initial, _ := url.Parse(srv.URL + original)
			cookies := []*http.Cookie{{Name: "log_session", Value: "restricted", Path: original}}
			session := Session{ID: 9}
			if _, err := session.Cookies.Merge(base, initial, cookies, now); err != nil {
				t.Fatal(err)
			}
			c := New(base.String(), outbound.Route{}, func(context.Context) (string, error) { return "test", nil }, func() time.Time { return now },
				func(context.Context) *outbound.Failure { return nil }, func(context.Context, Session) *outbound.Failure { return nil })
			e, f := c.Logs(t.Context(), &session, now.Format(time.DateOnly), time.UTC)
			code, detail := "", e.Detail
			if f != nil {
				code, detail = f.Code, f.Detail
			}
			if code != tc.failure || calls != 1+tc.followups || !strings.Contains(detail, tc.detail) || strings.Contains(detail, "private-value") {
				t.Fatalf("calls=%d failure=%q detail=%q", calls, code, detail)
			}
		})
	}
}
