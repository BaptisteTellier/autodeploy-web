package hmc

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/secretbox"
)

const (
	depA = "11111111-2222-3333-4444-555555555555"
	depB = "66666666-7777-8888-9999-aaaaaaaaaaaa"
)

func newStore(t *testing.T) (*KeyStore, string) {
	t.Helper()
	root := t.TempDir()
	box, err := secretbox.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "hmc-keys")
	ks, err := NewKeyStore(dir, box)
	if err != nil {
		t.Fatal(err)
	}
	return ks, dir
}

func TestKeyStoreRoundTrip(t *testing.T) {
	ks, dir := newStore(t)
	exp := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Second)
	rec := KeyRecord{Source: SourcePasted, Scopes: []string{"time"}, ExpiresAt: exp}
	if err := ks.Put(depA, 0, rec, testKey); err != nil {
		t.Fatal(err)
	}
	got, key, err := ks.Get(depA, 0)
	if err != nil || key != testKey {
		t.Fatalf("Get = %q, %v", key, err)
	}
	if got.Last4 != testKey[len(testKey)-4:] || got.Source != SourcePasted || !got.ExpiresAt.Equal(exp) || got.SavedAt.IsZero() {
		t.Fatalf("record = %+v", got)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, depA, "0.json"))
	if len(raw) == 0 || bytes.Contains(raw, []byte(testKey)) {
		t.Fatal("key file missing or holds the key in clear")
	}
	if info, err := ks.Info(depA, 0); err != nil || info.Last4 != got.Last4 {
		t.Fatalf("Info = %+v, %v", info, err)
	}
	if err := ks.Delete(depA, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ks.Get(depA, 0); err != ErrNoStoredKey {
		t.Fatalf("after Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, depA)); !os.IsNotExist(err) {
		t.Fatal("empty deployment folder kept")
	}
}

func TestKeyStoreBinding(t *testing.T) {
	ks, dir := newStore(t)
	if err := ks.Put(depA, 0, KeyRecord{Source: SourceBuild}, testKey); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, depA, "0.json")
	data, _ := os.ReadFile(src)
	if err := os.WriteFile(filepath.Join(dir, depA, "1.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ks.Get(depA, 1); err == nil {
		t.Fatal("a file moved to another node index opened")
	}
	if err := os.MkdirAll(filepath.Join(dir, depB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, depB, "0.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ks.Get(depB, 0); err == nil {
		t.Fatal("a file moved to another deployment opened")
	}
}

func TestKeyStoreRefusesBadPaths(t *testing.T) {
	ks, _ := newStore(t)
	for _, id := range []string{"..", "../x", "not-a-uuid", "", depA + "/.."} {
		if err := ks.Put(id, 0, KeyRecord{}, testKey); err == nil {
			t.Errorf("Put(%q) accepted", id)
		}
	}
	for _, n := range []int{-1, MaxNodes} {
		if err := ks.Put(depA, n, KeyRecord{}, testKey); err == nil {
			t.Errorf("Put(n=%d) accepted", n)
		}
	}
}

func TestKeyStoreSweep(t *testing.T) {
	ks, dir := newStore(t)
	for _, id := range []string{depA, depB} {
		if err := ks.Put(id, 0, KeyRecord{}, testKey); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	n, err := ks.Sweep(func(id string) bool { return id == depA })
	if err != nil || n != 1 {
		t.Fatalf("Sweep = %d, %v", n, err)
	}
	if _, _, err := ks.Get(depA, 0); err != nil {
		t.Fatalf("kept key lost: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, depB)); !os.IsNotExist(err) {
		t.Fatal("orphan folder kept")
	}
	if _, err := os.Stat(filepath.Join(dir, "other")); err != nil {
		t.Fatal("non-UUID folder removed")
	}
}

func TestNewKeyStoreNeedsBox(t *testing.T) {
	if _, err := NewKeyStore(t.TempDir(), nil); err == nil {
		t.Fatal("nil box accepted")
	}
	if Last4("abc") != "abc" {
		t.Fatal("Last4 of a short key")
	}
}
