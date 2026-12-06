// Package secrets seals and opens small secrets with AES-256-GCM.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

const prefix = "v1:"

// Key sources: FINOPS_MASTER_KEY (base64 of 32 bytes) or FINOPS_MASTER_KEY_FILE (path to a file
// holding it, e.g. a mounted Secret Manager value). The env var wins when both are set.
const (
	KeyEnv     = "FINOPS_MASTER_KEY"
	KeyFileEnv = "FINOPS_MASTER_KEY_FILE"
	NewKeyEnv  = "FINOPS_NEW_MASTER_KEY"
)

// Generate returns a fresh random key in the format FINOPS_MASTER_KEY expects.
func Generate() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// KeyFromEnv loads the current master key (base64) from the environment.
func KeyFromEnv() (string, error) {
	if v := strings.TrimSpace(os.Getenv(KeyEnv)); v != "" {
		return v, nil
	}
	if f := os.Getenv(KeyFileEnv); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("%s: %w", KeyFileEnv, err)
		}
		if v := strings.TrimSpace(string(b)); v != "" {
			return v, nil
		}
		return "", fmt.Errorf("%s: %s is empty", KeyFileEnv, f)
	}
	return "", errors.New("FINOPS_MASTER_KEY not set")
}

func gcmFor(keyB64 string) (cipher.AEAD, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(keyB64))
	if err != nil {
		return nil, fmt.Errorf("master key is not valid base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("master key must decode to 32 bytes, got %d", len(key))
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func currentGCM() (cipher.AEAD, error) {
	k, err := KeyFromEnv()
	if err != nil {
		return nil, err
	}
	return gcmFor(k)
}

func seal(g cipher.AEAD, plain []byte) (string, error) {
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return prefix + base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, plain, nil)), nil
}

func open(g cipher.AEAD, sealed string) ([]byte, error) {
	if !strings.HasPrefix(sealed, prefix) {
		return nil, errors.New("unknown sealed format")
	}
	data, err := base64.StdEncoding.DecodeString(sealed[len(prefix):])
	if err != nil {
		return nil, err
	}
	if len(data) < g.NonceSize() {
		return nil, errors.New("sealed value too short")
	}
	return g.Open(nil, data[:g.NonceSize()], data[g.NonceSize():], nil)
}

// Seal encrypts plain with the current master key.
func Seal(plain []byte) (string, error) {
	g, err := currentGCM()
	if err != nil {
		return "", err
	}
	return seal(g, plain)
}

// Open decrypts a value produced by Seal with the current master key.
func Open(sealed string) ([]byte, error) {
	g, err := currentGCM()
	if err != nil {
		return nil, err
	}
	return open(g, sealed)
}

// Rekeyer re-encrypts sealed values from one key to another.
type Rekeyer struct{ from, to cipher.AEAD }

// NewRekeyer builds a Rekeyer from two base64 keys.
func NewRekeyer(oldKey, newKey string) (*Rekeyer, error) {
	if strings.TrimSpace(oldKey) == strings.TrimSpace(newKey) {
		return nil, errors.New("new key is identical to the current key")
	}
	f, err := gcmFor(oldKey)
	if err != nil {
		return nil, fmt.Errorf("current key: %w", err)
	}
	t, err := gcmFor(newKey)
	if err != nil {
		return nil, fmt.Errorf("new key: %w", err)
	}
	return &Rekeyer{f, t}, nil
}

// Rekey opens sealed with the old key and seals the plaintext with the new key.
func (r *Rekeyer) Rekey(sealed string) (string, error) {
	p, err := open(r.from, sealed)
	if err != nil {
		return "", fmt.Errorf("cannot open with current key: %w", err)
	}
	return seal(r.to, p)
}
