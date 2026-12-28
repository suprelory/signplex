package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestCloudflareSolverUpgradePreservesPlatformsAndTasks(t *testing.T) {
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
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration, proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration, newAPICheckinMigration, verificationPlatformsMigration, verificationTasksMigration, customHTTPMigration, notificationsMigration, runIDsMigration, historyCleanupMigration, anyrouterAccessTokenMigration, customHTTPRetriesMigration}, "\n"))
	exec("INSERT INTO key_check VALUES(?)", vault.Check())
	exec(`UPDATE verification_platforms SET enabled=1,api_key_box=X'1234',revision=7,probe_seq=3,snapshot='{"balance":"1"}',observed_at=5,tested_at=6,last_result='ok',last_http=200 WHERE provider='pigeonw'`)
	exec("INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES('s','site','new-api','https://site.invalid','UTC','0 8 * * *')")
	exec("INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES('a','s','a',X'1234',X'01')")
	exec("INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES(4,'a','2026-12-20','UTC','manual','needs_action',1,2)")
	exec("INSERT INTO verification_tasks(id,run_id,provider,started_at,finished_at,result_code,http_status) VALUES(8,4,'pigeonw',10,11,'insufficient_balance',200),(9,4,'solverq',12,15,'ok',200)")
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
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM verification_platforms WHERE provider='pigeonw' AND enabled=1 AND api_key_box=X'1234' AND revision=7 AND probe_seq=3
		AND snapshot='{"balance":"1"}' AND observed_at=5 AND tested_at=6 AND last_result='ok' AND last_http=200 AND base_url=''`).Scan(&n); err != nil || n != 1 {
		t.Fatal("PigeonW configuration lost", n, err)
	}
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM verification_platforms WHERE provider IN ('solverq','cloudflare-solver') AND enabled=0
		AND api_key_box IS NULL AND revision=1 AND snapshot IS NULL AND base_url=''`).Scan(&n); err != nil || n != 2 {
		t.Fatal("new platform is not disabled and empty", n, err)
	}
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM verification_tasks WHERE (id=8 AND provider='pigeonw' AND finished_at=11 AND result_code='insufficient_balance')
		OR (id=9 AND provider='solverq' AND started_at=12 AND result_code='ok' AND http_status=200)`).Scan(&n); err != nil || n != 2 {
		t.Fatal("verification history lost", n, err)
	}
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE type='index' AND name='verification_tasks_by_run' AND tbl_name='verification_tasks'").Scan(&n); err != nil || n != 1 {
		t.Fatal("history index missing", n, err)
	}
	if _, err := db.DB.Exec("INSERT INTO verification_tasks(run_id,provider,started_at) VALUES(4,'cloudflare-solver',20)"); err != nil {
		t.Fatal("new provider rejected in history", err)
	}
	for _, q := range []string{
		"INSERT INTO verification_tasks(run_id,provider,started_at) VALUES(4,'other',20)",
		"INSERT INTO verification_tasks(run_id,provider,started_at) VALUES(99,'pigeonw',20)",
		"INSERT INTO verification_platforms(provider) VALUES('other')",
		"UPDATE verification_platforms SET base_url='https://cloudflare.pigeonw.com' WHERE provider='pigeonw'",
		"UPDATE verification_platforms SET enabled=1,api_key_box=X'1234' WHERE provider='cloudflare-solver'",
		"DELETE FROM runs WHERE id=4",
	} {
		if _, err := db.DB.Exec(q); err == nil {
			t.Fatal("constraint not enforced:", q)
		}
	}
	if _, err := db.DB.Exec("UPDATE verification_platforms SET enabled=1,api_key_box=X'1234',base_url='http://solver.internal:3000' WHERE provider='cloudflare-solver'"); err != nil {
		t.Fatal("complete Cloudflare Solver configuration rejected", err)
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
