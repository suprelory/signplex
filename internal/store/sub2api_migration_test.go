package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestSub2APIMigrationFromV8IsAtomic(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	vault, err := secret.Open(filepath.Join(dir, "master.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := legacy.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration}, "\n"))
	exec("INSERT INTO key_check(value) VALUES (?)", vault.Check())
	exec(`INSERT INTO sites(id,name,base_url,timezone,default_cron) VALUES ('old','old','https://example.invalid','UTC','0 8 * * *')`)
	exec(`INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,next_due_at) VALUES ('a','old','old',?,?,42)`, vault.Seal("old", "a", "original"), vault.Fingerprint("old", "original"))
	exec(`INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,reward_quota,created_at,updated_at) VALUES (1,'a','2026-11-28','UTC','manual','signed',0,12,13)`)
	// A conflicting table fails the migration after altering sites. No partially widened schema may escape.
	exec("CREATE TABLE sub2api_sessions(conflict TEXT)")
	if s, e := Open(ctx, dir, "", false); e == nil {
		s.Close()
		t.Fatal("expected conflict")
	}
	var v int
	if e := legacy.QueryRow("PRAGMA user_version").Scan(&v); e != nil || v != 8 {
		t.Fatal(v, e)
	}
	if _, e := legacy.Exec("UPDATE sites SET kind='sub2api'"); e == nil {
		t.Fatal("kind constraint change leaked on rollback")
	}
	exec("DROP TABLE sub2api_sessions")
	s, err := Open(ctx, dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.DB.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != SchemaVersion {
		t.Fatal(v, err)
	}
	var kind string
	var box []byte
	var due, quota int
	var reward *string
	if err = s.DB.QueryRow(`SELECT s.kind,a.token_box,a.next_due_at,r.reward_quota,r.reward_value FROM sites s JOIN accounts a ON a.site_id=s.id JOIN runs r ON r.account_id=a.id WHERE a.id='a'`).Scan(&kind, &box, &due, &quota, &reward); err != nil {
		t.Fatal(err)
	}
	if token, e := s.Vault.Token("old", "a", box); e != nil || token != "original" || kind != "new-api" || due != 42 || quota != 0 || reward != nil {
		t.Fatal("legacy data changed")
	}
	if _, err = s.DB.Exec(`INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES ('fork','fork','sub2api','https://fork.invalid','UTC','0 8 * * *')`); err != nil {
		t.Fatal(err)
	}
	if err = s.DB.QueryRow("SELECT COUNT(*) FROM pragma_foreign_key_check").Scan(&v); err != nil || v != 0 {
		t.Fatal(v, err)
	}
}
