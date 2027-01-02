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
	"signplex/internal/outbound"
	"signplex/internal/secret"
)

// SchemaVersion is the database version after all migrations have run.
const SchemaVersion = 29

//go:embed schema.sql
var schema string

//go:embed migrations/002_settings.sql
var settingsMigration string

//go:embed migrations/003_site_icons.sql
var siteIconsMigration string

//go:embed migrations/004_account_last_run.sql
var accountLastRunMigration string

//go:embed migrations/005_site_random_delay.sql
var siteRandomDelayMigration string

//go:embed migrations/006_account_remote_user_id.sql
var accountRemoteUserIDMigration string

//go:embed migrations/008_proxies.sql
var proxiesMigration string

//go:embed migrations/009_sub2api.sql
var sub2apiMigration string

//go:embed migrations/010_anyrouter.sql
var anyrouterMigration string

//go:embed migrations/011_agentrouter.sql
var agentrouterMigration string

//go:embed migrations/012_proxy_locations.sql
var proxyLocationsMigration string

//go:embed migrations/013_anyrouter_credentials.sql
var anyrouterCredentialsMigration string

//go:embed migrations/014_account_balances.sql
var accountBalancesMigration string

//go:embed migrations/015_checkin_balances.sql
var checkinBalancesMigration string

//go:embed migrations/016_newapi_checkin.sql
var newAPICheckinMigration string

//go:embed migrations/017_verification_platforms.sql
var verificationPlatformsMigration string

//go:embed migrations/018_verification_tasks.sql
var verificationTasksMigration string

//go:embed migrations/019_custom_http.sql
var customHTTPMigration string

//go:embed migrations/020_notifications.sql
var notificationsMigration string

//go:embed migrations/021_run_ids.sql
var runIDsMigration string

//go:embed migrations/022_history_cleanup.sql
var historyCleanupMigration string

//go:embed migrations/023_anyrouter_access_token.sql
var anyrouterAccessTokenMigration string

//go:embed migrations/024_custom_http_retries.sql
var customHTTPRetriesMigration string

//go:embed migrations/025_cloudflare_solver.sql
var cloudflareSolverMigration string

//go:embed migrations/026_notification_history.sql
var notificationHistoryMigration string

//go:embed migrations/027_history_indexes.sql
var historyIndexesMigration string

//go:embed migrations/028_verification_instances.sql
var verificationInstancesMigration string

//go:embed migrations/029_delivery_cleanup.sql
var deliveryCleanupMigration string

type Store struct {
	DB          *sql.DB
	ReadDB      *sql.DB
	Vault       *secret.Vault
	Now         func() time.Time
	ProxyRoutes outbound.RoutePool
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
		return nil, fmt.Errorf("打开数据库失败，请检查数据目录: %w", err)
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
	if fresh {
		if !initialize {
			return nil, errors.New("数据库尚未初始化")
		}
		if _, err = tx.ExecContext(ctx, schema); err != nil {
			return nil, err
		}
		version = 1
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
	switch version {
	case 1:
		if _, err = tx.ExecContext(ctx, settingsMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 2:
		if _, err = tx.ExecContext(ctx, siteIconsMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 3:
		if _, err = tx.ExecContext(ctx, accountLastRunMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 4:
		if _, err = tx.ExecContext(ctx, siteRandomDelayMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 5:
		if _, err = tx.ExecContext(ctx, accountRemoteUserIDMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 6, 7:
		if _, err = tx.ExecContext(ctx, proxiesMigration); err != nil {
			return nil, err
		}
		if version == 7 {
			if err = migrateProxyPools(ctx, tx, vault); err != nil {
				return nil, fmt.Errorf("迁移代理配置失败: %w", err)
			}
		}
		fallthrough
	case 8:
		if _, err = tx.ExecContext(ctx, sub2apiMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 9:
		if _, err = tx.ExecContext(ctx, anyrouterMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 10:
		if _, err = tx.ExecContext(ctx, agentrouterMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 11:
		if _, err = tx.ExecContext(ctx, proxyLocationsMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 12:
		if _, err = tx.ExecContext(ctx, anyrouterCredentialsMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 13:
		if _, err = tx.ExecContext(ctx, accountBalancesMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 14:
		if _, err = tx.ExecContext(ctx, checkinBalancesMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 15:
		if _, err = tx.ExecContext(ctx, newAPICheckinMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 16:
		if _, err = tx.ExecContext(ctx, verificationPlatformsMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 17:
		if _, err = tx.ExecContext(ctx, verificationTasksMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 18:
		if _, err = tx.ExecContext(ctx, customHTTPMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 19:
		if _, err = tx.ExecContext(ctx, notificationsMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 20:
		if _, err = tx.ExecContext(ctx, runIDsMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 21:
		if _, err = tx.ExecContext(ctx, historyCleanupMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 22:
		if _, err = tx.ExecContext(ctx, anyrouterAccessTokenMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 23:
		if _, err = tx.ExecContext(ctx, customHTTPRetriesMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 24:
		if _, err = tx.ExecContext(ctx, cloudflareSolverMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 25:
		if _, err = tx.ExecContext(ctx, notificationHistoryMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 26:
		if _, err = tx.ExecContext(ctx, historyIndexesMigration); err != nil {
			return nil, err
		}
		fallthrough
	case 27:
		if _, err = tx.ExecContext(ctx, verificationInstancesMigration); err != nil {
			return nil, fmt.Errorf("初始化验证平台失败: %w", err)
		}
		fallthrough
	case 28:
		if _, err = tx.ExecContext(ctx, deliveryCleanupMigration); err != nil {
			return nil, err
		}
		fallthrough
	case SchemaVersion:
	default:
		return nil, fmt.Errorf("未支持的数据库版本 %d", version)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	readQuery := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "query_only(1)"}}
	readURL := url.URL{Scheme: "file", Path: path, RawQuery: readQuery.Encode()}
	readDB, err := sql.Open("sqlite", readURL.String())
	if err != nil {
		return nil, err
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)
	if err = readDB.PingContext(ctx); err != nil {
		readDB.Close()
		return nil, err
	}
	ok = true
	return &Store{DB: db, ReadDB: readDB, Vault: vault, Now: time.Now}, nil
}

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.ProxyRoutes.Close()
	var err error
	if s.ReadDB != nil {
		err = errors.Join(err, s.ReadDB.Close())
	}
	if s.DB != nil {
		err = errors.Join(err, s.DB.Close())
	}
	return err
}

func (s *Store) readPool() *sql.DB {
	if s != nil && s.ReadDB != nil {
		return s.ReadDB
	}
	return s.DB
}

func (s *Store) Reader() Queryer {
	return s.readPool()
}

func (s *Store) Read(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.readPool().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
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
