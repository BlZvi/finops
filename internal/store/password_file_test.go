package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDatabasePasswordFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "password")
	t.Setenv(DatabaseURLEnv, "postgres://finops@localhost/finops?sslmode=disable")
	t.Setenv(AIDatabaseURLEnv, "postgres://reader:separate@localhost/finops?sslmode=disable")
	t.Setenv(DatabasePasswordFileEnv, file)
	if _, err := poolConfig(DatabaseURLEnv); err == nil {
		t.Fatal("accepted missing secret")
	}
	for _, bad := range []string{"\n", "line1\nline2", "nul\x00"} {
		if err := os.WriteFile(file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := poolConfig(DatabaseURLEnv); err == nil {
			t.Fatal("accepted malformed secret")
		}
	}
	if err := os.WriteFile(file, []byte("test:@value?#\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := poolConfig(DatabaseURLEnv)
	if err != nil || cfg.ConnConfig.Password != "test:@value?#" || cfg.Copy().ConnConfig.Password != "test:@value?#" {
		t.Fatal("password file not applied to both pools", err)
	}
	ro, err := poolConfig(AIDatabaseURLEnv)
	if err != nil || ro.ConnConfig.Password != "separate" {
		t.Fatal("reporting credentials changed", err)
	}
}
