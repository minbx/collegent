// Package secret encrypts values at rest (model API keys) with AES-256-GCM.
//
// The key comes from APP_SECRET when set; otherwise a random secret is
// generated once and kept in a file on a Docker volume, separate from the
// database, so a database dump alone does not reveal API keys.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Box struct{ aead cipher.AEAD }

// Load returns a Box keyed by envSecret, or by the secret stored in file
// (created on first use).
func Load(envSecret, file string) (*Box, error) {
	s := strings.TrimSpace(envSecret)
	if s == "" {
		raw, err := os.ReadFile(file)
		switch {
		case err == nil:
			s = strings.TrimSpace(string(raw))
		case errors.Is(err, os.ErrNotExist):
			b := make([]byte, 32)
			if _, err := rand.Read(b); err != nil {
				return nil, err
			}
			s = hex.EncodeToString(b)
			if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
				return nil, fmt.Errorf("create secret dir: %w", err)
			}
			if err := os.WriteFile(file, []byte(s+"\n"), 0o600); err != nil {
				return nil, fmt.Errorf("write app secret: %w", err)
			}
		default:
			return nil, fmt.Errorf("read app secret: %w", err)
		}
	}
	if len(s) < 16 {
		return nil, errors.New("app secret must be at least 16 characters")
	}
	return New(s)
}

func New(secret string) (*Box, error) {
	key := sha256.Sum256([]byte("multiagent/secret-box/v1:" + secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plaintext; aad binds the ciphertext to its context (e.g.
// the endpoint ID) so it cannot be copied to another row.
func (b *Box) Seal(plaintext, aad string) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, []byte(plaintext), []byte(aad)), nil
}

func (b *Box) Open(ciphertext []byte, aad string) (string, error) {
	n := b.aead.NonceSize()
	if len(ciphertext) < n {
		return "", errors.New("ciphertext too short")
	}
	pt, err := b.aead.Open(nil, ciphertext[:n], ciphertext[n:], []byte(aad))
	if err != nil {
		return "", errors.New("cannot decrypt value (was APP_SECRET changed?)")
	}
	return string(pt), nil
}

// Hint returns a non-sensitive hint for a key, e.g. "…a1b2".
func Hint(key string) string {
	key = strings.TrimSpace(key)
	if len(key) < 8 {
		return "…"
	}
	return "…" + key[len(key)-4:]
}
