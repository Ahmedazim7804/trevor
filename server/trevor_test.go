package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
)

const visitMs = 1700000000123

func writeFixture(t *testing.T, name string, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestSameVisitFromEverySourceIsStoredOnce(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &app{db: db, dir: dir}
	if _, err := db.Exec("INSERT INTO devices (name, created_at) VALUES ('d', 0)"); err != nil {
		t.Fatal(err)
	}

	chromeTime := int64(visitMs*1000 + 11644473600000000)
	chrome := writeFixture(t, "History",
		"CREATE TABLE urls (id INTEGER PRIMARY KEY, url TEXT, title TEXT)",
		"CREATE TABLE visits (id INTEGER PRIMARY KEY, url INTEGER, visit_time INTEGER, transition INTEGER, originator_cache_guid TEXT)",
		"INSERT INTO urls VALUES (1, 'https://example.com/a', 'A'), (2, 'https://example.com/frame', 'F'), (3, 'ftp://example.com/x', 'X'), (4, 'https://example.com/synced', 'S')",
		"INSERT INTO visits VALUES (1, 1, "+itoa(chromeTime)+", 805306368, ''), (2, 2, "+itoa(chromeTime+1000)+", 3, ''), (3, 3, "+itoa(chromeTime+2000)+", 0, ''), (4, 4, "+itoa(chromeTime+3000)+", 0, 'other-device')",
	)
	res, err := a.importFile(context.Background(), chrome, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 1 {
		t.Fatalf("chrome import added %d rows, want 1 (subframe, non-http and synced rows must be skipped)", res.Added)
	}

	firefox := writeFixture(t, "places.sqlite",
		"CREATE TABLE moz_places (id INTEGER PRIMARY KEY, url TEXT, title TEXT)",
		"CREATE TABLE moz_historyvisits (id INTEGER PRIMARY KEY, place_id INTEGER, visit_date INTEGER, visit_type INTEGER)",
		"INSERT INTO moz_places VALUES (1, 'https://example.com/a', 'A')",
		"INSERT INTO moz_historyvisits VALUES (1, 1, "+itoa(visitMs*1000+456)+", 1)",
	)
	res, err = a.importFile(context.Background(), firefox, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res.Added != 0 {
		t.Fatalf("firefox import of the same visit added %d rows, want 0", res.Added)
	}

	push, err := a.storeVisits(1, []pushedVisit{{URL: "https://example.com/a", Title: "A", VisitedAt: visitMs}})
	if err != nil {
		t.Fatal(err)
	}
	if push.Inserted != 0 {
		t.Fatalf("extension push of the same visit inserted %d rows, want 0", push.Inserted)
	}

	var n int
	db.QueryRow("SELECT count(*) FROM visits").Scan(&n)
	if n != 1 {
		t.Fatalf("visits table has %d rows, want 1", n)
	}
}

func TestParseTermsQuotesAndSplits(t *testing.T) {
	match, short := parseTerms(`github.com/fo "x" ab`)
	if match != `"github.com/fo" """x"""` {
		t.Fatalf("match = %s", match)
	}
	if len(short) != 1 || short[0] != "ab" {
		t.Fatalf("short = %v", short)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
