package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"signplex/internal/secret"
)

type schemaSnapshot struct {
	objects     []string
	columns     map[string][]string
	indexes     map[string][]string
	foreignKeys map[string][]string
}

func inspectSchema(t *testing.T, db *sql.DB) schemaSnapshot {
	t.Helper()
	ctx := t.Context()
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("user_version = %d, want %d (err=%v)", version, SchemaVersion, err)
	}
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, err=%v", integrity, err)
	}
	rows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("foreign_key_check failed: %v", rows.Err())
	}
	rows.Close()

	snap := schemaSnapshot{
		columns:     make(map[string][]string),
		indexes:     make(map[string][]string),
		foreignKeys: make(map[string][]string),
	}
	objRows, err := db.QueryContext(ctx, `SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_schema
		WHERE name NOT LIKE 'sqlite_%' ORDER BY type,name`)
	if err != nil {
		t.Fatal(err)
	}
	defer objRows.Close()
	var tables []string
	for objRows.Next() {
		var typ, name, tbl, ddl string
		if err := objRows.Scan(&typ, &name, &tbl, &ddl); err != nil {
			t.Fatal(err)
		}
		snap.objects = append(snap.objects, fmt.Sprintf("%s:%s:%s:%s", typ, name, tbl, strings.Join(strings.Fields(ddl), " ")))
		if typ == "table" {
			tables = append(tables, name)
		}
	}
	if err := objRows.Err(); err != nil {
		t.Fatal(err)
	}
	objRows.Close()

	for _, tbl := range tables {
		cols, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%q)", tbl))
		if err != nil {
			t.Fatal(err)
		}
		for cols.Next() {
			var cid, notnull, pk int
			var name, colType string
			var dflt sql.NullString
			if err := cols.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err != nil {
				cols.Close()
				t.Fatal(err)
			}
			snap.columns[tbl] = append(snap.columns[tbl], fmt.Sprintf("%s|%s|%d|%v|%d", name, strings.ToUpper(colType), notnull, dflt, pk))
		}
		cols.Close()

		idxs, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA index_list(%q)", tbl))
		if err != nil {
			t.Fatal(err)
		}
		type idxRow struct {
			name    string
			unique  int
			origin  string
			partial int
		}
		var rawIdxs []idxRow
		for idxs.Next() {
			var seq, unique, partial int
			var idxName, origin string
			if err := idxs.Scan(&seq, &idxName, &unique, &origin, &partial); err != nil {
				idxs.Close()
				t.Fatal(err)
			}
			rawIdxs = append(rawIdxs, idxRow{name: idxName, unique: unique, origin: origin, partial: partial})
		}
		if err := idxs.Err(); err != nil {
			idxs.Close()
			t.Fatal(err)
		}
		idxs.Close()
		for _, idx := range rawIdxs {
			infoRows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA index_info(%q)", idx.name))
			if err != nil {
				t.Fatal(err)
			}
			var idxCols []string
			for infoRows.Next() {
				var seqno, cid int
				var colName sql.NullString
				if err := infoRows.Scan(&seqno, &cid, &colName); err != nil {
					infoRows.Close()
					t.Fatal(err)
				}
				idxCols = append(idxCols, colName.String)
			}
			infoRows.Close()
			snap.indexes[tbl] = append(snap.indexes[tbl], fmt.Sprintf("%s|%d|%s|%d|%s", idx.name, idx.unique, idx.origin, idx.partial, strings.Join(idxCols, ",")))
		}
		slices.Sort(snap.indexes[tbl])

		fks, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA foreign_key_list(%q)", tbl))
		if err != nil {
			t.Fatal(err)
		}
		for fks.Next() {
			var id, seq int
			var refTbl, from, to, onUpdate, onDelete, match string
			if err := fks.Scan(&id, &seq, &refTbl, &from, &to, &onUpdate, &onDelete, &match); err != nil {
				fks.Close()
				t.Fatal(err)
			}
			snap.foreignKeys[tbl] = append(snap.foreignKeys[tbl], fmt.Sprintf("%d|%s|%s->%s|%s|%s", seq, refTbl, from, to, onUpdate, onDelete))
		}
		fks.Close()
		slices.Sort(snap.foreignKeys[tbl])
	}
	return snap
}

func TestSchemaEquivalenceAcrossMigrationsAndConcurrentReads(t *testing.T) {
	ctx := t.Context()
	freshDir := t.TempDir()
	freshStore, err := Open(ctx, freshDir, "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer freshStore.Close()
	want := inspectSchema(t, freshStore.DB)

	v22 := []string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration, proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration, newAPICheckinMigration, verificationPlatformsMigration, verificationTasksMigration, customHTTPMigration, notificationsMigration, runIDsMigration, historyCleanupMigration}
	v26 := append(v22, anyrouterAccessTokenMigration, customHTTPRetriesMigration, cloudflareSolverMigration, notificationHistoryMigration)
	milestones := []struct {
		name  string
		steps []string
	}{
		{"v1", []string{schema}},
		{"v7_proxy_pools", []string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, legacyProxyPoolsMigration}},
		{"v10_anyrouter", []string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration}},
		{"v16_newapi", []string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration, siteRandomDelayMigration, accountRemoteUserIDMigration, proxiesMigration, sub2apiMigration, anyrouterMigration, agentrouterMigration, proxyLocationsMigration, anyrouterCredentialsMigration, accountBalancesMigration, checkinBalancesMigration, newAPICheckinMigration}},
		{"v22_cleanup", v22},
		{"v26_notification_history", v26},
		{"v28_verification_instances", append(v26, historyIndexesMigration, verificationInstancesMigration)},
	}

	for _, m := range milestones {
		t.Run(m.name, func(t *testing.T) {
			dir := t.TempDir()
			vault, err := secret.Open(filepath.Join(dir, "master.key"), true)
			if err != nil {
				t.Fatal(err)
			}
			legacy, err := sql.Open("sqlite", filepath.Join(dir, "signplex.db"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := legacy.ExecContext(ctx, strings.Join(m.steps, "\n")); err != nil {
				legacy.Close()
				t.Fatal(err)
			}
			if _, err := legacy.ExecContext(ctx, "INSERT INTO key_check(value) VALUES (?)", vault.Check()); err != nil {
				legacy.Close()
				t.Fatal(err)
			}
			legacy.Close()

			upgraded, err := Open(ctx, dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			defer upgraded.Close()
			got := inspectSchema(t, upgraded.DB)
			if !slices.Equal(got.objects, want.objects) {
				t.Fatalf("schema objects differ from fresh install:\ngot:  %v\nwant: %v", got.objects, want.objects)
			}
			for tbl, wantCols := range want.columns {
				if !slices.Equal(got.columns[tbl], wantCols) {
					t.Fatalf("table %s columns differ:\ngot:  %v\nwant: %v", tbl, got.columns[tbl], wantCols)
				}
				if !slices.Equal(got.indexes[tbl], want.indexes[tbl]) {
					t.Fatalf("table %s indexes differ:\ngot:  %v\nwant: %v", tbl, got.indexes[tbl], want.indexes[tbl])
				}
				if !slices.Equal(got.foreignKeys[tbl], want.foreignKeys[tbl]) {
					t.Fatalf("table %s foreign keys differ:\ngot:  %v\nwant: %v", tbl, got.foreignKeys[tbl], want.foreignKeys[tbl])
				}
			}
		})
	}

	// Verify read-only pool executes concurrently while a write transaction is open.
	if freshStore.ReadDB == nil {
		t.Fatal("ReadDB was not initialized")
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- freshStore.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "UPDATE settings SET user_agent='ConcurrentTest/1.0' WHERE id=1"); err != nil {
				return err
			}
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	var version int
	err = freshStore.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	})
	close(release)
	if err != nil || version != SchemaVersion {
		t.Fatalf("concurrent read blocked or failed during write: version=%d, err=%v", version, err)
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
}
