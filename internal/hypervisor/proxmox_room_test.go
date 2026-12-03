package hypervisor

import (
	"errors"
	"strings"
	"testing"
)

func TestProxmoxUploadRoom(t *testing.T) {
	const gib = 1 << 30
	iso := int64(16 * gib)
	if err := proxmoxUploadRoom("v.iso", iso, 100*gib, 10*gib, "local", 500*gib, 400*gib); err == nil || !strings.Contains(err.Error(), "/var/tmp") {
		t.Errorf("small root disk: err = %v, want a /var/tmp message", err)
	}
	if err := proxmoxUploadRoom("v.iso", iso, 100*gib, 50*gib, "local", 500*gib, 10*gib); err == nil || !strings.Contains(err.Error(), `storage "local"`) {
		t.Errorf("full storage: err = %v", err)
	}
	if err := proxmoxUploadRoom("v.iso", iso, 100*gib, 50*gib, "local", 500*gib, 400*gib); err != nil {
		t.Errorf("enough room: %v", err)
	}
	if err := proxmoxUploadRoom("v.iso", iso, 0, 0, "local", 0, 0); err != nil {
		t.Errorf("unknown sizes must not block: %v", err)
	}
	if h := proxmoxUploadHint(errors.New("500 write to temporary file failed")); !strings.Contains(h, "/var/tmp") {
		t.Errorf("hint = %q", h)
	}
	if h := proxmoxUploadHint(errors.New("401 unauthorized")); h != "" {
		t.Errorf("unrelated error got hint %q", h)
	}
}
