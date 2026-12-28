package store

import (
	"bytes"
	"database/sql"
	_ "embed"
	"path/filepath"
	"strings"
	"testing"

	"signplex/internal/secret"
)

//go:embed migrations/007_proxy_pools.sql
var legacyProxyPoolsMigration string

func TestMigrateProxyPools(t *testing.T) {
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
	exec(strings.Join([]string{schema, settingsMigration, siteIconsMigration, accountLastRunMigration,
		siteRandomDelayMigration, accountRemoteUserIDMigration, legacyProxyPoolsMigration}, "\n"))
	exec("INSERT INTO key_check(value) VALUES (?)", vault.Check())
	exec("INSERT INTO proxy_pools(id,name,revision) VALUES ('pool-a','Office',4),('pool-b','Office (2)',1)")
	nodes := []struct{ pool, node, endpoint, address, wantName string }{
		{"pool-a", "node-z", "http://user:pw@one.test:80", "http://one.test:80", "Office"},
		{"pool-a", "node-a", "socks5h://other:p%40ss@two.test:1080", "socks5h://two.test:1080", "Office (3)"},
		{"pool-b", "node-b", "https://three.test:443", "https://three.test:443", "Office (2)"},
	}
	for _, n := range nodes {
		exec("INSERT INTO proxy_nodes(id,pool_id,address,authenticated,endpoint_box) VALUES (?,?,?,?,?)",
			n.node, n.pool, n.address, n.address != n.endpoint, vault.Seal("proxy/"+n.pool, n.node, n.endpoint))
	}
	exec(`INSERT INTO sites(id,name,base_url,timezone,default_cron,proxy_pool_id)
		VALUES ('site','site','https://site.test','UTC','0 8 * * *','pool-a')`)
	exec(`INSERT INTO accounts(id,site_id,name,token_box,token_fingerprint,proxy_pool_id)
		VALUES ('inherit','site','one',x'01',x'01',NULL),('override','site','two',x'02',x'02','pool-b')`)
	exec("INSERT INTO site_icons(site_id,base_url,content_type,refresh_at) VALUES ('site','https://site.test','',12345)")

	// If a later node cannot be decrypted, the first copy and schema change must also roll back.
	last := nodes[len(nodes)-1]
	exec("UPDATE proxy_nodes SET endpoint_box=x'00' WHERE id=?", last.node)
	if s, err := Open(ctx, dir, "", false); err == nil {
		s.Close()
		t.Fatal("upgrade succeeded with a corrupt credential")
	}
	var version, tables int
	if err := legacy.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 7 {
		t.Fatalf("failed migration left version %d: %v", version, err)
	}
	if err := legacy.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_schema WHERE name='proxies'").Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("failed migration left a new proxy table: %v", err)
	}
	exec("UPDATE proxy_nodes SET endpoint_box=? WHERE id=?", vault.Seal("proxy/"+last.pool, last.node, last.endpoint), last.node)

	s, err := Open(ctx, dir, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, n := range nodes {
		var id, address string
		var box []byte
		var authenticated bool
		if err := s.DB.QueryRowContext(ctx, "SELECT id,address,authenticated,endpoint_box FROM proxies WHERE name=?", n.wantName).
			Scan(&id, &address, &authenticated, &box); err != nil {
			t.Fatal(err)
		}
		endpoint, err := s.Vault.ProxyURL(id, box)
		if err != nil || address != n.address || authenticated != (n.endpoint != n.address) || endpoint != n.endpoint || bytes.Contains(box, []byte(n.endpoint)) {
			t.Errorf("node %s lost its address or credentials", n.node)
		}
		if (n.node == "node-z" || n.node == "node-b") && id != n.pool {
			t.Errorf("first node of pool %s did not keep its ID", n.pool)
		}
	}
	var siteID, overrideID string
	var inherited sql.NullString
	var refreshAt, count int
	err = s.DB.QueryRowContext(ctx, `SELECT s.proxy_id,a.proxy_id,b.proxy_id,i.refresh_at,(SELECT COUNT(*) FROM proxies)
		FROM sites s JOIN accounts a ON a.id='inherit' JOIN accounts b ON b.id='override'
		JOIN site_icons i ON i.site_id=s.id WHERE s.id='site'`).Scan(&siteID, &inherited, &overrideID, &refreshAt, &count)
	if err != nil || siteID != "pool-a" || inherited.Valid || overrideID != "pool-b" || refreshAt != 0 || count != len(nodes) {
		t.Fatalf("unexpected upgraded references or node count: %v, %v, %v, %v, %v, %v", siteID, inherited, overrideID, refreshAt, count, err)
	}
	if err := s.DB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
		t.Fatalf("upgrade finished with version %d: %v", version, err)
	}
}
