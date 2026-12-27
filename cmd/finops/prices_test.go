package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPricesRejectsMissingMetersAndExistingFiles(t *testing.T) {
	dir := t.TempDir()
	input, out := filepath.Join(dir, "inventory.json"), filepath.Join(dir, "rates.json")
	data := `{"source":"fixture","asOf":"2026-01-01T00:00:00Z","resources":[{"id":"private","cloud":"aws","account":"account","kind":"VM","state":"running","class":"m5.large/spot/Linux/UNIX","location":"us-east-1"}]}`
	if err := os.WriteFile(input, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	run := func() (string, error) {
		var stderr bytes.Buffer
		c := pricesCmd()
		c.SetArgs([]string{"--inventory", input, "--out", out})
		c.SetErr(&stderr)
		c.SilenceUsage = true
		err := c.Execute()
		return stderr.String(), err
	}
	if msg, err := run(); err == nil || !strings.Contains(msg, "Unpriced") || strings.Contains(msg, "private") {
		t.Fatal(msg, err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("unexpected output", err)
	}
	if err := os.WriteFile(out, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "new output path") {
		t.Fatal("expected file protection", err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "keep" {
		t.Fatal("file overwritten")
	}
}
