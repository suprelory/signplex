package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"signplex/internal/service"
)

func TestSchedulePreviewMatchesSave(t *testing.T) {
	runner := testRunner(t)
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	runner.Now = func() time.Time { return now }
	handler := New(runner, "")
	for _, tc := range []struct {
		name, expr, zone string
		delay            int
		want             string
	}{
		{"day-or-weekday", "0 8 15 * 1", "UTC", 0, "2026-01-05T08:00:00Z"},
		{"wildcard-step", "0 8 */1 * 1", "UTC", 0, "2026-01-05T08:00:00Z"},
		{"weekday-names", "0 8 * * MON-FRI", "UTC", 0, "2026-01-02T08:00:00Z"},
		{"month-name", "0 8 ? JAN MON", "UTC", 0, "2026-01-05T08:00:00Z"},
		{"leap-day", "0 8 29 2 *", "UTC", 0, "2028-02-29T08:00:00Z"},
		{"spring-forward", "30 2 8 3 *", "America/New_York", 0, "2027-03-08T07:30:00Z"},
		{"across-midnight", "55 23 * * *", "Asia/Shanghai", 20, "2026-01-02T15:55:00Z"},
		{"sunday-seven", "0 8 * * 7", "UTC", 0, ""},
		{"unreachable", "0 8 31 2 *", "UTC", 0, ""},
		{"bad-zone", "0 8 * * *", "Invalid/Timezone", 0, ""},
		{"bad-delay", "0 8 * * *", "UTC", -1, ""},
		{"missing-field", "0 8 * *", "UTC", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"cron": tc.expr, "timezone": tc.zone, "random_delay_minutes": tc.delay})
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/schedule/preview", bytes.NewReader(body))
			req.RemoteAddr = "127.0.0.1:3000"
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)

			ctx := t.Context()
			site, err := runner.AddSite(ctx, tc.name, "https://"+tc.name+".invalid", tc.zone, tc.expr, tc.delay, false, "")
			if tc.want == "" {
				var failure struct {
					Error string `json:"error"`
				}
				if err == nil || res.Code != 400 || json.Unmarshal(res.Body.Bytes(), &failure) != nil || failure.Error != err.Error() {
					t.Fatalf("preview %d %s, save %v", res.Code, res.Body, err)
				}
				return
			}
			var preview schedulePreview
			if err != nil || res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &preview) != nil ||
				time.Unix(preview.NextAt, 0).UTC().Format(time.RFC3339) != tc.want || preview.RandomDelayMinutes != tc.delay {
				t.Fatalf("preview %d %s, save %v, want %s + [0,%d] min", res.Code, res.Body, err, tc.want, tc.delay)
			}
			for name, override := range map[string]string{"inherited": "", "override": "15 10 * * *"} {
				account, err := runner.CreateAccount(ctx, site.ID, name, override, 0, "", service.AccountTokens{Token: "fixture-" + name})
				if err != nil {
					t.Fatal(err)
				}
				base := preview.NextAt
				if override != "" {
					base, err = runner.PreviewSchedule(override, tc.zone, tc.delay)
					if err != nil {
						t.Fatal(err)
					}
				}
				var saved int64
				if err := runner.ReadDB.QueryRow("SELECT next_scheduled_at FROM accounts WHERE id=?", account.ID).Scan(&saved); err != nil {
					t.Fatal(err)
				}
				if saved != base || account.NextDue == nil || *account.NextDue < base || *account.NextDue > base+int64(tc.delay)*60 {
					t.Fatalf("override %q: saved %d, due %v, preview %d", override, saved, account.NextDue, base)
				}
			}
		})
	}
}
