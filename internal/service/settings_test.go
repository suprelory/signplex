package service

import (
	"testing"

	"signplex/internal/store"
)

func TestV1SettingsMigrationPreservesAccount(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, dir, "", true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	c := Config{Store: db}
	site, err := c.AddSite(ctx, "original", "https://example.invalid", "UTC", "0 8 * * *", 0, false, "")
	if err != nil {
		t.Fatal(err)
	}
	account, err := c.CreateAccount(ctx, site.ID, "first", "", 0, "", AccountTokens{Token: "fixture-token"})
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the v0.0.1 schema with its existing data and matching master key.
	if _, err = db.DB.Exec(`DROP TRIGGER notification_run_result;
DROP INDEX runs_by_state_day;
ALTER TABLE runs DROP COLUMN execution_count; ALTER TABLE runs DROP COLUMN retry_not_before;
ALTER TABLE attempts DROP COLUMN execution_no; ALTER TABLE attempts DROP COLUMN trigger_mode; ALTER TABLE attempts DROP COLUMN config_revision; ALTER TABLE attempts DROP COLUMN request_config; ALTER TABLE attempts DROP COLUMN network_cause;
DROP TABLE history_cleanup_items; DROP TABLE history_cleanup_jobs; DROP TABLE history_cleanup_settings; DROP INDEX runs_cleanup_date;
DROP TRIGGER remember_run_id; ALTER TABLE settings DROP COLUMN last_run_id;
DROP TABLE notification_delivery_attempts; DROP TABLE notification_deliveries; DROP TABLE notification_run_changes;
DROP TABLE notification_batch_targets; DROP TABLE notification_batch_members; DROP TABLE notification_batches;
DROP TABLE notification_channels; DROP TABLE notification_rate_limits;
DROP TRIGGER balance_proxy_changed; DROP TRIGGER balance_site_proxy_changed; DROP TRIGGER balance_account_changed;
		DROP TABLE custom_http_checkin_configs; ALTER TABLE accounts DROP COLUMN custom_credential_fields; ALTER TABLE attempts DROP COLUMN method;
DROP TABLE account_balances; ALTER TABLE accounts DROP COLUMN balance_revision;
		DROP TABLE verification_tasks; DROP TABLE verification_platforms; ALTER TABLE attempts DROP COLUMN response_detail; ALTER TABLE runs DROP COLUMN receipt_quota;
		DROP TABLE proxy_locations; DROP TABLE agentrouter_sessions; DROP TABLE anyrouter_sessions;
		ALTER TABLE attempts DROP COLUMN challenge; ALTER TABLE attempts DROP COLUMN endpoint; ALTER TABLE runs DROP COLUMN reward_source;
		DROP TABLE sub2api_sessions; DROP TABLE sub2api_checkin_configs;
		ALTER TABLE runs DROP COLUMN verify_config; ALTER TABLE runs DROP COLUMN submit_ack; ALTER TABLE runs DROP COLUMN reward_value;
		ALTER TABLE accounts DROP COLUMN proxy_id; ALTER TABLE sites DROP COLUMN proxy_id;
		DROP TABLE proxies; ALTER TABLE accounts DROP COLUMN remote_user_id;
		ALTER TABLE accounts DROP COLUMN next_scheduled_at; ALTER TABLE sites DROP COLUMN random_delay_minutes;
		DROP TRIGGER account_attempt_started; ALTER TABLE accounts DROP COLUMN last_run_at;
		DROP TABLE site_icons; DROP TABLE settings; PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
	run, err := db.DB.Exec(`INSERT INTO runs(account_id,target_day,timezone,first_trigger,state,created_at,updated_at)
		VALUES (?,'2024-02-01','UTC','manual','confirmed',1706745600,1706745670)`, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	runID, err := run.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.DB.Exec(`INSERT INTO attempts(run_id,step,credential_version,started_at)
		VALUES (?,'submit',1,1706745600),(?,'verify',1,1706745660)`, runID, runID); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := store.Open(ctx, dir, "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	c = Config{Store: upgraded}
	platforms, err := c.VerificationPlatforms(ctx)
	if err != nil || len(platforms) != 3 {
		t.Fatal("invalid default verification settings after upgrade", err)
	}
	for _, p := range platforms {
		if p.Enabled || p.HasAPIKey || p.BaseURL != "" {
			t.Fatal("invalid default verification settings after upgrade", p)
		}
	}
	if ua, err := c.UserAgent(ctx); err != nil || ua != DefaultUserAgent {
		t.Fatalf("upgraded User-Agent = %q, error %v", ua, err)
	}
	existing, err := AccountInSite(ctx, c.DB, site.ID, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cred, err := c.Credential(existing); err != nil || cred.Token != "fixture-token" || cred.UserID != 0 || existing.Version != account.Version {
		t.Fatal("existing account credential did not survive upgrade")
	}
	if existing.LastRunAt == nil || *existing.LastRunAt != 1706745660 {
		t.Fatalf("last historical attempt was not restored: %v", existing.LastRunAt)
	}
	original, err := SiteByID(ctx, c.DB, site.ID)
	if err != nil || original.ProxyID != "" || existing.ProxyID != "" || original.RandomDelayMinutes != 0 || existing.nextScheduledAt == nil || existing.NextDue == nil ||
		*existing.nextScheduledAt != *account.NextDue || *existing.NextDue != *account.NextDue {
		t.Fatal("upgrade changed the existing fixed schedule")
	}
}
