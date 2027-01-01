package checkin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"signplex/internal/service"
	"signplex/internal/verification"
	"signplex/internal/verification/verificationtest"
)

func captureLogs(f *fixture, level slog.Level) *bytes.Buffer {
	buf := new(bytes.Buffer)
	f.Logger = slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: level}))
	return buf
}

func readLogs(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	if strings.Contains(buf.String(), "private-fixture") {
		t.Fatal("private request or response data in logs")
	}
	var records []map[string]any
	dec := json.NewDecoder(buf)
	for dec.More() {
		var entry map[string]any
		if err := dec.Decode(&entry); err != nil {
			t.Fatal(err)
		}
		records = append(records, entry)
	}
	return records
}

func TestActionableFailureWarnsOnceAndConnectionTestIsIdentifiable(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			flags(w, true, false)
			return
		}
		http.Error(w, "private-fixture-body", http.StatusUnauthorized)
	})
	buf := captureLogs(f, slog.LevelWarn)
	a := f.account(t, "private-fixture-name", "private-fixture-token")
	run := runOne(t, f.Runner, a)
	runOne(t, f.Runner, a)
	if _, err := f.TestAccount(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	rows := readLogs(t, buf)
	if len(rows) != 2 {
		t.Fatalf("expected one warning for the run and one for the explicit test, got %v", rows)
	}
	step, test := rows[0], rows[1]
	if step["level"] != "WARN" || step["run_id"] != float64(run.ID) || step["state"] != "needs_action" || step["reason"] != "auth_invalid" ||
		step["operation"] != "status" || step["method"] != "GET" || step["http_status"] != 401.0 || step["credential_version"] != 1.0 {
		t.Fatal(step)
	}
	if test["msg"] != "account connection tested" || test["account_id"] != a.ID || test["site_id"] != f.site.ID || test["http_status"] != 401.0 || test["result"] != "auth_invalid" {
		t.Fatal(test)
	}
}

func TestMismatchedReceiptAndRepeatedVerificationLogs(t *testing.T) {
	const targetDay, remoteDay = "2026-11-29", "2026-11-28"
	const zone = "Asia/Shanghai"
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/prefix/api/status":
			flags(w, true, false)
		case r.Method == "POST":
			receipt(w, remoteDay, 1)
		default:
			status(w, false)
		}
	})
	f.clock.Store(time.Date(2026, 11, 28, 18, 57, 0, 0, time.UTC).Unix())
	if _, err := f.EditSite(t.Context(), f.site.ID, service.SiteEdit{Timezone: new(zone)}); err != nil {
		t.Fatal(err)
	}
	buf := captureLogs(f, slog.LevelDebug)
	a := f.account(t, "member", "private-fixture-token")
	run := runOne(t, f.Runner, a)
	if _, err := f.Verify(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	var warnings, retries int
	for _, row := range readLogs(t, buf) {
		if row["level"] == "WARN" {
			warnings++
			if row["reason"] != "date_mismatch" || row["target_day"] != targetDay || row["remote_day"] != remoteDay ||
				row["timezone"] != zone || row["method"] != "POST" || row["http_status"] != 200.0 {
				t.Fatal(row)
			}
		}
		if row["reason"] == "no_record" {
			retries++
			if row["level"] != "DEBUG" || row["operation"] != "verify" || row["retry_count"] != 1.0 ||
				run.NextTry == nil || row["next_try_at"] != time.Unix(*run.NextTry, 0).UTC().Format(time.RFC3339) {
				t.Fatal(row)
			}
		}
	}
	if warnings != 1 || retries != 2 {
		t.Fatalf("warnings=%d retries=%d", warnings, retries)
	}
}

func TestSolverQBusinessFailureLogsOneSanitizedProviderEvent(t *testing.T) {
	f := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/prefix/api/status" {
			fmt.Fprint(w, `{"success":true,"data":{"checkin_enabled":true,"turnstile_check":true,"turnstile_site_key":"private-fixture-site-key"}}`)
			return
		}
		status(w, false)
	})
	buf := captureLogs(f, slog.LevelWarn)
	verificationtest.Install(t, f.DB)
	if _, err := f.SaveVerificationPlatform(t.Context(), verificationtest.SolverQ, service.PlatformInput{Enabled: new(true), APIKey: new("private-fixture-key")}); err != nil {
		t.Fatal(err)
	}
	f.Verification = &verification.TaskClient{Transport: verificationTransport(func(*http.Request) (*http.Response, error) {
		body := `{"errorId":1,"errorCode":"ERROR_SERVICE_UNAVALIABLE","errorDescription":"private-fixture-body","taskId":"private-fixture-id"}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	run := runOne(t, f.Runner, f.account(t, "member", "private-fixture-token"))
	rows := readLogs(t, buf)
	if len(rows) != 2 || rows[1]["reason"] != "verification_failed" {
		t.Fatal(rows)
	}
	p := rows[0]
	if p["msg"] != "verification task finished" || p["run_id"] != float64(run.ID) || p["provider"] != "solverq" || p["phase"] != "create" ||
		p["result"] != "platform_unavailable" || p["http_status"] != 200.0 || p["upstream_code"] != "ERROR_SERVICE_UNAVALIABLE" || p["elapsed_ms"] == nil {
		t.Fatal(p)
	}
}

func TestCustomHTTPUncertainWriteLogsNetworkCause(t *testing.T) {
	cfg := customConfig()
	cfg.Submit.Request.Path = "/private-fixture-path"
	cfg.Submit.Request.Query = map[string]string{"key": "{{credentials.cookie}}"}
	f := customFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			// A response with missing bytes simulates a disconnect after submission.
			w.Header().Set("Content-Length", "128")
			fmt.Fprint(w, "private-fixture-partial-body")
			return
		}
		fmt.Fprint(w, `{"success":true,"data":{"checked":false}}`)
	}, cfg)
	buf := captureLogs(f, slog.LevelWarn)
	account := f.customAccount(t, "member", "sid=private-fixture-cookie")
	run := runOne(t, f.Runner, account)
	rows := readLogs(t, buf)
	if len(rows) != 1 || rows[0]["run_id"] != float64(run.ID) || rows[0]["operation"] != "submit" || rows[0]["method"] != "POST" ||
		rows[0]["reason"] != "network" || rows[0]["network_cause"] != "connection_closed" || rows[0]["proxied"] != false || rows[0]["http_status"] != 200.0 {
		t.Fatal(rows)
	}
	buf = captureLogs(f, slog.LevelInfo)
	if _, err := f.TestAccount(t.Context(), account.ID); err != nil {
		t.Fatal(err)
	}
	rows = readLogs(t, buf)
	if len(rows) != 1 || rows[0]["level"] != "INFO" || rows[0]["result"] != "ready" || rows[0]["status_value"] != false {
		t.Fatal(rows)
	}
}
