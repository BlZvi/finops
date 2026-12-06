package secrets

import (
	"bytes"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func key(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

func TestRoundTrip(t *testing.T) {
	t.Setenv(KeyEnv, key(1))
	s, err := Seal([]byte("hello"))
	if err != nil || !strings.HasPrefix(s, "v1:") {
		t.Fatal(s, err)
	}
	p, err := Open(s)
	if err != nil || string(p) != "hello" {
		t.Fatal(string(p), err)
	}
}

func TestWrongKey(t *testing.T) {
	t.Setenv(KeyEnv, key(1))
	s, _ := Seal([]byte("x"))
	t.Setenv(KeyEnv, key(2))
	if _, err := Open(s); err == nil {
		t.Fatal("expected failure")
	}
}

func TestMissingKey(t *testing.T) {
	t.Setenv(KeyEnv, "")
	if _, err := Seal([]byte("x")); err == nil || err.Error() != "FINOPS_MASTER_KEY not set" {
		t.Fatal(err)
	}
}

func TestKeyFile(t *testing.T) {
	f := t.TempDir() + "/key"
	if err := os.WriteFile(f, []byte(key(3)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(KeyEnv, "")
	t.Setenv(KeyFileEnv, f)
	s, err := Seal([]byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(KeyFileEnv, "")
	t.Setenv(KeyEnv, key(3))
	if p, err := Open(s); err != nil || string(p) != "x" {
		t.Fatal(string(p), err)
	}
	t.Setenv(KeyEnv, key(4)) // env wins over file
	t.Setenv(KeyFileEnv, f)
	if _, err := Open(s); err == nil {
		t.Fatal("env key should take precedence over the file")
	}
}

func TestRekey(t *testing.T) {
	t.Setenv(KeyEnv, key(1))
	s, _ := Seal([]byte("secret"))
	r, err := NewRekeyer(key(1), key(2))
	if err != nil {
		t.Fatal(err)
	}
	s2, err := r.Rekey(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(s2); err == nil {
		t.Fatal("old key must not open rekeyed value")
	}
	t.Setenv(KeyEnv, key(2))
	if p, err := Open(s2); err != nil || string(p) != "secret" {
		t.Fatal(string(p), err)
	}
	// wrong "old" key is rejected, not silently re-sealed
	r3, _ := NewRekeyer(key(9), key(2))
	if _, err := r3.Rekey(s); err == nil {
		t.Fatal("rekey with wrong current key succeeded")
	}
	if _, err := NewRekeyer(key(1), key(1)); err == nil {
		t.Fatal("identical keys accepted")
	}
}

func TestGenerateIsValidKey(t *testing.T) {
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(KeyEnv, k)
	if _, err := Seal([]byte("x")); err != nil {
		t.Fatal(err)
	}
}
