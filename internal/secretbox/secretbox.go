// Package secretbox encrypts the passwords of saved connections with a key
// kept next to the data (AES-256-GCM, standard library only).
//
// The key file is created on the first Seal, never on Unseal, and a key file
// of the wrong size is an error and is never overwritten. Each sealed value is
// bound to its context (aad), for example the host and user it belongs to, so
// a value copied to another connection does not decrypt.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// KeyFile is the name of the key file in the directory given to Open.
const KeyFile = "secrets.key"

const keySize = 32

var (
	// ErrNoKey is returned by Unseal when no key exists yet.
	ErrNoKey = errors.New("secretbox: no key")
	// ErrMismatch is returned by Unseal when the value does not decrypt with
	// this key and context (tampering, another host or user, another key).
	ErrMismatch = errors.New("secretbox: the value does not match this key, host or user")
)

// Box seals and unseals values with one key.
type Box struct {
	path string
	mu   sync.Mutex
	key  []byte
}

// Open loads <dir>/secrets.key when it exists.
func Open(dir string) (*Box, error) {
	b := &Box{path: filepath.Join(dir, KeyFile)}
	k, err := os.ReadFile(b.path)
	switch {
	case err == nil:
		if len(k) != keySize {
			return nil, fmt.Errorf("secretbox: %s has %d bytes, want %d (left untouched)", b.path, len(k), keySize)
		}
		b.key = k
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, fmt.Errorf("secretbox: %w", err)
	}
	return b, nil
}

// HasKey reports whether a key exists.
func (b *Box) HasKey() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.key != nil
}

// ensureKey creates the key file (0600) when it does not exist. Called with
// b.mu held.
func (b *Box) ensureKey() error {
	if b.key != nil {
		return nil
	}
	k := make([]byte, keySize)
	if _, err := rand.Read(k); err != nil {
		return fmt.Errorf("secretbox: %w", err)
	}
	f, err := os.OpenFile(b.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			// Created since Open (another process): use that key.
			got, rerr := os.ReadFile(b.path)
			if rerr != nil || len(got) != keySize {
				return fmt.Errorf("secretbox: %s is unreadable or of the wrong size", b.path)
			}
			b.key = got
			return nil
		}
		return fmt.Errorf("secretbox: %w", err)
	}
	if _, err := f.Write(k); err != nil {
		_ = f.Close()
		_ = os.Remove(b.path)
		return fmt.Errorf("secretbox: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("secretbox: %w", err)
	}
	b.key = k
	return nil
}

func (b *Box) gcm() (cipher.AEAD, error) {
	blk, err := aes.NewCipher(b.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// Seal encrypts plain bound to aad and returns "v1:<nonce>:<ciphertext>"
// (base64). It creates the key on first use.
func (b *Box) Seal(plain, aad string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ensureKey(); err != nil {
		return "", err
	}
	g, err := b.gcm()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := g.Seal(nil, nonce, []byte(plain), []byte(aad))
	enc := base64.RawStdEncoding
	return "v1:" + enc.EncodeToString(nonce) + ":" + enc.EncodeToString(ct), nil
}

// Unseal decrypts a value made by Seal with the same aad.
func (b *Box) Unseal(sealed, aad string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.key == nil {
		return "", ErrNoKey
	}
	parts := strings.Split(sealed, ":")
	if len(parts) != 3 || parts[0] != "v1" {
		return "", ErrMismatch
	}
	enc := base64.RawStdEncoding
	nonce, err1 := enc.DecodeString(parts[1])
	ct, err2 := enc.DecodeString(parts[2])
	if err1 != nil || err2 != nil {
		return "", ErrMismatch
	}
	g, err := b.gcm()
	if err != nil {
		return "", err
	}
	if len(nonce) != g.NonceSize() {
		return "", ErrMismatch
	}
	plain, err := g.Open(nil, nonce, ct, []byte(aad))
	if err != nil {
		return "", ErrMismatch
	}
	return string(plain), nil
}
