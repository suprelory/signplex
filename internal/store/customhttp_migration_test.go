package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestCustomHTTPUpgradePreservesSitesAndAttempts(t *testing.T) {
	dir := t.TempDir()
	vault, err := secret.Open(filepath.Join(dir, "master.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := old.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration,
		accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration,
		proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration,
		newAPICheckinMigration, verificationPlatformsMigration, verificationTasksMigration}, "\n"))
	exec("INSERT INTO key_check VALUES (?)", vault.Check())
	for _, kind := range []string{"new-api", "sub2api", "anyrouter", "agentrouter"} {
		exec("INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES(?,?,?,?,'UTC','0 8 * * *')", kind, kind, kind, "https://"+kind+".example")
		exec("INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,credential_version,balance_revision) VALUES(?,?,?,X'1234',?,2,5)", kind, kind, kind, []byte(kind))
	}
	exec("INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at,submit_version,verify_config,reward_value,reward_source) VALUES(1,'sub2api','2026-11-27','UTC','manual','verifying',1,2,2,?, '1.5','receipt')", `{"status_path":"/old","submit_path":"/sign"}`)
	exec("INSERT INTO attempts(run_id,step,credential_version,started_at,endpoint) VALUES(1,'status',2,1,'/old'),(1,'submit',2,2,'/sign')")
	exec("INSERT INTO verification_tasks(run_id,provider,started_at,result_code) VALUES(1,'pigeonw',1,'ok')")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.DB.QueryRow("PRAGMA user_version").Scan(&n); err != nil || n != SchemaVersion {
		t.Fatal(n, err)
	}
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM accounts a JOIN sites s ON s.id=a.site_id WHERE s.kind=s.id AND a.token_box=X'1234' AND a.credential_version=2 AND a.balance_revision=5 AND a.custom_credential_fields IS NULL").Scan(&n); err != nil || n != 4 {
		t.Fatal("site/account data lost", n, err)
	}
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM attempts WHERE (step='status' AND method='GET') OR (step='submit' AND method='POST')").Scan(&n); err != nil || n != 2 {
		t.Fatal("method backfill failed", n, err)
	}
	var snapshot string
	if err := db.DB.QueryRow("SELECT verify_config FROM runs WHERE id=1 AND state='verifying' AND reward_value='1.5' AND submit_version=2").Scan(&snapshot); err != nil || snapshot != `{"status_path":"/old","submit_path":"/sign"}` {
		t.Fatal("in-flight run lost", err)
	}
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM verification_tasks WHERE run_id=1 AND result_code='ok'").Scan(&n); err != nil || n != 1 {
		t.Fatal("verification history lost", n, err)
	}
	if _, err := db.DB.Exec("INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES('custom','custom','custom-http','https://custom.example','UTC','0 8 * * *')"); err != nil {
		t.Fatal("new kind rejected", err)
	}
	rows, err := db.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		t.Fatal("foreign keys damaged by migration", rows.Err())
	}
}
