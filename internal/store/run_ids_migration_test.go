package store

import "testing"

func TestRunIDMigrationPreservesLargestID(t *testing.T) {
	s, err := Open(t.Context(), t.TempDir(), "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	// Recreate the v20 shape, including a gap in the execution history.
	_, err = s.DB.Exec(`DROP TRIGGER remember_run_id;
 ALTER TABLE settings DROP COLUMN last_run_id;
 PRAGMA user_version=20;
 INSERT INTO sites(id,name,base_url,timezone,default_cron) VALUES('site','test','https://test.invalid','UTC','0 8 * * *');
 INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint) VALUES('account','site','test',X'01',X'01');
 INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at)
 VALUES(42,'account','2026-11-29','UTC','manual','signed',1,2);`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec(runIDsMigration); err != nil {
		t.Fatal(err)
	}
	var last int64
	if err := s.DB.QueryRow("SELECT last_run_id FROM settings WHERE id=1").Scan(&last); err != nil || last != 42 {
		t.Fatal("migration did not preserve largest ID", last, err)
	}
	if _, err := s.DB.Exec(`DELETE FROM runs;
 INSERT INTO runs(id,account_id,target_day,timezone,first_trigger,state,created_at,updated_at)
 VALUES((SELECT last_run_id+1 FROM settings WHERE id=1),'account','2026-11-30','UTC','manual','pending',3,3)`); err != nil {
		t.Fatal(err)
	}
	if err := s.DB.QueryRow("SELECT last_run_id FROM settings WHERE id=1").Scan(&last); err != nil || last != 43 {
		t.Fatal("run ID was not advanced", last, err)
	}
}
