package storetest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"signplex/internal/store"
)

var (
	templateOnce sync.Once
	templateDB   []byte
	templateKey  []byte
	templateErr  error
)

func loadTemplate() ([]byte, []byte, error) {
	templateOnce.Do(func() {
		dir, err := os.MkdirTemp("", "signplex-store-template-*")
		if err != nil {
			templateErr = err
			return
		}
		defer os.RemoveAll(dir)
		s, err := store.Open(context.Background(), dir, "", true)
		if err != nil {
			templateErr = err
			return
		}
		// Flush WAL and switch to DELETE mode so the initialized schema lives
		// completely inside signplex.db with no -wal/-shm sidecars.
		if s.ReadDB != nil {
			_ = s.ReadDB.Close()
			s.ReadDB = nil
		}
		if _, err = s.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err == nil {
			_, err = s.DB.Exec("PRAGMA journal_mode=DELETE")
		}
		closeErr := s.Close()
		if err != nil {
			templateErr = err
			return
		}
		if closeErr != nil {
			templateErr = closeErr
			return
		}
		templateDB, err = os.ReadFile(filepath.Join(dir, "signplex.db"))
		if err != nil {
			templateErr = err
			return
		}
		templateKey, err = os.ReadFile(filepath.Join(dir, "master.key"))
		if err != nil {
			templateErr = err
			return
		}
	})
	return templateDB, templateKey, templateErr
}

// Open initializes a migrated store in dir by cloning a per-process template
// database so tests avoid replaying every SQLite DDL migration on each case.
// If dir already contains signplex.db, it opens the existing database normally.
func Open(t testing.TB, dir string) (*store.Store, error) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "signplex.db")
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		rawDB, rawKey, err := loadTemplate()
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(dbPath, rawDB, 0600); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, "master.key"), rawKey, 0600); err != nil {
			return nil, err
		}
		return store.Open(t.Context(), dir, "", false)
	}
	return store.Open(t.Context(), dir, "", true)
}
