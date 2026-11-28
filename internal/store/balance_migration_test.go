package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

func TestCheckinBalanceUpgradePreservesTrustedReadings(t *testing.T) {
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
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := old.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration,
		accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration,
		proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration}, "\n"))
	exec("INSERT INTO key_check VALUES (?)", key.Check())
	for _, kind := range []string{"new-api", "agentrouter"} {
		exec("INSERT INTO sites(id,name,kind,base_url,timezone,default_cron) VALUES(?,?,?,?,'UTC','0 8 * * *')", kind, kind, kind, "https://"+kind+".example")
	}
	for _, id := range []string{"current", "replaced", "agent"} {
		kind := "new-api"
		if id == "agent" {
			kind = "agentrouter"
		}
		exec("INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,credential_version,balance_revision) VALUES(?,?,?,X'00',?,2,5)", id, kind, id, []byte(id))
	}
	exec(`INSERT INTO account_balances VALUES ('current',5,0,'0.000000','',123,'remote_unavailable',0), ('replaced',4,15,'1.50','',456,'',456000);
 INSERT INTO agentrouter_sessions(account_id,balance_quota,balance_usd,balance_rate_source,balance_at) VALUES ('agent',750000,'1.500000','site',789)`)
	db, err := Open(t.Context(), dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	var n int
	if err := db.DB.QueryRow("SELECT count(*) FROM account_balances").Scan(&n); err != nil || n != 2 {
		t.Fatal("invalidated balances survived the upgrade", n, err)
	}
	for _, tc := range []struct {
		id, usd, reason string
		at              int
	}{{"current", "0.000000", "remote_unavailable", 123}, {"agent", "1.500000", "", 789}} {
		var usd, reason string
		var version, attempt, at int
		err := db.DB.QueryRow("SELECT credential_version,attempt_id,usd,balance_at,reason FROM account_balances WHERE account_id=?", tc.id).Scan(&version, &attempt, &usd, &at, &reason)
		if err != nil || version != 2 || attempt != 0 || usd != tc.usd || at != tc.at || reason != tc.reason {
			t.Fatal("lost balance provenance", tc, version, attempt, usd, at, reason, err)
		}
	}
}
