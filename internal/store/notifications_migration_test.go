package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestNotificationsUpgradePreservesHistoryAndCredentials(t *testing.T) {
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
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration, proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration, newAPICheckinMigration, verificationPlatformsMigration, verificationTasksMigration, customHTTPMigration}, "\n"))
	exec("INSERT INTO key_check VALUES(?)", vault.Check())
	exec("INSERT INTO sites(id,name,base_url,timezone,default_cron) VALUES('s','old','https://old.invalid','UTC','0 8 * * *')")
	exec("INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES('a','s','old',?,?)", vault.Seal("s", "a", "preserved-token"), vault.Fingerprint("s", "preserved-token"))
	exec("INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at,reward_value,reward_source) VALUES('a','2026-11-28','UTC','manual','signed',1,2,'0.75','quota_usd')")
	db.Close()
	upgraded, err := Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var version, count int
	var reward string
	var box []byte
	if err = upgraded.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
		t.Fatal(version, err)
	}
	if err = upgraded.DB.QueryRow("SELECT reward_value FROM runs WHERE state='signed'").Scan(&reward); err != nil || reward != "0.75" {
		t.Fatal(reward, err)
	}
	if err = upgraded.DB.QueryRow("SELECT token_box FROM accounts WHERE id='a'").Scan(&box); err != nil {
		t.Fatal(err)
	}
	if token, e := upgraded.Vault.Token("s", "a", box); e != nil || token != "preserved-token" {
		t.Fatal("credential changed", e)
	}
	if _, err = upgraded.DB.Exec("UPDATE runs SET state='unknown',reason='identity_changed' WHERE account_id='a'"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"notification_channels", "notification_batches", "notification_batch_members", "notification_run_changes", "notification_deliveries"} {
		if err = upgraded.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatal("upgrade subscribed old history", table, count, err)
		}
	}
	rows, err := upgraded.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		t.Fatal("foreign keys invalid", rows.Err())
	}
}
