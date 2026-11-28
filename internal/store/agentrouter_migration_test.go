package store

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestAgentRouterUpgradeFromMixedV10AndRollback(t *testing.T) {
	dir := t.TempDir()
	key, err := secret.Open(filepath.Join(dir, "master.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := old.ExecContext(t.Context(), stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration}, "\n"))
	exec("INSERT INTO key_check VALUES (?)", key.Check())
	boxes := map[string][]byte{}
	for _, kind := range []string{"new-api", "sub2api", "anyrouter"} {
		exec("INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES (?,?,?,?,'UTC','0 8 * * *')", kind, kind, kind, "https://"+kind+".example")
		boxes[kind] = key.Seal("test", kind, "old")
		exec("INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,next_scheduled_at,next_due_at) VALUES (?,?,?, ?,X'01',100,120)", kind, kind, kind, boxes[kind])
		exec("INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at) VALUES (?,'2026-11-27','UTC','manual','confirmed',1,2)", kind)
	}
	exec(`INSERT INTO sub2api_sessions(account_id,revision) VALUES('sub2api',5);
 INSERT INTO anyrouter_sessions(account_id,verified_user_id,revision,updated_at) VALUES('anyrouter',42,7,10);
 INSERT INTO anyrouter_checkin_configs(site_id,config,revision) VALUES('anyrouter','{}',3);
 CREATE TABLE agentrouter_sessions(dummy INTEGER)`)
	if db, err := Open(t.Context(), dir, "", false); err == nil {
		db.DB.Close()
		t.Fatal("conflicting migration committed")
	}
	var n int
	if err := old.QueryRow("PRAGMA user_version").Scan(&n); err != nil || n != 10 {
		t.Fatal(n, err)
	}
	if _, err := old.Exec("UPDATE sites SET kind='agentrouter' WHERE id='new-api'"); err == nil {
		t.Fatal("v11 constraint survived rollback")
	}
	exec("DROP TABLE agentrouter_sessions")
	db, err := Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	for kind, want := range boxes {
		var box []byte
		var got, state string
		var due, planned int
		err := db.DB.QueryRow(`SELECT s.kind,a.token_box,a.next_due_at,a.next_scheduled_at,r.state FROM sites s
 JOIN accounts a ON a.site_id=s.id JOIN runs r ON r.account_id=a.id WHERE s.id=?`, kind).Scan(&got, &box, &due, &planned, &state)
		if err != nil || got != kind || !bytes.Equal(want, box) || due != 120 || planned != 100 || state != "confirmed" {
			t.Fatal("v10 account or history changed", kind, err)
		}
	}
	var agentRev, subRev, cfgRev, verified int
	if err := db.DB.QueryRow("SELECT k.revision,s.revision,c.revision,k.verified_user_id FROM anyrouter_sessions k,sub2api_sessions s,anyrouter_checkin_configs c").Scan(&agentRev, &subRev, &cfgRev, &verified); err != nil || agentRev != 7 || subRev != 5 || cfgRev != 3 || verified != 42 {
		t.Fatal("v10 sessions changed", err)
	}
	exec("INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES ('a','a','agentrouter','https://a.example','UTC','0 8 * * *')")
	for _, id := range []string{"a1", "a2"} {
		exec("INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES (?,'a',?,X'00',?)", id, id, []byte(id))
		exec("INSERT INTO agentrouter_sessions(account_id) VALUES (?)", id)
	}
	if err := db.DB.QueryRow("PRAGMA user_version").Scan(&n); err != nil || n != 12 {
		t.Fatal(n, err)
	}
	if err := db.DB.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
