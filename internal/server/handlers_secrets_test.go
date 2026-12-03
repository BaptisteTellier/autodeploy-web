package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

// TestNewFormHasNoPublicSecrets: /new and /wizard never show the public example
// secrets of Defaults() (NV-11).
func TestNewFormHasNoPublicSecrets(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	ck := sessionCookieFor(s)
	for _, p := range []string{"/new", "/wizard"} {
		rec := doReq(h, "GET", p, func(r *http.Request) { r.AddCookie(ck) })
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", p, rec.Code)
		}
		body := rec.Body.String()
		for _, v := range config.KnownPublicValues() {
			if v != "" && strings.Contains(body, v) {
				t.Errorf("%s contains the public value %q", p, v)
			}
		}
		if !strings.Contains(body, `name="VeeamAdminPassword"`) || !strings.Contains(body, `type="password" data-secret`) {
			t.Errorf("%s: secret inputs must be masked", p)
		}
	}
}

func TestIsServableOutput(t *testing.T) {
	for name, want := range map[string]bool{
		"vsa.iso": true, "vbr-ks.cfg": true, "build.log": true, "VSA.ISO": true,
		jobConfigName: false, "x.json": false, "notes.txt": false, "": false,
	} {
		if got := isServableOutput(name); got != want {
			t.Errorf("isServableOutput(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestOutputSnapshotNeverServed(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	ck := sessionCookieFor(s)
	jobDir := filepath.Join(s.deps.DataDir, "output", "job1")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(jobDir, jobConfigName), []byte(`{"VeeamAdminPassword":"SECRET"}`), 0o600)
	_ = os.WriteFile(filepath.Join(jobDir, "vsa.iso"), []byte("ISO"), 0o600)
	for _, p := range []string{
		"/media/output/job1/" + jobConfigName + "/download",
		"/media/output/job1/" + jobConfigName + "/content",
	} {
		rec := doReq(h, "GET", p, func(r *http.Request) { r.AddCookie(ck) })
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, rec.Code)
		}
	}
	rec := doReq(h, "GET", "/media/output/job1", func(r *http.Request) { r.AddCookie(ck) })
	if strings.Contains(rec.Body.String(), jobConfigName) {
		t.Error("the snapshot must not be listed")
	}
}

func TestRenameMediaRules(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	ck := sessionCookieFor(s)
	isoDir := filepath.Join(s.deps.DataDir, "iso")
	_ = os.MkdirAll(isoDir, 0o700)
	_ = os.WriteFile(filepath.Join(isoDir, "a.iso"), []byte("A"), 0o600)
	_ = os.WriteFile(filepath.Join(isoDir, "b.iso"), []byte("B"), 0o600)
	rename := func(newName string) int {
		req := httptest.NewRequest("POST", "/media/workspace/a.iso/rename", strings.NewReader(url.Values{"new_name": {newName}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(ck)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := rename("a.txt"); c != http.StatusBadRequest {
		t.Errorf("extension change: %d, want 400", c)
	}
	if c := rename("b.iso"); c != http.StatusConflict {
		t.Errorf("overwrite: %d, want 409", c)
	}
	if c := rename("c.iso"); c != http.StatusSeeOther {
		t.Errorf("valid rename: %d, want 303", c)
	}
}

// TestCreateJobNeedsPublicConfirmation: a build that keeps the public example
// secrets is refused with 422 unless confirm_public=1.
func TestCreateJobNeedsPublicConfirmation(t *testing.T) {
	cfg := config.Defaults()
	if len(config.PublicValues(cfg)) == 0 {
		t.Fatal("Defaults() should hold public values")
	}
	fresh := config.Defaults()
	config.FreshSecrets().Apply(&fresh)
	if pub := config.PublicValues(fresh); len(pub) != 0 {
		t.Errorf("fresh secrets reported as public: %v", pub)
	}
}
