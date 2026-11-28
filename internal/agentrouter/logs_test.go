package agentrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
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
