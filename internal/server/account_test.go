package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/auth"
)

func postAccount(h http.Handler, ck *http.Cookie, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/account/password", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if ck != nil {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAccountPasswordChange(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	old := sessionCookieFor(s)

	// The page needs a session.
	if rec := doReq(h, "GET", "/account/password", nil); rec.Code == http.StatusOK {
		t.Error("account page must require a session")
	}
	if rec := doReq(h, "GET", "/account/password", func(r *http.Request) { r.AddCookie(old) }); rec.Code != http.StatusOK {
		t.Fatalf("account page: %d", rec.Code)
	}
	// Wrong current password.
	if rec := postAccount(h, old, url.Values{"current": {"nope"}, "password": {"newpass123"}, "confirm": {"newpass123"}}); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong current: %d, want 401", rec.Code)
	}
	// Mismatch.
	if rec := postAccount(h, old, url.Values{"current": {"password123"}, "password": {"newpass123"}, "confirm": {"other"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("mismatch: %d, want 400", rec.Code)
	}
	// Success: redirect, a new cookie, the old session is invalid.
	rec := postAccount(h, old, url.Values{"current": {"password123"}, "password": {"newpass123"}, "confirm": {"newpass123"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("change: %d, want 303", rec.Code)
	}
	var fresh *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			fresh = c
		}
	}
	if fresh == nil {
		t.Fatal("no new session cookie after the change")
	}
	if auth.ValidSession(s.auth.sessionSecret(), old.Value, time.Now()) {
		t.Error("the old session must be signed out")
	}
	if !auth.ValidSession(s.auth.sessionSecret(), fresh.Value, time.Now()) {
		t.Error("the new session must be valid")
	}
	if ok, _ := s.auth.checkLogin("newpass123", "test"); !ok {
		t.Error("the new password must work")
	}
}

func TestAccountPasswordEnvManaged(t *testing.T) {
	s, h := newTestServer(t)
	hash, _ := auth.HashPassword("fromenv123")
	m, err := newAuthManager(s.deps.DataDir, hash, "")
	if err != nil {
		t.Fatal(err)
	}
	s.auth = m
	ck := sessionCookieFor(s)
	rec := postAccount(h, ck, url.Values{"current": {"fromenv123"}, "password": {"newpass123"}, "confirm": {"newpass123"}})
	if rec.Code != http.StatusConflict {
		t.Errorf("env-managed change: %d, want 409", rec.Code)
	}
}
