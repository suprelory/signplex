package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestCustomHTTPRetryUpgradePreservesEvidenceAndSchedulesRecovery(t *testing.T) {
	dir := t.TempDir()
	vault, err := secret.Open(filepath.Join(dir, "master.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := old.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration, proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration, newAPICheckinMigration, verificationPlatformsMigration, verificationTasksMigration, customHTTPMigration, notificationsMigration, runIDsMigration, historyCleanupMigration, anyrouterAccessTokenMigration}, "\n"))
	exec("INSERT INTO key_check VALUES(?)", vault.Check())
	exec("INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES('s','custom','custom-http','https://custom.invalid','Asia/Shanghai','0 8 * * *')")
	config := `{"submit":{"request":{"path":"/sign"},"success":{"field":"success","value":true}}}`
	for i, tc := range []struct {
		state, reason string
		ack           int
	}{
		{"verifying", "no_record", 0}, {"unknown", "network", 0}, {"unknown", "auth_invalid", 0},
		{"signed", "", 1}, {"verifying", "no_record", 1}, {"submitting", "", 0},
	} {
		id := i + 1
		a := fmt.Sprint(id)
		exec("INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES(?,'s',?,X'1234',?)", a, a, []byte(a))
		exec("INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,reason,submit_version,submit_ack,verify_config,reward_value,reward_source,created_at,updated_at) VALUES(?,?,'2026-12-02','Asia/Shanghai','manual',?,?,1,?,?,'0.5','custom_usd',1,2)", id, a, tc.state, tc.reason, tc.ack, config)
		exec("INSERT INTO attempts(run_id,step,credential_version,started_at,finished_at,endpoint,result_code) VALUES(?,'submit',1,1,2,'/sign','network')", id)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	for id := 1; id <= 6; id++ {
		var state, snapshot, reward string
		var next *int64
		var count int
		if err := db.DB.QueryRow("SELECT state,next_try_at,execution_count,reward_value FROM runs WHERE id=?", id).Scan(&state, &next, &count, &reward); err != nil {
			t.Fatal(err)
		}
		want := "failed"
		if id == 4 || id == 5 {
			want = "signed"
		}
		if state != want || count != 1 || reward != "0.5" || (next != nil) != (id == 1 || id == 2 || id == 6) {
			t.Fatal("invalid recovery plan", id, state, next, count, reward)
		}
		if err := db.DB.QueryRow("SELECT request_config FROM attempts WHERE run_id=?", id).Scan(&snapshot); err != nil || snapshot != config {
			t.Fatal("submission snapshot lost", id, snapshot, err)
		}
	}
	rows, err := db.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		t.Fatal("foreign keys invalid", rows.Err())
	}
}
