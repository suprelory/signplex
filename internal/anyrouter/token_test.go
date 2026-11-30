package anyrouter

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"signplex/internal/outbound"
)

func tokenClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(server.URL, outbound.Route{}, Credential{Token: "test-access-token"},
		func(context.Context) (string, error) { return "token-UA", nil },
		func() time.Time { return time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC) },
		func(context.Context) *outbound.Failure { return nil })
}

func TestTokenNativeStatus(t *testing.T) {
	for _, tc := range []struct {
		name, day, body, failure, reward string
		signed                           bool
	}{
		{"signed", "2026-11-30", `{"stats":{"checked_in_today":true,"records":[{"checkin_date":"2026-11-30","quota_awarded":0}]}}`, "", "0", true},
		{"unsigned", "2026-11-30", `{"stats":{"checked_in_today":false,"records":[]}}`, "", "", false},
		{"other date", "2026-11-30", `{"stats":{"checked_in_today":false,"records":[{"checkin_date":"2026-11-29"}]}}`, "", "", false},
		{"missing today", "2026-11-30", `{"stats":{"checked_in_today":true,"records":[]}}`, "date_mismatch", "", false},
		{"wrong type", "2026-11-30", `{"stats":{"checked_in_today":"false","records":[]}}`, "invalid_response", "", false},
		{"missing records", "2026-11-30", `{"stats":{"checked_in_today":false}}`, "invalid_response", "", false},
		{"past month", "2026-10-31", `{"stats":{"checked_in_today":false,"records":[{"checkin_date":"2026-10-31","quota_awarded":9007199254740993}]}}`, "", "9007199254740993", true},
		{"daily today", "2026-11-30", `{"checked_in":true}`, "invalid_response", "", false},
		{"daily past", "2026-10-31", `{"checked_in":true}`, "invalid_response", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := tokenClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != CheckinPath || r.URL.Query().Get("month") != tc.day[:7] {
					t.Error("incorrect monthly status request")
				}
				if r.Header.Get("Authorization") != "Bearer test-access-token" || r.Header.Get("New-Api-User") != "71" {
					t.Error("missing token or user ID")
				}
				fmt.Fprintf(w, `{"success":true,"data":%s}`, tc.body)
			})
			state, failure := client.Status(t.Context(), 71, tc.day, time.UTC)
			if tc.failure != "" {
				if failure == nil || failure.Code != tc.failure {
					t.Fatal(state, failure)
				}
				return
			}
			if failure != nil || state.Signed != tc.signed || state.Day != tc.day {
				t.Fatal(state, failure)
			}
			if tc.reward == "" && state.Reward != nil || tc.reward != "" && (state.Reward == nil || *state.Reward != tc.reward) {
				t.Fatal(state)
			}
		})
	}
}

func TestTokenCheckinReceiptAndRejection(t *testing.T) {
	for _, tc := range []struct {
		name, body, failure, day, reward string
		status                           int
		outcome                          ReceiptOutcome
	}{
		{"new receipt", `{"success":true,"data":{"checkin_date":"2026-11-30","quota_awarded":42}}`, "", "2026-11-30", "42", 200, Accepted},
		{"duplicate key", `{"success":false,"message_key":"Already checked in today"}`, "", "", "", 200, Duplicate},
		{"bare success", `{"success":true}`, "invalid_response", "", "", 200, ""},
		{"legacy success", `{"ret":1,"data":{"reward":42}}`, "invalid_response", "", "", 200, ""},
		{"legacy reward", `{"success":true,"data":{"checkin_date":"2026-11-30","reward":42}}`, "invalid_response", "", "", 200, ""},
		{"invalid date", `{"success":true,"data":{"checkin_date":"2026-02-30","quota_awarded":42}}`, "invalid_response", "", "", 200, ""},
		{"scope denied", `{"success":false,"code":"ACCESS_TOKEN_SCOPE_DENIED"}`, "scope_denied", "", "", 403, ""},
		{"challenge", shieldHTML(), "interaction_required", "", "", 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posts atomic.Int32
			client := tokenClient(t, func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				if r.Method != "POST" || r.URL.Path != CheckinPath {
					t.Error("incorrect submit endpoint")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			receipt, failure := client.Submit(t.Context(), 71)
			if posts.Load() != 1 {
				t.Fatal("POST was replayed")
			}
			if tc.failure != "" {
				if failure == nil || failure.Code != tc.failure {
					t.Fatal(receipt, failure)
				}
				return
			}
			if failure != nil || receipt.Outcome != tc.outcome || receipt.Day != tc.day {
				t.Fatal(receipt, failure)
			}
			if tc.reward != "" && (receipt.Reward == nil || *receipt.Reward != tc.reward) {
				t.Fatal(receipt)
			}
		})
	}
}
