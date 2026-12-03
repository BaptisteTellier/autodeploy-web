package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/auth"
	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/job"
)

// newTestServer builds a real router over a temp DATA_DIR.
func newTestServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	if err := config.EnsureDataLayout(dir); err != nil {
		t.Fatal(err)
	}
	s, err := New(Deps{
		DataDir:    dir,
		Store:      config.NewStore(filepath.Join(dir, "configs")),
		JobManager: job.NewManager(job.Options{DataDir: dir}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, s.Routes()
}

func doReq(h http.Handler, method, target string, mod func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if mod != nil {
		mod(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sessionCookieFor(s *Server) *http.Cookie {
	return &http.Cookie{Name: sessionCookie, Value: auth.NewSession(s.auth.sessionSecret(), time.Now())}
}

// TestGateEncodedPaths: the live-confirmed bypass (/static%2Fx) and its
// variants never reach a page without a session (NV-01).
func TestGateEncodedPaths(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/static%2Fx", "/STATIC%2fx", "/ks%2Fx", "/lang%2Fx", "/lang/%2e%2e/x", "/x%5Cy"} {
		rec := doReq(h, "GET", p, func(r *http.Request) { r.Header.Set("Accept", "text/html") })
		switch rec.Code {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusNotFound, http.StatusFound:
			if rec.Code == http.StatusFound && rec.Header().Get("Location") != "/login" {
				t.Errorf("%s: redirect to %q", p, rec.Header().Get("Location"))
			}
		default:
			t.Errorf("%s: status %d, want 400/401/404 or a redirect to /login", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "dashboard") {
			t.Errorf("%s: dashboard content leaked", p)
		}
	}
}

func TestGateStaticHidesMarkdownAndDirs(t *testing.T) {
	_, h := newTestServer(t)
	for _, p := range []string{"/static/EGM.md", "/static/", "/static/fonts/"} {
		if rec := doReq(h, "GET", p, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", p, rec.Code)
		}
	}
}

func TestGateSessionFlow(t *testing.T) {
	s, h := newTestServer(t)
	html := func(r *http.Request) { r.Header.Set("Accept", "text/html") }

	// No password yet → /setup.
	if rec := doReq(h, "GET", "/", html); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/setup" {
		t.Errorf("unconfigured: %d %q, want 302 /setup", rec.Code, rec.Header().Get("Location"))
	}
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	// No session → page redirect, fetch 401.
	if rec := doReq(h, "GET", "/", html); rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Errorf("no session: %d %q, want 302 /login", rec.Code, rec.Header().Get("Location"))
	}
	if rec := doReq(h, "GET", "/search", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("no-session fetch: %d, want 401", rec.Code)
	}
	// A garbage cookie is rejected.
	if rec := doReq(h, "GET", "/", func(r *http.Request) {
		html(r)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "garbage"})
	}); rec.Code != http.StatusFound {
		t.Errorf("garbage cookie: %d, want 302", rec.Code)
	}
	// Unknown path with a valid session → 404, not the dashboard.
	ck := sessionCookieFor(s)
	if rec := doReq(h, "GET", "/does-not-exist", func(r *http.Request) { r.AddCookie(ck) }); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path: %d, want 404", rec.Code)
	}
	// GET /logout is gone (logout is POST only).
	if rec := doReq(h, "GET", "/logout", func(r *http.Request) { r.AddCookie(ck) }); rec.Code == http.StatusSeeOther {
		t.Errorf("GET /logout must not log out")
	}
}

func TestGateSecurityHeaders(t *testing.T) {
	_, h := newTestServer(t)
	for _, p := range []string{"/admin", "/new", "/login"} {
		rec := doReq(h, "GET", p, nil)
		hd := rec.Header()
		want := map[string]string{
			"X-Content-Type-Options":  "nosniff",
			"X-Frame-Options":         "DENY",
			"Content-Security-Policy": "frame-ancestors 'none'",
			"Referrer-Policy":         "same-origin",
			"Cache-Control":           "no-store",
		}
		for k, v := range want {
			if hd.Get(k) != v {
				t.Errorf("%s: %s = %q, want %q", p, k, hd.Get(k), v)
			}
		}
	}
	if rec := doReq(h, "GET", "/static/app.js", nil); rec.Header().Get("Cache-Control") == "no-store" {
		t.Error("static assets must stay cacheable")
	}
}

func TestGateCrossOrigin(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	form := func(extra func(*http.Request)) func(*http.Request) {
		return func(r *http.Request) {
			r.Body = http.NoBody
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			extra(r)
		}
	}
	if rec := doReq(h, "POST", "/login", form(func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })); rec.Code != http.StatusForbidden {
		t.Errorf("Sec-Fetch-Site cross-site: %d, want 403", rec.Code)
	}
	if rec := doReq(h, "POST", "/login", form(func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") })); rec.Code != http.StatusForbidden {
		t.Errorf("foreign Origin: %d, want 403", rec.Code)
	}
	if rec := doReq(h, "POST", "/login", form(func(r *http.Request) {})); rec.Code == http.StatusForbidden {
		t.Errorf("no Origin and no Sec-Fetch-Site must not be 403 (decision l)")
	}
}

func TestGateLoginBodyLimit(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	body := "password=" + strings.Repeat("a", authBodyLimit+1)
	req := httptest.NewRequest("POST", "/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized login: %d, want 413", rec.Code)
	}
	s.auth.mu.Lock()
	fails := s.auth.fails
	s.auth.mu.Unlock()
	if fails != 0 {
		t.Errorf("oversized body counted as a failed login (fails=%d)", fails)
	}
}

// TestReadDeadlineThroughLogging: SetReadDeadline must reach the connection
// through the logging wrapper (statusRecorder.Unwrap).
func TestReadDeadlineThroughLogging(t *testing.T) {
	var got error = http.ErrNotSupported
	srv := httptest.NewServer(logging(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = http.NewResponseController(w).SetReadDeadline(time.Now().Add(time.Second))
	})))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got != nil {
		t.Errorf("SetReadDeadline through logging: %v", got)
	}
}

func TestAmbiguousPathReason(t *testing.T) {
	bad := []string{"/a%2Fb", "/a%2fb", "/a%5Cb", "/a%00", "/lang/%2e%2e/x", "/%2e/x", "/.%2e/x"}
	for _, p := range bad {
		if ambiguousPathReason(p) == "" {
			t.Errorf("%s should be rejected", p)
		}
	}
	good := []string{"/", "/media/workspace/my%20file.iso/download", "/a%2Eb.iso", "/static/app.js"}
	for _, p := range good {
		if r := ambiguousPathReason(p); r != "" {
			t.Errorf("%s rejected (%s)", p, r)
		}
	}
}

func doReqRaw(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
