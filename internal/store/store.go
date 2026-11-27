package store

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
	"signplex/internal/secret"
)

//go:embed schema.sql
var schema string

type Store struct {
	DB    *sql.DB
	Vault *secret.Vault
	Now   func() time.Time
}

func Open(ctx context.Context, dir, keyPath string, initialize bool) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if initialize {
		if err = os.MkdirAll(abs, 0700); err != nil {
			return nil, err
		}
	}
	file := filepath.Join(abs, "signplex.db")
	path := filepath.ToSlash(file)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{"mode": {"rw"}, "_txlock": {"immediate"}, "_pragma": {"busy_timeout(5000)", "foreign_keys(1)"}}
	if initialize {
		q.Set("mode", "rwc")
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	if _, err = db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		return nil, fmt.Errorf("打开数据库失败，请检查数据目录或先执行 init: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	fresh := version == 0
	switch {
	case fresh && initialize:
		if _, err = tx.ExecContext(ctx, schema); err != nil {
			return nil, err
		}
	case fresh:
		return nil, errors.New("请先执行 init")
	case version != 1:
		return nil, fmt.Errorf("未支持的数据库版本 %d", version)
	}
	if keyPath == "" {
		keyPath = filepath.Join(abs, "master.key")
	}
	vault, err := secret.Open(keyPath, fresh)
	if err != nil {
		return nil, err
	}
	if fresh {
		_, err = tx.ExecContext(ctx, "INSERT INTO key_check(value) VALUES (?)", vault.Check())
	} else {
		var check []byte
		err = tx.QueryRowContext(ctx, "SELECT value FROM key_check").Scan(&check)
		if err == nil && !bytes.Equal(check, vault.Check()) {
			err = errors.New("主密钥与数据库不匹配，请恢复备份")
		}
	}
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	ok = true
	return &Store{DB: db, Vault: vault, Now: time.Now}, nil
}

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
