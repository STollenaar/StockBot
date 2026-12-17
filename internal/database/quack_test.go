package database

import (
	"database/sql"
	"testing"
)

// The read-only filter runs on DuckDB's own parser (json_serialize_sql), so
// it is tested against the real engine; no quack server is needed. The
// package opens the real database on import, so run the tests with
// DUCKDB_PATH pointing at a scratch directory.
func TestQuackReadOnlyFilter(t *testing.T) {
	db, err := sql.Open("duckdb", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(quackReadOnlyMacro); err != nil {
		t.Fatal(err)
	}
	allowed := func(q string) bool {
		t.Helper()
		var ok bool
		if err := db.QueryRow(`SELECT `+quackAuthzName+`('test', ?)`, q).Scan(&ok); err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		return ok
	}
	for _, q := range []string{
		`SELECT count(*) FROM portfolios`,
		`FROM watchlists LIMIT 1`,
		`select * from portfolios where symbol = 'NVDA' order by symbol desc`,
		`WITH x AS (SELECT 1 AS a) SELECT * FROM x`,
		`SELECT symbol, '{"a":1}'::JSON->>'$.a' FROM portfolios`,
		`SELECT p.symbol, s.close FROM portfolios p JOIN stock_prices s ON s.symbol = p.symbol`,
		`SELECT 1; SELECT 2`,
		`SELECT 'it''s fine' AS s`,
		`SELECT strftime(date, '%Y-%m-%d') FROM stock_prices`,
		`SELECT * FROM duckdb_tables()`,
		`BEGIN TRANSACTION`, `BEGIN`, `commit`, `ROLLBACK;`,
	} {
		if !allowed(q) {
			t.Errorf("read rejected: %s", q)
		}
	}
	for _, q := range []string{
		`INSERT INTO portfolios VALUES (1)`,
		`WITH x AS (SELECT 1) INSERT INTO t SELECT * FROM x`,
		`UPDATE portfolios SET qty = 0`,
		`DELETE FROM portfolios`,
		`SELECT 1; DELETE FROM portfolios`,
		`CREATE TABLE t (a INT)`,
		`CREATE TABLE t AS SELECT 1`,
		`CREATE OR REPLACE MACRO ` + quackAuthzName + `(sid, query) AS true`,
		`DROP TABLE portfolios`,
		`ALTER TABLE portfolios ADD COLUMN x INT`,
		`SELECT nextval('portfolios_id_seq')`,
		`SELECT setval('portfolios_id_seq', 1)`,
		`SELECT * FROM read_csv('/etc/passwd')`,
		`SELECT * FROM read_text('/etc/hostname')`,
		`SELECT * FROM '/etc/passwd'`,
		`FROM 'data/config.json'`,
		`SELECT * FROM 'x.parquet' AS p`,
		`SELECT * FROM glob('/data/*')`,
		`SELECT getenv('DISCORD_TOKEN')`,
		`SELECT * FROM duckdb_secrets()`,
		`SELECT * FROM query('DELETE FROM portfolios')`,
		`SELECT * FROM quack_server_list()`,
		`SELECT * FROM quack_stop('quack:localhost')`,
		`CALL quack_stop('quack:localhost')`,
		`COPY portfolios TO '/tmp/out.csv'`,
		`EXPORT DATABASE '/tmp/out'`,
		`ATTACH '/tmp/other.db' AS o`,
		`DETACH qk`,
		`INSTALL httpfs`,
		`LOAD httpfs`,
		`SET GLOBAL quack_authorization_function = 'quack_nop_authorization'`,
		`RESET GLOBAL quack_authorization_function`,
		`PRAGMA database_size`,
		`CHECKPOINT`,
		`SELECT * FROM checkpoint()`,
		`VACUUM`,
		`EXPLAIN ANALYZE SELECT 1`,
		`BEGIN; DELETE FROM portfolios`,
		``,
		`not sql at all`,
	} {
		if allowed(q) {
			t.Errorf("write or outside access admitted: %s", q)
		}
	}
}

func TestQuackLocal(t *testing.T) {
	for uri, want := range map[string]bool{
		"quack:localhost":      true,
		"quack:localhost:9494": true,
		"quack://127.0.0.1:1":  true,
		"quack:[::1]:9494":     true,
		"quack:0.0.0.0:9494":   false,
		"quack:db.example.com": false,
		"quack:10.0.0.5:9494":  false,
	} {
		if got := quackLocal(uri); got != want {
			t.Errorf("quackLocal(%q) = %v", uri, got)
		}
	}
}
