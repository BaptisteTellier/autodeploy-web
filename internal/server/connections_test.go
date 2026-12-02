package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/secretbox"
)

const testConnPw = "Pr0xm0x-S3cret!"

func newConnServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	s, h := newSeedServer(t)
	dir := t.TempDir()
	box, err := secretbox.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.deps.Connections = deploy.NewConnectionStore(filepath.Join(dir, "connections"), box)
	return s, h
}

func connDo(t *testing.T, s *Server, h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.AddCookie(sessionCookieFor(s))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func pveForm(host string) url.Values {
	return url.Values{"provider": {"proxmox"}, "pve_url": {host}, "pve_user": {"root@pam"}, "pve_node": {"pve1"}}
}

// TestSavedConnections: a password is saved only on request, never returned by
// any page or route, and filled in by the server only for the host and user it
// was saved for.
func TestSavedConnections(t *testing.T) {
	s, h := newConnServer(t)
	const host = "https://pve.lab:8006/api2/json"

	// Without "Save password", nothing secret is stored.
	f := pveForm(host)
	f.Set("connection_name", "lab")
	f.Set("kind", "hypervisor")
	f.Set("pve_password", testConnPw)
	if w := connDo(t, s, h, "POST", "/connections", f); w.Code != 200 || strings.Contains(w.Body.String(), `"saved"`) {
		t.Fatalf("save without password: %d %s", w.Code, w.Body)
	}
	// With it, the password is saved, sealed.
	f.Set("save_password", "1")
	if w := connDo(t, s, h, "POST", "/connections", f); w.Code != 200 || !strings.Contains(w.Body.String(), `"pve_password"`) {
		t.Fatalf("save with password: %d %s", w.Code, w.Body)
	}
	// A Veeam connection without a password.
	v := url.Values{"connection_name": {"vbr main"}, "kind": {"veeam"}, "target_address": {"127.0.0.1"}, "target_port": {"1"}, "target_user": {"veeamadmin"}}
	if w := connDo(t, s, h, "POST", "/connections", v); w.Code != 200 {
		t.Fatalf("save veeam: %d %s", w.Code, w.Body)
	}

	// No route or page returns the password.
	for _, p := range []string{"/connections", "/library/connections", "/deploy", "/deploy?connection=lab"} {
		w := connDo(t, s, h, "GET", p, nil)
		if w.Code != 200 {
			t.Fatalf("%s: %d", p, w.Code)
		}
		if strings.Contains(w.Body.String(), testConnPw) {
			t.Errorf("%s returns the saved password", p)
		}
	}
	page := connDo(t, s, h, "GET", "/library/connections", nil).Body.String()
	if !strings.Contains(page, "pve.lab") || !strings.Contains(page, "vbr main") || !strings.Contains(page, `class="ad-navrow active"`) {
		t.Error("connections page incomplete")
	}
	if strings.Contains(page, "shell.") || strings.Contains(page, "conn.") {
		t.Error("connections page shows a raw i18n key")
	}
	if d := connDo(t, s, h, "GET", "/deploy", nil).Body.String(); !strings.Contains(d, `name="connection"`) || !strings.Contains(d, `name="target_connection"`) {
		t.Error("deploy form has no connection pickers")
	}

	// The server fills the empty password for the same host and user only.
	fill := func(form url.Values) string {
		req := httptest.NewRequest("POST", "/deploy/test-connection", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		s.fillSavedSecrets(req)
		return req.Form.Get("pve_password")
	}
	same := pveForm(host)
	same.Set("connection", "lab")
	if got := fill(same); got != testConnPw {
		t.Errorf("same host: password not filled (%q)", got)
	}
	moved := pveForm("https://evil.lab:8006/api2/json")
	moved.Set("connection", "lab")
	if got := fill(moved); got != "" {
		t.Error("edited URL: the saved password was sent to another host")
	}
	other := pveForm(host)
	other.Set("connection", "lab")
	other.Set("pve_user", "admin@pve")
	if got := fill(other); got != "" {
		t.Error("edited user: the saved password was used")
	}
	typed := pveForm(host)
	typed.Set("connection", "lab")
	typed.Set("pve_password", "typed")
	if got := fill(typed); got != "typed" {
		t.Error("a typed password was replaced")
	}
	wrongProvider := pveForm(host)
	wrongProvider.Set("connection", "lab")
	wrongProvider.Set("provider", "vsphere")
	if got := fill(wrongProvider); got != "" {
		t.Error("a Proxmox password was used for another provider")
	}

	// The deploy snapshot keeps the connection names, not the password.
	req := httptest.NewRequest("POST", "/deploy", strings.NewReader(same.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = req.ParseForm()
	if snap := deployFormSnapshot(req, 0); snap.Text["connection"] != "lab" {
		t.Error("snapshot lost the connection name")
	}

	// Test records its result (nothing listens on port 1).
	w := connDo(t, s, h, "POST", "/connections/vbr%20main/test", nil)
	var res struct{ OK bool }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.OK {
		t.Fatalf("test: %d %s", w.Code, w.Body)
	}
	if c, _ := s.deps.Connections.Get("vbr main"); c.LastTest.IsZero() {
		t.Error("test result not recorded")
	}

	// Forget, then delete.
	if w := connDo(t, s, h, "POST", "/connections/lab/forget", nil); w.Code != http.StatusNoContent {
		t.Fatalf("forget: %d", w.Code)
	}
	if got := fill(same); got != "" {
		t.Error("forgotten password still filled")
	}
	if w := connDo(t, s, h, "DELETE", "/connections/lab", nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := connDo(t, s, h, "DELETE", "/connections/lab", nil); w.Code != http.StatusNotFound {
		t.Errorf("delete twice: %d", w.Code)
	}
	if w := connDo(t, s, h, "POST", "/connections", url.Values{"connection_name": {"../x"}, "provider": {"proxmox"}}); w.Code != http.StatusBadRequest {
		t.Errorf("bad name: %d", w.Code)
	}
}
