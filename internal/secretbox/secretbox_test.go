package secretbox

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRoundTripAndBinding(t *testing.T) {
	dir := t.TempDir()
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.HasKey() {
		t.Fatal("key before the first Seal")
	}
	if _, err := b.Unseal("v1:a:b", "x"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, KeyFile)); !os.IsNotExist(err) {
		t.Fatal("Unseal created the key")
	}
	s1, err := b.Seal("P@ss", "host\x00user")
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := b.Seal("P@ss", "host\x00user")
	if s1 == s2 || !strings.HasPrefix(s1, "v1:") || strings.Contains(s1, "P@ss") {
		t.Fatalf("sealed values: %q %q", s1, s2)
	}
	if got, err := b.Unseal(s1, "host\x00user"); err != nil || got != "P@ss" {
		t.Fatalf("round trip: %q %v", got, err)
	}
	if _, err := b.Unseal(s1, "other\x00user"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("other aad: %v", err)
	}
	tampered := s1[:len(s1)-2] + "AA"
	if _, err := b.Unseal(tampered, "host\x00user"); !errors.Is(err, ErrMismatch) {
		t.Fatalf("tampered: %v", err)
	}
	// A new Box on the same folder reads the same key.
	b2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b2.Unseal(s1, "host\x00user"); err != nil || got != "P@ss" {
		t.Fatalf("reopened: %q %v", got, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(dir, KeyFile)); fi.Mode().Perm() != 0o600 {
			t.Errorf("key mode %v", fi.Mode().Perm())
		}
	}
}

func TestWrongSizeKey(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, KeyFile)
	if err := os.WriteFile(p, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("wrong-size key accepted")
	}
	if b, _ := os.ReadFile(p); string(b) != "short" {
		t.Fatal("wrong-size key overwritten")
	}
}
