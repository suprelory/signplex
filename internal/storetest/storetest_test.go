package storetest

import (
	"testing"

	"signplex/internal/store"
)

func TestOpenClonesMigratedTemplateAndReopensExisting(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := s.DB.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != store.SchemaVersion {
		t.Fatalf("user_version = %d, want %d", version, store.SchemaVersion)
	}
	if _, err := s.DB.ExecContext(t.Context(), "UPDATE settings SET user_agent='TemplateTest/1.0' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening the same directory preserves existing data.
	reopened, err := Open(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var ua string
	if err := reopened.DB.QueryRowContext(t.Context(), "SELECT user_agent FROM settings WHERE id=1").Scan(&ua); err != nil {
		t.Fatal(err)
	}
	if ua != "TemplateTest/1.0" {
		t.Fatalf("reopened user_agent = %q, want TemplateTest/1.0", ua)
	}

	// A second temp directory gets an isolated clean copy.
	otherDir := t.TempDir()
	other, err := Open(t, otherDir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var otherUA *string
	if err := other.DB.QueryRowContext(t.Context(), "SELECT user_agent FROM settings WHERE id=1").Scan(&otherUA); err != nil {
		t.Fatal(err)
	}
	if otherUA != nil {
		t.Fatalf("isolated copy leaked state: %q", *otherUA)
	}

	// Standard store.Open can reopen a template-initialized directory cleanly.
	peer, err := store.Open(t.Context(), otherDir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
}
