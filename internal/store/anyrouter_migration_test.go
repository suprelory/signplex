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
		migrated.DB.Close()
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
	defer s.DB.Close()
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
	if err = s.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 18 {
		t.Fatal(version, err)
	}
	if err = s.DB.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&version); err != nil || version != 0 {
		t.Fatal(version, err)
	}
}
