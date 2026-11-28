package store

import (
	"context"
	"database/sql"
	"fmt"

	"signplex/internal/secret"
)

// The first stored node keeps the pool's ID and name, so all explicit
// references still point to one proxy and NULL account references still inherit.
func migrateProxyPools(ctx context.Context, tx *sql.Tx, vault *secret.Vault) error {
	if err := copyProxyNodes(ctx, tx, vault); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sites SET proxy_id=proxy_pool_id WHERE proxy_pool_id IS NOT NULL;
		UPDATE accounts SET proxy_id=proxy_pool_id WHERE proxy_pool_id IS NOT NULL;
		UPDATE site_icons SET refresh_at=0 WHERE site_id IN (SELECT id FROM sites WHERE proxy_id IS NOT NULL);
		ALTER TABLE sites DROP COLUMN proxy_pool_id;
		ALTER TABLE accounts DROP COLUMN proxy_pool_id;
		DROP TABLE proxy_nodes;
		DROP TABLE proxy_pools;`)
	return err
}

func copyProxyNodes(ctx context.Context, tx *sql.Tx, vault *secret.Vault) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.name,p.revision,n.id,n.address,n.authenticated,n.endpoint_box
		FROM proxy_pools p JOIN proxy_nodes n ON n.pool_id=p.id ORDER BY p.id,n.rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var previousPool string
	var suffix int
	for rows.Next() {
		var poolID, poolName, nodeID, address string
		var revision int
		var authenticated bool
		var box []byte
		if err := rows.Scan(&poolID, &poolName, &revision, &nodeID, &address, &authenticated, &box); err != nil {
			return err
		}
		endpoint, err := vault.Token("proxy/"+poolID, nodeID, box)
		if err != nil {
			return err
		}
		id, name := poolID, poolName
		if poolID != previousPool {
			previousPool, suffix = poolID, 1
		} else {
			id, revision = secret.ID(), 1
			for {
				suffix++
				name = fmt.Sprintf("%s (%d)", poolName, suffix)
				// Reserve existing pool names even if we have yet to visit them.
				var used bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM proxy_pools WHERE name=?)
					OR EXISTS(SELECT 1 FROM proxies WHERE name=?)`, name, name).Scan(&used); err != nil {
					return err
				}
				if !used {
					break
				}
			}
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO proxies(id,name,revision,address,authenticated,endpoint_box)
			VALUES (?,?,?,?,?,?)`, id, name, revision, address, authenticated, vault.SealProxy(id, endpoint)); err != nil {
			return err
		}
	}
	return rows.Err()
}
