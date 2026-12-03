package deploy

import (
	"fmt"
	"testing"
	"time"
)

// TestHint: each rule matches the real error text built by the code; other
// texts give no hint.
func TestHint(t *testing.T) {
	m := &Manager{}
	node := NodeDeploy{Name: "vsa-01", Role: "VSA", IP: "10.0.0.5"}
	timeout := m.seedTimeoutErr(node, "10.0.0.5", "", 45*time.Minute).Error()
	dhcp := m.seedTimeoutErr(NodeDeploy{Name: "v"}, "10.0.0.9", "", time.Minute).Error()
	auth := fmt.Errorf("wiring: %w", fmt.Errorf("veeam: HTTP %d %s %s: %s", 401, "POST", "/api/oauth2/token", "invalid_grant")).Error()
	forbidden := fmt.Sprintf("veeam: HTTP %d %s %s: %s", 403, "GET", "/api/v1/serverInfo", "")
	cases := []struct{ text, key, action string }{
		{timeout, "hint.seed_timeout", HintActionConsole},
		{dhcp, "hint.seed_timeout", HintActionConsole},
		{"node vsa-01: " + timeout, "hint.seed_timeout", HintActionConsole},
		{auth, "hint.veeam_auth", HintActionRewire},
		{forbidden, "hint.veeam_auth", HintActionRewire},
		{"IP in use: 10.0.0.5:443, 10.0.0.6:22", "hint.ip_in_use", ""},
		{"veeam: HTTP 500 GET /api/v1/x: boom", "", ""},
		{"node vsa-01: find base ISO: proxmox: dial tcp 127.0.0.1:1: refused", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		k, a := Hint(c.text)
		if k != c.key || a != c.action {
			t.Errorf("Hint(%q) = %q,%q want %q,%q", c.text, k, a, c.key, c.action)
		}
	}
}
