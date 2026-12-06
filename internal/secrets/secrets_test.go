package secrets

import (
	"bytes"
	"encoding/base64"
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
