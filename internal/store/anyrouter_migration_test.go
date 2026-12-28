package store

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestAnyRouterV9MigrationPreservesBothSiteTypes(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	key, err := secret.Open(filepath.Join(dir, "master.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := old.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration}, "\n"))
	exec("INSERT INTO key_check VALUES (?)", key.Check())
	exec(`INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES ('old','old','new-api','https://old.invalid','UTC','0 8 * * *'),('panel','panel','sub2api','https://panel.invalid','UTC','0 9 * * *')`)
	box := key.Seal("panel", "user", "original")
	exec(`INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,next_due_at) VALUES ('user','panel','user',?,?,1234)`, box, key.Fingerprint("panel", "original"))
	exec(`INSERT INTO sub2api_checkin_configs(site_id,config,revision) VALUES ('panel','{"status_path":"/status"}',3);
 INSERT INTO sub2api_sessions(account_id,revision) VALUES ('user',7);
 INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at,reward_value) VALUES (4,'user','2026-11-27','UTC','manual','signed',11,12,'0');
 CREATE TABLE anyrouter_sessions(dummy INTEGER)`)
	if migrated, e := Open(ctx, dir, "", false); e == nil {
		migrated.Close()
		t.Fatal("failed migration committed")
	}
	var version int
	if err = old.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 9 {
		t.Fatal(version, err)
	}
	if _, err = old.Exec("UPDATE sites SET kind='anyrouter' WHERE id='old'"); err == nil {
		t.Fatal("new constraint survived rollback")
	}
	exec("DROP TABLE anyrouter_sessions")
	s, err := Open(ctx, dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var kind, other, rules, reward string
	var got []byte
	var due, cfgRev, sessionRev int
	if err = s.DB.QueryRow(`SELECT s.kind,(SELECT kind FROM sites WHERE id='old'),a.token_box,a.next_due_at,c.config,c.revision,k.revision,r.reward_value
 FROM accounts a JOIN sites s ON s.id=a.site_id JOIN sub2api_checkin_configs c ON c.site_id=s.id JOIN sub2api_sessions k ON k.account_id=a.id JOIN runs r ON r.account_id=a.id`).Scan(&kind, &other, &got, &due, &rules, &cfgRev, &sessionRev, &reward); err != nil {
		t.Fatal(err)
	}
	if kind != "sub2api" || other != "new-api" || !bytes.Equal(box, got) || due != 1234 || rules != `{"status_path":"/status"}` || cfgRev != 3 || sessionRev != 7 || reward != "0" {
		t.Fatal("v9 records changed")
	}
	if err = s.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
		t.Fatal(version, err)
	}
	if err = s.DB.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&version); err != nil || version != 0 {
		t.Fatal(version, err)
	}
}

func TestAnyRouterV22CleanupPreservesOtherAccounts(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	vault, err := secret.Open(filepath.Join(dir, "master.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := old.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration, proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration, newAPICheckinMigration, verificationPlatformsMigration, verificationTasksMigration, customHTTPMigration, notificationsMigration, runIDsMigration, historyCleanupMigration}, "\n"))
	exec("INSERT INTO key_check VALUES (?)", vault.Check())
	box := vault.Seal("site", "account", "access-token")
	exec(`INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES ('site','site','new-api','https://site.invalid','UTC','0 8 * * *')`)
	exec(`INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES ('account','site','account',?,?)`, box, vault.Fingerprint("site", "access-token"))
	exec(`INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES (1,'account','2026-11-30','UTC','manual','confirmed',1,2)`)
	exec(`INSERT INTO attempts(run_id,step,credential_version,started_at,finished_at,endpoint) VALUES (1,'verify',1,1,2,'/api/user/checkin')`)
	upgraded, err := Open(ctx, dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var n int
	if err := upgraded.DB.QueryRow("PRAGMA user_version").Scan(&n); err != nil || n != SchemaVersion {
		t.Fatal(n, err)
	}
	if err := upgraded.DB.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='anyrouter_checkin_configs'").Scan(&n); err != nil || n != 0 {
		t.Fatal("obsolete config table remains", err)
	}
	if err := upgraded.DB.QueryRow("SELECT count(*) FROM pragma_table_info('anyrouter_sessions') WHERE name='auth_mode'").Scan(&n); err != nil || n != 0 {
		t.Fatal("obsolete auth mode remains", err)
	}
	var got []byte
	var version int
	var state, endpoint string
	if err := upgraded.DB.QueryRow(`SELECT a.token_box,a.credential_version,r.state,t.endpoint FROM accounts a JOIN runs r ON r.account_id=a.id JOIN attempts t ON t.run_id=r.id WHERE a.id='account'`).Scan(&got, &version, &state, &endpoint); err != nil || !bytes.Equal(got, box) || version != 1 || state != "confirmed" || endpoint != "/api/user/checkin" {
		t.Fatal("other account or history changed", err)
	}
	if err := upgraded.DB.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Close()
}
