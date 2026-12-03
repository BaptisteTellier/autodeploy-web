package server

import (
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/auth"
)

func mustAuth(t *testing.T, dir, envHash, envPw string) *authManager {
	t.Helper()
	m, err := newAuthManager(dir, envHash, envPw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAuthPublicPattern(t *testing.T) {
	for _, p := range []string{"GET /login", "POST /login", "GET /setup", "POST /setup",
		"POST /logout", "GET /healthz", "GET /static/", "GET /lang/{code}", "GET /ks/{jobid}/{name}"} {
		if !authPublicPattern(p) {
			t.Errorf("%q should be public", p)
		}
	}
	for _, p := range []string{"", "GET /{$}", "GET /logout", "GET /admin", "POST /jobs", "POST /ks/{jobid}/open"} {
		if authPublicPattern(p) {
			t.Errorf("%q must not be public", p)
		}
	}
}

func TestSafeNext(t *testing.T) {
	cases := map[string]string{
		"/ok":           "/ok",
		"/jobs?x=1":     "/jobs?x=1",
		"//host":        "/",
		"/\\host":       "/",
		"/\t/host":      "/",
		"https://x.org": "/",
		"":              "/",
		"jobs":          "/",
	}
	for in, want := range cases {
		r := httptest.NewRequest("GET", "/login?next="+url.QueryEscape(in), nil)
		if got := safeNext(r); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAuthManagerLockout(t *testing.T) {
	mgr := mustAuth(t, t.TempDir(), "", "")
	if err := mgr.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < lockThreshold; i++ {
		if ok, _ := mgr.checkLogin("wrong", "198.51.100.7:1234"); ok {
			t.Fatal("wrong password accepted")
		}
	}
	// Now locked — even the correct password is refused with a retry hint.
	if ok, wait := mgr.checkLogin("password123", "198.51.100.7:1234"); ok || wait <= 0 {
		t.Errorf("expected lockout (ok=%v wait=%v)", ok, wait)
	}
}

// TestLoginSerialised checks that concurrent wrong logins cannot get more than
// lockThreshold password evaluations per lockout window (NV-09).
func TestLoginSerialised(t *testing.T) {
	mgr := mustAuth(t, t.TempDir(), "", "")
	if err := mgr.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	mgr.check = func(hash, pw string) bool {
		calls.Add(1)
		time.Sleep(5 * time.Millisecond)
		return false
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			mgr.checkLogin("wrong", "203.0.113.1:1")
		}()
	}
	close(start)
	wg.Wait()
	if n := calls.Load(); n > lockThreshold {
		t.Errorf("password checked %d times, want at most %d", n, lockThreshold)
	}
}

func TestEnvHashDisablesSetup(t *testing.T) {
	h, _ := auth.HashPassword("frompass")
	mgr := mustAuth(t, t.TempDir(), h, "")
	if !mgr.isConfigured() {
		t.Fatal("env hash should mark configured")
	}
	if !mgr.envHash {
		t.Error("envHash flag not set")
	}
}

// TestEnvCredentialChangeRevokesSessions: a session signed under credential A
// is rejected after a restart with credential B, and kept with A again (NV-21).
func TestEnvCredentialChangeRevokesSessions(t *testing.T) {
	dir := t.TempDir()
	hA, _ := auth.HashPassword("password-A")
	hB, _ := auth.HashPassword("password-B")

	a := mustAuth(t, dir, hA, "")
	tok := auth.NewSession(a.sessionSecret(), time.Now())

	if b := mustAuth(t, dir, hB, ""); auth.ValidSession(b.sessionSecret(), tok, time.Now()) {
		t.Error("session must be invalid after the environment credential changed")
	}
	if a2 := mustAuth(t, dir, hA, ""); !auth.ValidSession(a2.sessionSecret(), tok, time.Now()) {
		t.Error("session must stay valid when the credential is unchanged")
	}
	// The same applies to a plaintext ADMIN_PASSWORD.
	p := mustAuth(t, dir, "", "plain-one")
	tok2 := auth.NewSession(p.sessionSecret(), time.Now())
	if p2 := mustAuth(t, dir, "", "plain-two"); auth.ValidSession(p2.sessionSecret(), tok2, time.Now()) {
		t.Error("plaintext ADMIN_PASSWORD change must revoke sessions")
	}
}

func TestCorruptAuthFileFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newAuthManager(dir, "", ""); err == nil {
		t.Fatal("a corrupt auth.json must make newAuthManager fail")
	}
}

func TestValidateEnvPassword(t *testing.T) {
	if err := ValidateEnvPassword(strings.Repeat("a", 72)); err != nil {
		t.Errorf("72 bytes must be accepted: %v", err)
	}
	if err := ValidateEnvPassword(strings.Repeat("a", 73)); err == nil {
		t.Error("73 bytes must be rejected")
	}
	if _, err := newAuthManager(t.TempDir(), "", strings.Repeat("b", 73)); err == nil {
		t.Error("newAuthManager must reject a 73-byte ADMIN_PASSWORD")
	}
}

// TestExecuteAuthPages renders the standalone login/setup pages for both langs.
func TestExecuteAuthPages(t *testing.T) {
	sets := parseTemplates()
	for _, lang := range supportedLangs {
		for _, page := range []string{"views/login.html", "views/setup.html"} {
			tmpl := sets[lang][page]
			if tmpl == nil {
				t.Fatalf("lang %q: %s not parsed", lang, page)
			}
			data := map[string]any{"Lang": lang, "Version": "test", "Next": "/", "Error": "oops"}
			if err := tmpl.Execute(io.Discard, data); err != nil {
				t.Errorf("lang %q: %s execute: %v", lang, page, err)
			}
		}
	}
}
