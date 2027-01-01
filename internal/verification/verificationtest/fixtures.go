// Package verificationtest provides HTTP fixtures only for tests.
package verificationtest

import (
	"database/sql"
	_ "embed"
	"testing"
)

const (
	CloudflareSolver = "cloudflare-solver"
	PigeonW          = "pigeonw"
	SolverQ          = "solverq"
)

//go:embed fixtures.json
var Fixtures string

func Install(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `INSERT OR IGNORE INTO verification_platforms(provider,name,sort_order,base_url,config)
	SELECT value->>'provider',value->>'name',key,value->>'base_url',value->'config' FROM json_each(?)`, Fixtures)
	if err != nil {
		t.Fatal(err)
	}
}
