package server

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/auth"
)

const (
	// authBodyLimit caps the /login and /setup request bodies (NV-10).
	authBodyLimit = 64 << 10
	// authReadTimeout bounds how long /login and /setup wait for the body.
	authReadTimeout = 10 * time.Second
)

// renderStandalone renders a full-page template (login/setup) WITHOUT the app
// shell. The page files are raw HTML (no {{define "content"}}), so executing
// the set's root template yields just that page.
func (s *Server) renderStandalone(w http.ResponseWriter, r *http.Request, name string, data map[string]any) {
	lang := langFromRequest(r)
	data["Lang"] = lang
	data["Version"] = s.deps.Version
	set, ok := s.templates[lang]
	if !ok {
		set = s.templates[defaultLang]
	}
	t, ok := set[name]
	if !ok {
		http.Error(w, "template not found: "+name, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.Execute(w, data); err != nil {
		_, _ = w.Write([]byte("<pre>template error: " + err.Error() + "</pre>"))
	}
}

// safeNext returns a same-site relative redirect target from the ?next= param,
// defaulting to "/". Prevents open redirects: the value must start with a single
// "/", must not be followed by "/" or "\", must contain no control character,
// and must not parse to a URL with a scheme or a host.
func safeNext(r *http.Request) string {
	n := r.URL.Query().Get("next")
	if n == "" {
		n = r.FormValue("next")
	}
	if isSafeNext(n) {
		return n
	}
	return "/"
}

func isSafeNext(n string) bool {
	if len(n) == 0 || n[0] != '/' {
		return false
	}
	if len(n) > 1 && (n[1] == '/' || n[1] == '\\') {
		return false
	}
	for i := 0; i < len(n); i++ {
		if n[i] < 0x20 || n[i] == 0x7f {
			return false
		}
	}
	u, err := url.Parse(n)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return false
	}
	return true
}

func (s *Server) hasValidSession(r *http.Request) bool {
	c, _ := r.Cookie(sessionCookie)
	return c != nil && auth.ValidSession(s.auth.sessionSecret(), c.Value, time.Now())
}

// readAuthForm parses a bounded /login or /setup body with a read deadline.
// It returns false after writing 413 (or 400) when the body is unusable, before
// any password check, so an oversized body never counts as a failed login.
func readAuthForm(w http.ResponseWriter, r *http.Request) bool {
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(authReadTimeout)); err != nil {
		log.Printf("auth: cannot set read deadline: %v", err)
	}
	r.Body = http.MaxBytesReader(w, r.Body, authBodyLimit)
	if err := r.ParseForm(); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return false
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

// handleLogin renders the login form (GET) and verifies the password (POST).
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if !s.auth.isConfigured() {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	if r.Method == http.MethodGet {
		if s.hasValidSession(r) {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		s.renderStandalone(w, r, "views/login.html", map[string]any{"Next": safeNext(r)})
		return
	}
	// POST (cross-origin requests are rejected by http.CrossOriginProtection)
	if !readAuthForm(w, r) {
		return
	}
	ok, retry := s.auth.checkLogin(r.FormValue("password"), r.RemoteAddr)
	if !ok {
		msg := translate(lang, "auth.err_bad_password")
		if retry > 0 {
			msg = translate(lang, "auth.err_locked")
		}
		w.WriteHeader(http.StatusUnauthorized)
		s.renderStandalone(w, r, "views/login.html", map[string]any{"Error": msg, "Next": safeNext(r)})
		return
	}
	s.setSession(w, r)
	http.Redirect(w, r, safeNext(r), http.StatusSeeOther)
}

// handleSetup is the first-run "create admin password" flow. Only reachable
// when no password is configured and the hash is not pinned by the environment.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.auth.isConfigured() {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	if r.Method == http.MethodGet {
		s.renderStandalone(w, r, "views/setup.html", map[string]any{})
		return
	}
	// POST (cross-origin requests are rejected by http.CrossOriginProtection)
	if !readAuthForm(w, r) {
		return
	}
	pw := r.FormValue("password")
	confirm := r.FormValue("confirm")
	if pw != confirm {
		w.WriteHeader(http.StatusBadRequest)
		s.renderStandalone(w, r, "views/setup.html", map[string]any{"Error": translate(lang, "auth.err_mismatch")})
		return
	}
	if len(strings.TrimSpace(pw)) > maxPasswordBytes {
		w.WriteHeader(http.StatusBadRequest)
		s.renderStandalone(w, r, "views/setup.html", map[string]any{"Error": translate(lang, "auth.err_too_long")})
		return
	}
	if err := s.auth.setPassword(pw); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		s.renderStandalone(w, r, "views/setup.html", map[string]any{"Error": translate(lang, "auth.err_weak")})
		return
	}
	s.setSession(w, r)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// handleAccountPassword shows (GET) and applies (POST) an admin password
// change. The current password is required and a wrong one counts toward the
// login lockout. A successful change rotates the signing secret, which signs
// every other session out; this browser gets a fresh session. When the
// password comes from ADMIN_PASSWORD / ADMIN_PASSWORD_HASH it can only be
// changed there, so the page says so instead of showing the form.
func (s *Server) handleAccountPassword(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	s.auth.mu.Lock()
	envManaged := s.auth.envHash
	s.auth.mu.Unlock()
	data := map[string]any{"EnvManaged": envManaged}
	if r.Method == http.MethodGet {
		data["Success"] = r.URL.Query().Get("done") == "1"
		s.render(w, r, "views/account.html", data)
		return
	}
	fail := func(code int, key string) {
		data["Error"] = translate(lang, key)
		w.WriteHeader(code)
		s.render(w, r, "views/account.html", data)
	}
	if envManaged {
		fail(http.StatusConflict, "account.env_managed")
		return
	}
	if !readAuthForm(w, r) {
		return
	}
	ok, retry := s.auth.checkLogin(r.FormValue("current"), r.RemoteAddr)
	if !ok {
		if retry > 0 {
			fail(http.StatusTooManyRequests, "auth.err_locked")
		} else {
			fail(http.StatusUnauthorized, "account.err_current")
		}
		return
	}
	pw := r.FormValue("password")
	if pw != r.FormValue("confirm") {
		fail(http.StatusBadRequest, "auth.err_mismatch")
		return
	}
	if len(strings.TrimSpace(pw)) > maxPasswordBytes {
		fail(http.StatusBadRequest, "auth.err_too_long")
		return
	}
	if err := s.auth.setPassword(pw); err != nil {
		fail(http.StatusBadRequest, "auth.err_weak")
		return
	}
	log.Printf("admin password changed from %s; all other sessions signed out", r.RemoteAddr)
	s.setSession(w, r) // new secret: re-issue this browser's session
	http.Redirect(w, r, "/account/password?done=1", http.StatusSeeOther)
}

// handleLogout clears the session. POST only (the UI posts a form).
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.auth != nil {
		s.clearSession(w, r)
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
