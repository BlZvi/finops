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

// KeyEnv is the env var holding the base64 32-byte master key.
const KeyEnv = "FINOPS_MASTER_KEY"

func gcm() (cipher.AEAD, error) {
	raw := os.Getenv(KeyEnv)
	if raw == "" {
		return nil, errors.New("FINOPS_MASTER_KEY not set")
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, fmt.Errorf("FINOPS_MASTER_KEY: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("FINOPS_MASTER_KEY must decode to 32 bytes, got %d", len(key))
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Seal encrypts plain.
func Seal(plain []byte) (string, error) {
	g, err := gcm()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return prefix + base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, plain, nil)), nil
}

// Open decrypts a value produced by Seal.
func Open(sealed string) ([]byte, error) {
	if !strings.HasPrefix(sealed, prefix) {
		return nil, errors.New("unknown sealed format")
	}
	g, err := gcm()
	if err != nil {
		return nil, err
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
