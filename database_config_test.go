package main

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestDatabaseDSN(t *testing.T) {
	const base = "postgres://boxer@db:5432/boxer?sslmode=disable"
	for _, key := range []string{"DATABASE_URL", "DATABASE_URL_FILE", "DATABASE_PASSWORD", "DATABASE_PASSWORD_FILE"} {
		t.Setenv(key, "")
	}
	t.Setenv("DATABASE_URL", base)
	if got, err := databaseDSN(); err != nil || got != base {
		t.Fatalf("unchanged URL: %v", err)
	}
	const password = "!a@b:c/d?e#f%g+'h\\i"
	file := filepath.Join(t.TempDir(), "db-password")
	if err := os.WriteFile(file, []byte(password+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_PASSWORD", "not-used")
	t.Setenv("DATABASE_PASSWORD_FILE", file)
	dsn, err := databaseDSN()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := u.User.Password()
	if !ok || got != password || u.User.Username() != "boxer" || u.Host != "db:5432" || u.Path != "/boxer" || u.Query().Get("sslmode") != "disable" {
		t.Fatal("connection URL did not preserve password, service address and options")
	}
	for _, bad := range []string{"host=db user=boxer", "postgres://db/boxer", "postgres://boxer:old@db/boxer", base + "&password=old", "not-a-url"} {
		t.Setenv("DATABASE_URL", bad)
		if _, err = databaseDSN(); err == nil {
			t.Error("accepted invalid or conflicting password configuration")
		}
	}
	// Legacy full DSN secrets remain usable without a separate password.
	t.Setenv("DATABASE_PASSWORD", "")
	t.Setenv("DATABASE_PASSWORD_FILE", "")
	legacy := "postgres://boxer:legacy@db:5432/boxer?sslmode=disable"
	if err := os.WriteFile(file, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL_FILE", file)
	if got, err := databaseDSN(); err != nil || got != legacy {
		t.Fatal("legacy DSN secret failed", err)
	}
}
