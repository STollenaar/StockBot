package database

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// A read-only DuckDB server for outside tools, using DuckDB's quack
// protocol. Only one process can hold the database file (a second one can't
// even open it read-only while the bot runs), so the bot itself serves it:
// clients attach over the network and see the live data.
//
// Quack has no read-only mode: a client may run any SQL the bot's own
// connection could. quackReadOnlyMacro is the authorization hook that
// narrows it to reads. DuckDB calls it with each query a client sends and
// rejects the query unless it returns true.

// quackExtensions are the extensions the server needs. The Dockerfile
// installs the same list.
var quackExtensions = []string{"quack", "httpfs"}

// quackAuthzName is the authorization macro's name.
const quackAuthzName = "sb_quack_read_only"

// quackReadOnlyMacro admits a client query only when it is
//   - bare transaction control (BEGIN, COMMIT, ROLLBACK), which a client
//     sends around its reads, or
//   - one or more SELECT statements, as json_serialize_sql only serializes
//     SELECTs (INSERT, UPDATE, DDL, COPY, SET, ATTACH, INSTALL, PRAGMA and
//     CALL all fail it), that call none of the functions that change state
//     (sequences, checkpoints, the quack server itself) or read outside the
//     database (read_csv and the other file readers, globbing, getenv,
//     secrets, the query() table function), and that don't read a quoted
//     file name as a table (FROM '/etc/passwd').
//
// Anything it can't evaluate counts as rejected. Behind it, the server also
// turns DuckDB's file access off (see StartQuackServer), which stops any
// file read the text checks miss.
const quackReadOnlyMacro = `CREATE OR REPLACE MACRO ` + quackAuthzName + `(sid, query) AS (
  coalesce(
    regexp_full_match(trim(query), '(begin( transaction)?|commit|rollback|abort|end)\s*;?', 'i')
    OR (
      trim(query) <> ''
      AND json_extract_string(json_serialize_sql(query), '$.error') = 'false'
      AND NOT regexp_matches(lower(query),
        '(nextval|setval|currval|quack_\w*|read_\w*|\w*_scan|query|query_table|glob|sniff_csv|parquet_\w*|getenv|checkpoint|force_checkpoint|enable_\w*|disable_\w*|duckdb_secrets|which_secret|load_\w*|install_\w*)\s*\(')
      AND NOT regexp_matches(query, '(from|join)\s+''', 'i')
    ),
    false))`

// QuackConfig is where and how the read-only server listens.
type QuackConfig struct {
	Listen       string // quack URI, e.g. quack:localhost:9494 or quack:0.0.0.0:9494
	Token        string // shared secret clients pass as TOKEN; at least 16 characters
	DisableSSL   bool   // serve plain HTTP on a non-local address (behind a TLS proxy or a port-forward)
	ExtensionDir string // where the quack extension is installed; "" for DuckDB's default
	// AllowWrites drops the read-only filter: whoever holds the token can
	// run any SQL against the database (inserts, updates, DDL), for one-off
	// imports. File access stays off, so no query can touch a file, attach
	// another database or load an extension. Off unless asked for; the
	// read-only filter is reinstalled on every start.
	AllowWrites bool
}

// quackWriteAuthz admits every query: write mode's only checks are the
// token and the disabled file access.
const quackWriteAuthz = "quack_nop_authorization"

// StartQuackServer loads the quack extension, installs the read-only
// authorization hook and then starts listening, in that order, so no client
// ever connects without the hook. The server runs in the background of this
// process until it exits.
func StartQuackServer(c QuackConfig) error {
	if duckdbClient == nil {
		return fmt.Errorf("no database")
	}
	if len(c.Token) < 16 {
		return fmt.Errorf("QUACK_TOKEN must be at least 16 characters")
	}
	if !strings.HasPrefix(c.Listen, "quack:") {
		return fmt.Errorf("QUACK_LISTEN must be a quack URI such as quack:0.0.0.0:9494, got %q", c.Listen)
	}
	if c.ExtensionDir != "" {
		if _, err := duckdbClient.Exec(`SET GLOBAL extension_directory = ?`, c.ExtensionDir); err != nil {
			return fmt.Errorf("extension directory: %w", err)
		}
	}
	// quack, and httpfs for the crypto it needs to serve.
	for _, ext := range quackExtensions {
		if _, err := duckdbClient.Exec(`LOAD ` + ext); err != nil {
			// Outside the Docker image (which ships them) fetch them once.
			if _, ierr := duckdbClient.Exec(`INSTALL ` + ext); ierr != nil {
				return fmt.Errorf("load %s: %w; install: %w", ext, err, ierr)
			}
			if _, err := duckdbClient.Exec(`LOAD ` + ext); err != nil {
				return fmt.Errorf("load %s: %w", ext, err)
			}
		}
	}
	// The server keeps its generated TLS key and certificate under DuckDB's
	// home directory. Use a folder next to the database: writable, and kept
	// across restarts, so the certificate's fingerprint (which clients can
	// pin) stays the same.
	home := filepath.Join(filepath.Dir(dbPath), "quack")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("home directory: %w", err)
	}
	if _, err := duckdbClient.Exec(`SET GLOBAL home_directory = ?`, home); err != nil {
		return fmt.Errorf("home directory: %w", err)
	}
	// Always (re)create the read-only macro, so a write-mode session that
	// replaced it is undone on the next read-only start.
	if _, err := duckdbClient.Exec(quackReadOnlyMacro); err != nil {
		return fmt.Errorf("read-only macro: %w", err)
	}
	authz := quackAuthzName
	if c.AllowWrites {
		authz = quackWriteAuthz
	}
	if _, err := duckdbClient.Exec(`SET GLOBAL quack_authorization_function = '` + authz + `'`); err != nil {
		return fmt.Errorf("authorization hook: %w", err)
	}
	var set string
	if err := duckdbClient.QueryRow(`SELECT current_setting('quack_authorization_function')`).Scan(&set); err != nil {
		return fmt.Errorf("authorization hook not in place: %w; not serving", err)
	}
	if set != authz {
		return fmt.Errorf("authorization hook not in place (%q); not serving", set)
	}

	args := []any{c.Listen, c.Token}
	opts := ", token = ?"
	if !quackLocal(c.Listen) {
		opts += ", allow_other_hostname = true"
	}
	if c.DisableSSL {
		opts += ", disable_ssl = true"
	}
	var uri, url, tok any
	if err := duckdbClient.QueryRow(`SELECT * FROM quack_serve(?`+opts+`)`, args...).Scan(&uri, &url, &tok); err != nil {
		return fmt.Errorf("quack_serve: %w", err)
	}
	// Starting the server reads DuckDB's secrets directory, so file access
	// goes off only now. Off, no query in this process can read or write a
	// file other than the database itself and its spill directory: the bot
	// doesn't need to, and a client query that slipped past the macro can't.
	// It can't be turned back on while the process runs.
	if err := lockFileAccess(); err != nil {
		_, _ = duckdbClient.Exec(`CALL quack_stop(?)`, c.Listen)
		return fmt.Errorf("turning file access off: %w; server stopped", err)
	}
	if c.AllowWrites {
		slog.Warn(fmt.Sprintf("db: quack server on %v (%v) ACCEPTS WRITES (QUACK_ALLOW_WRITES): anyone with the token can change or drop data; turn it off after the import", uri, url))
	} else {
		slog.Info(fmt.Sprintf("db: read-only quack server on %v (%v)", uri, url))
	}
	logQuackServers()
	return nil
}

// logQuackServers logs what quack_server_list reports (TLS details such as
// the certificate fingerprint clients can pin).
func logQuackServers() {
	rows, err := duckdbClient.Query(`SELECT * FROM quack_server_list()`)
	if err != nil {
		slog.Error("db: quack server list", slog.Any("err", err))
		return
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if rows.Scan(ptrs...) != nil {
			continue
		}
		var sb strings.Builder
		for i, c := range cols {
			fmt.Fprintf(&sb, " %s=%v", c, vals[i])
		}
		slog.Info("db: quack server:" + sb.String())
	}
	if err := rows.Err(); err != nil {
		slog.Error("db: quack server list", slog.Any("err", err))
	}
}

// lockFileAccess turns DuckDB's file system access off for the rest of the
// process, keeping the spill directory usable for large queries.
func lockFileAccess() error {
	var tmp string
	if err := duckdbClient.QueryRow(`SELECT current_setting('temp_directory')`).Scan(&tmp); err != nil {
		return err
	}
	if tmp != "" {
		if _, err := duckdbClient.Exec(`SET GLOBAL allowed_directories = [?]`, tmp); err != nil {
			return fmt.Errorf("allowed_directories: %w", err)
		}
	}
	if _, err := duckdbClient.Exec(`SET GLOBAL enable_external_access = false`); err != nil {
		return err
	}
	var on bool
	if err := duckdbClient.QueryRow(`SELECT current_setting('enable_external_access')`).Scan(&on); err != nil {
		return fmt.Errorf("still on: %w", err)
	}
	if on {
		return fmt.Errorf("still on")
	}
	return nil
}

// quackLocal reports whether a quack URI listens on the loopback interface
// only.
func quackLocal(uri string) bool {
	host := strings.TrimPrefix(strings.TrimPrefix(uri, "quack:"), "//")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
