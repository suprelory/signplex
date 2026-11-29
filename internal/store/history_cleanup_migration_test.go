package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestHistoryCleanupMigrationKeepsAttemptsAndBalances(t *testing.T) {
	dir := t.TempDir()
	vault, err := secret.Open(filepath.Join(dir, "master.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := db.Exec(q, args...); e != nil {
			t.Fatal(e)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration, proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration, newAPICheckinMigration, verificationPlatformsMigration, verificationTasksMigration, customHTTPMigration, notificationsMigration, runIDsMigration}, "\n"))
	exec("INSERT INTO key_check VALUES(?)", vault.Check())
	exec(`INSERT INTO sites(id,name,base_url,timezone,default_cron) VALUES('site','test','https://test.invalid','UTC','0 8 * * *')`)
	exec(`INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES('account','site','test',?,?)`, vault.Seal("site", "account", "token"), vault.Fingerprint("site", "token"))
	exec(`INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(1,'account','2026-10-01','UTC','manual','signed',1,2)`)
	exec(`INSERT INTO attempts(id,run_id,step,credential_version,started_at,finished_at,http_status,result_code,endpoint,challenge,response_detail,method) VALUES(40,1,'submit',1,1,2,200,'signed','/checkin','turnstile','kept','POST')`)
	exec(`INSERT INTO account_balances(account_id,credential_version,attempt_id,usd,rate_source,reason) VALUES('account',1,80,'3.25','site','')`)
	db.Close()
	s, err := Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	var detail, endpoint, method string
	if err = s.DB.QueryRow("SELECT response_detail,endpoint,method FROM attempts WHERE id=40").Scan(&detail, &endpoint, &method); err != nil || detail != "kept" || endpoint != "/checkin" || method != "POST" {
		t.Fatal(detail, endpoint, method, err)
	}
	var enabled bool
	var days int
	if err = s.DB.QueryRow("SELECT enabled,retention_days FROM history_cleanup_settings").Scan(&enabled, &days); err != nil || enabled || days != 30 {
		t.Fatal(enabled, days, err)
	}
	if _, err = s.DB.Exec("DELETE FROM attempts"); err != nil {
		t.Fatal(err)
	}
	r, err := s.DB.Exec(`INSERT INTO attempts(run_id,step,credential_version,started_at) VALUES(1,'status',1,99)`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.LastInsertId()
	if err != nil || id <= 80 {
		t.Fatal("attempt ID collided with retained balance", id, err)
	}
	var last int64
	if err = s.DB.QueryRow("SELECT last_run_at FROM accounts WHERE id='account'").Scan(&last); err != nil || last != 99 {
		t.Fatal("attempt trigger lost", last, err)
	}
	var balance string
	if err = s.DB.QueryRow("SELECT usd FROM account_balances").Scan(&balance); err != nil || balance != "3.25" {
		t.Fatal(balance, err)
	}
	rows, err := s.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		t.Fatal("invalid foreign keys", rows.Err())
	}
}
