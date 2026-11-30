package acw

import (
	"os"
	"testing"
)

func TestCapturedAnyRouterStatusChallenge(t *testing.T) {
	raw, err := os.ReadFile("testdata/anyrouter_status.html")
	if err != nil {
		t.Fatal(err)
	}
	if !IsChallenge(raw) || Solve(raw) != "6b0ce74aef3e7fd6b44087d94209dca32ed1f590" {
		t.Fatal("captured /api/status challenge was not decoded")
	}
	if IsChallenge([]byte(`{"success":true,"data":{"notice":"acw_sc__v2"}}`)) {
		t.Fatal("JSON metadata must not be treated as an HTML challenge")
	}
}
