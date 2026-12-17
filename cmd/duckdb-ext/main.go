// Command duckdb-ext installs DuckDB extensions into a directory, using the
// DuckDB version and platform this module is built with, so the Docker image
// can ship them instead of downloading them at runtime.
//
//	go run ./cmd/duckdb-ext <directory> <extension>...
package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"

	_ "github.com/duckdb/duckdb-go/v2"
)

func main() {
	if len(os.Args) < 3 {
		log.Fatal("usage: duckdb-ext <directory> <extension>...")
	}
	db, err := sql.Open("duckdb", "")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`SET extension_directory = ?`, os.Args[1]); err != nil {
		log.Fatal(err)
	}
	for _, ext := range os.Args[2:] {
		for _, q := range []string{"INSTALL " + ext, "LOAD " + ext} {
			if _, err := db.Exec(q); err != nil {
				log.Fatalf("%s: %v", q, err)
			}
		}
		var version, path string
		if err := db.QueryRow(`SELECT extension_version, install_path FROM duckdb_extensions() WHERE extension_name = ?`, ext).Scan(&version, &path); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("installed %s %s at %s\n", ext, version, path)
	}
}
