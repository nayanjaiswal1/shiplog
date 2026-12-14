package secrets

import (
	"bytes"
	"testing"
)

func TestVaultRoundTripAndRotation(t *testing.T) {
	oldKey := "0123456789abcdef0123456789abcdef-old"
	newKey := "0123456789abcdef0123456789abcdef-new"
	old, err := New(oldKey, "")
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := old.Encrypt([]byte("gho_secret"))
	if err != nil {
		t.Fatal(err)
	}

	rotated, err := New(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	got, err := rotated.Decrypt(sealed)
	if err != nil || !bytes.Equal(got, []byte("gho_secret")) {
		t.Fatalf("rotated vault must open old ciphertext: %q %v", got, err)
	}

	fresh, _ := New(newKey, "")
	if _, err := fresh.Decrypt(sealed); err == nil {
		t.Fatal("vault without the previous key must not open old ciphertext")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := rotated.Decrypt(sealed); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	if _, err := New("short", ""); err == nil {
		t.Fatal("short key must be rejected")
	}
}
