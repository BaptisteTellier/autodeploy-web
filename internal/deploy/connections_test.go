package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/secretbox"
)

func newConnStore(t *testing.T) (*ConnectionStore, string) {
	t.Helper()
	dir := t.TempDir()
	box, err := secretbox.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return NewConnectionStore(filepath.Join(dir, "connections"), box), dir
}

func TestConnectionStore(t *testing.T) {
	s, dir := newConnStore(t)
	const url = "https://pve:8006/api2/json"
	fields := map[string]string{"pve_url": url, "pve_user": "root@pam", "pve_node": "not-kept"}
	if err := s.Save("lab pve", "proxmox", fields, map[string]bool{"pve_insecure": true}, map[string]string{"pve_password": "S3cr3t!"}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "connections", "lab pve.json"))
	if strings.Contains(string(raw), "S3cr3t!") {
		t.Fatal("password stored in clear")
	}
	if strings.Contains(string(raw), "not-kept") {
		t.Error("a field outside the allow-list was kept")
	}
	list, _ := s.List()
	if len(list) != 1 || list[0].Kind != ConnHypervisor || len(list[0].Saved) != 1 || list[0].Saved[0] != "pve_password" {
		t.Fatalf("list: %+v", list)
	}
	if got, err := s.Secret("lab pve", "pve_password", url, "root@pam"); err != nil || got != "S3cr3t!" {
		t.Fatalf("secret: %q %v", got, err)
	}
	if _, err := s.Secret("lab pve", "pve_password", "https://evil:8006/api2/json", "root@pam"); !errors.Is(err, secretbox.ErrMismatch) {
		t.Fatalf("changed host: %v", err)
	}
	// An edit with an empty password keeps the saved one.
	if err := s.Save("lab pve", "proxmox", fields, nil, map[string]string{"pve_password": ""}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Secret("lab pve", "pve_password", url, "root@pam"); got != "S3cr3t!" {
		t.Fatal("empty password dropped the saved one")
	}
	if err := s.RecordTest("lab pve", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	// An edit that changes the host drops the saved password.
	moved := map[string]string{"pve_url": "https://other:8006/api2/json", "pve_user": "root@pam"}
	if err := s.Save("lab pve", "proxmox", moved, nil, nil); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Get("lab pve"); len(c.Saved) != 0 || c.LastTestOK {
		t.Fatalf("host change kept the password or test: %+v", c)
	}
	if err := s.Save("lab pve", "proxmox", fields, nil, map[string]string{"pve_password": "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetSecrets("lab pve"); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Get("lab pve"); len(c.Saved) != 0 {
		t.Fatalf("after forget: %+v", c)
	}
	for _, bad := range []string{"../x", "a/b", "", strings.Repeat("x", 65)} {
		if err := s.Save(bad, "proxmox", fields, nil, nil); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	if err := s.Save("x", "nope", nil, nil, nil); err == nil {
		t.Error("unknown provider accepted")
	}
	if err := s.Delete("lab pve"); err != nil {
		t.Fatal(err)
	}
	// Without a key store a password cannot be saved; a connection without one can.
	ns := NewConnectionStore(t.TempDir(), nil)
	if err := ns.Save("v", "vbr", map[string]string{"target_address": "10.0.0.1"}, nil, map[string]string{"target_password": "x"}); !errors.Is(err, ErrNoSecretStore) {
		t.Fatalf("no box: %v", err)
	}
	if err := ns.Save("v", "vbr", map[string]string{"target_address": "10.0.0.1"}, nil, nil); err != nil {
		t.Fatal(err)
	}
}
