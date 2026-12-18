package secret

import (
	"path/filepath"
	"testing"
)

func TestSealOpen(t *testing.T) {
	b, err := New("0123456789abcdef-test")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := b.Seal("sk-test-key", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Open(ct, "claude"); err != nil || got != "sk-test-key" {
		t.Fatalf("open = %q, %v", got, err)
	}
	if _, err := b.Open(ct, "openai"); err == nil {
		t.Fatal("ciphertext must be bound to its aad")
	}
	other, _ := New("another-secret-0123456")
	if _, err := other.Open(ct, "claude"); err == nil {
		t.Fatal("wrong key must fail")
	}
}

func TestLoadCreatesAndReusesFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "sub", "app_secret")
	a, err := Load("", f)
	if err != nil {
		t.Fatal(err)
	}
	ct, _ := a.Seal("v", "x")
	b, err := Load("", f)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b.Open(ct, "x"); err != nil || got != "v" {
		t.Fatalf("second load could not decrypt: %v", err)
	}
}

func TestHint(t *testing.T) {
	if Hint("sk-abcdefgh1234") != "…1234" || Hint("short") != "…" {
		t.Fatal("unexpected hint")
	}
}
