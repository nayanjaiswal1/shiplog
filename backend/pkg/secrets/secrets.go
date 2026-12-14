// Package secrets encrypts credentials that must be replayed later (e.g. a
// user's GitHub access token) with AES-256-GCM. Hashing is for values that are
// only ever compared; this is for values that are sent back out.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
)

// Vault seals with the current key and opens with the current or, during a
// key rotation, the previous key.
type Vault struct {
	gcm      cipher.AEAD
	previous cipher.AEAD
}

// MinKeyLen is the shortest accepted key; the AES key is sha256(key).
const MinKeyLen = 32

// New builds a vault from key and an optional previous key ("" when no
// rotation is in progress).
func New(key, previous string) (*Vault, error) {
	if len(key) < MinKeyLen {
		return nil, errors.New("secrets: key must be at least 32 bytes")
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	v := &Vault{gcm: gcm}
	if previous != "" {
		if v.previous, err = newGCM(previous); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func newGCM(secret string) (cipher.AEAD, error) {
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("secrets: aes: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets: gcm: %w", err)
	}
	return gcm, nil
}

// Encrypt returns nonce||ciphertext with a fresh random nonce.
func (v *Vault) Encrypt(plaintext []byte) ([]byte, error) {
	nonce := make([]byte, v.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("secrets: nonce: %w", err)
	}
	return v.gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt reverses Encrypt; it fails on a wrong key or tampered input.
func (v *Vault) Decrypt(ciphertext []byte) ([]byte, error) {
	n := v.gcm.NonceSize()
	if len(ciphertext) < n {
		return nil, errors.New("secrets: ciphertext too short")
	}
	nonce, sealed := ciphertext[:n], ciphertext[n:]
	plaintext, err := v.gcm.Open(nil, nonce, sealed, nil)
	if err != nil && v.previous != nil {
		plaintext, err = v.previous.Open(nil, nonce, sealed, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("secrets: decrypt: %w", err)
	}
	return plaintext, nil
}
