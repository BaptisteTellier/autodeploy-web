package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/auth"
)

const (
	sessionCookie = "adw_session"
	// lockThreshold consecutive failures triggers a cooldown; a small, fixed
	// window is plenty to blunt online brute-force of a local admin password.
	lockThreshold = 5
	lockWindow    = 30 * time.Second
	// maxPasswordBytes is bcrypt's input limit: longer passwords are rejected by
	// golang.org/x/crypto/bcrypt, which would silently leave /setup open.
	maxPasswordBytes = 72
)

// authFile is the on-disk shape of <DataDir>/auth.json (mode 0600).
type authFile struct {
	PasswordHash string `json:"password_hash"`
	Secret       string `json:"secret"` // base64 raw-url, HMAC signing key
}

// authManager holds the runtime auth state: the admin password hash, the HMAC
// secret, and a tiny failed-login limiter. It is safe for concurrent use.
// Authentication is always on (AUTH_DISABLED was removed).
type authManager struct {
	mu   sync.Mutex
	path string
	// envHash reports that the hash came from the environment (authoritative;
	// /setup disabled).
	envHash bool
	// envCredential is the trimmed ADMIN_PASSWORD_HASH or ADMIN_PASSWORD, kept in
	// memory only. It is mixed into the session key so that changing the
	// environment credential invalidates every existing session.
	envCredential string
	hash          string
	secret        []byte
	fails         int
	lockUntil     time.Time

	// loginMu serialises check → bcrypt → count so concurrent logins cannot get
	// more than lockThreshold guesses per window.
	loginMu sync.Mutex
	// check compares a password with a hash. Replaceable in tests.
	check func(hash, pw string) bool
}

// ValidateEnvPassword rejects an ADMIN_PASSWORD that bcrypt cannot hash. Without
// this check the password would be dropped silently and /setup left open.
func ValidateEnvPassword(pw string) error {
	if len(strings.TrimSpace(pw)) > maxPasswordBytes {
		return fmt.Errorf("ADMIN_PASSWORD is longer than %d bytes (bcrypt limit)", maxPasswordBytes)
	}
	return nil
}

// newAuthManager builds the manager from <dataDir>/auth.json plus environment
// overrides. Precedence for the password: ADMIN_PASSWORD_HASH > ADMIN_PASSWORD
// > persisted hash. A stable HMAC secret is generated and persisted on first
// run so sessions survive restarts. It fails when auth.json exists but cannot be
// parsed, so a damaged file never silently re-opens first-run /setup.
func newAuthManager(dataDir, envHash, envPassword string) (*authManager, error) {
	m := &authManager{path: filepath.Join(dataDir, "auth.json"), check: auth.CheckPassword}

	af, err := loadAuthFile(m.path)
	if err != nil {
		return nil, err
	}
	m.hash = af.PasswordHash
	if af.Secret != "" {
		if b, err := base64.RawURLEncoding.DecodeString(af.Secret); err == nil {
			m.secret = b
		}
	}

	switch {
	case strings.TrimSpace(envHash) != "":
		m.envCredential = strings.TrimSpace(envHash)
		m.hash = m.envCredential
		m.envHash = true
	case strings.TrimSpace(envPassword) != "":
		pw := strings.TrimSpace(envPassword)
		if err := ValidateEnvPassword(pw); err != nil {
			return nil, err
		}
		h, err := auth.HashPassword(pw)
		if err != nil {
			return nil, fmt.Errorf("hash ADMIN_PASSWORD: %w", err)
		}
		m.envCredential = pw
		m.hash = h
		m.envHash = true
	}

	// Ensure a persisted signing secret.
	if len(m.secret) == 0 {
		if s, err := auth.GenerateSecret(); err == nil {
			if b, derr := base64.RawURLEncoding.DecodeString(s); derr == nil {
				m.secret = b
				af.Secret = s
				_ = saveAuthFile(m.path, af) // best-effort; regenerated next boot if it fails
			}
		}
	}
	return m, nil
}

// loadAuthFile reads auth.json. A missing file is not an error (first run); a
// file that exists but does not parse is.
func loadAuthFile(path string) (authFile, error) {
	var af authFile
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return af, nil
		}
		return af, fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, &af); err != nil {
		return af, fmt.Errorf("parse %s: %w (fix or remove the file while port 8080 is firewalled)", path, err)
	}
	return af, nil
}

func saveAuthFile(path string, af authFile) error {
	b, err := json.MarshalIndent(af, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func (m *authManager) isConfigured() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hash != ""
}

// sessionSecret returns the key that signs session cookies. With an
// environment credential it is HMAC-SHA256(secret, "env:"+credential), so
// changing ADMIN_PASSWORD or ADMIN_PASSWORD_HASH invalidates old sessions
// without storing anything new on disk.
func (m *authManager) sessionSecret() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.envCredential == "" {
		return m.secret
	}
	h := hmac.New(sha256.New, m.secret)
	h.Write([]byte("env:" + m.envCredential))
	return h.Sum(nil)
}

// setPassword hashes and persists a new admin password (first-run /setup) and
// rotates the signing secret, which invalidates all existing sessions.
func (m *authManager) setPassword(pw string) error {
	if err := auth.ValidatePassword(pw); err != nil {
		return err
	}
	h, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	sec, err := auth.GenerateSecret()
	if err != nil {
		return err
	}
	secBytes, err := base64.RawURLEncoding.DecodeString(sec)
	if err != nil {
		return err
	}
	if err := saveAuthFile(m.path, authFile{PasswordHash: h, Secret: sec}); err != nil {
		return err
	}
	m.mu.Lock()
	m.hash, m.secret, m.fails, m.lockUntil = h, secBytes, 0, time.Time{}
	m.mu.Unlock()
	return nil
}

// checkLogin verifies pw against the stored hash, applying a lockout after
// lockThreshold consecutive failures. The whole check → bcrypt → count sequence
// runs under loginMu, so concurrent requests cannot exceed the limit. remote is
// only used for the lockout log line. Returns (ok, retryAfter).
func (m *authManager) checkLogin(pw, remote string) (bool, time.Duration) {
	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	m.mu.Lock()
	hash := m.hash
	if !m.lockUntil.IsZero() && time.Now().Before(m.lockUntil) {
		wait := time.Until(m.lockUntil)
		m.mu.Unlock()
		return false, wait
	}
	m.mu.Unlock()

	ok := hash != "" && m.check(hash, pw)

	m.mu.Lock()
	defer m.mu.Unlock()
	if ok {
		m.fails, m.lockUntil = 0, time.Time{}
		return true, 0
	}
	m.fails++
	if m.fails >= lockThreshold {
		m.lockUntil = time.Now().Add(lockWindow)
		log.Printf("login locked out source=%s failures=%d", remote, m.fails)
		m.fails = 0
	}
	return false, 0
}

// --- middleware -------------------------------------------------------------

// publicPatterns are the exact ServeMux patterns reachable without a session.
// /static/ serves assets, /lang/ lets the login page switch language, and /ks/
// serves kickstart files to a netbooting appliance (gated by handleKickstart's
// deployment window instead of a session).
var publicPatterns = map[string]bool{
	"GET /login":             true,
	"POST /login":            true,
	"GET /setup":             true,
	"POST /setup":            true,
	"POST /logout":           true,
	"GET /healthz":           true,
	"GET /static/":           true,
	"GET /lang/{code}":       true,
	"GET /ks/{jobid}/{name}": true,
}

// authPublicPattern reports whether a matched ServeMux pattern is public.
func authPublicPattern(pattern string) bool { return publicPatterns[pattern] }

// requireAuth gates every non-public route behind a valid session and forces
// first-run setup when no password is configured. The decision is taken from
// the pattern the mux will actually route the request to, so the auth check and
// the router can never disagree about the path (the /static%2Fx bypass).
// Cross-origin protection is applied by http.CrossOriginProtection in Routes.
func (s *Server) requireAuth(mux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		if s.auth == nil || authPublicPattern(pattern) {
			next.ServeHTTP(w, r)
			return
		}
		if !s.auth.isConfigured() {
			s.authReject(w, r, "/setup")
			return
		}
		c, _ := r.Cookie(sessionCookie)
		if c == nil || !auth.ValidSession(s.auth.sessionSecret(), c.Value, time.Now()) {
			s.authReject(w, r, "/login")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// authReject sends the caller toward dest: an HX-Redirect for htmx, a 302 for
// top-level HTML navigations, and a plain 401 for fetch/XHR/SSE so client code
// can react.
func (s *Server) authReject(w http.ResponseWriter, r *http.Request, dest string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", dest)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Redirect(w, r, dest, http.StatusFound)
		return
	}
	http.Error(w, "authentication required", http.StatusUnauthorized)
}

// setSession issues the signed session cookie (HttpOnly, SameSite=Strict,
// Secure when served over TLS, absolute 30-day max-age, no idle timeout).
func (s *Server) setSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    auth.NewSession(s.auth.sessionSecret(), time.Now()),
		Path:     "/",
		MaxAge:   int(auth.SessionMaxAge.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isTLS(r),
	})
}

func (s *Server) clearSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isTLS(r),
	})
}

// isTLS reports whether this connection is TLS. X-Forwarded-Proto is not
// trusted: no proxy setup is supported, and any client could send it.
func isTLS(r *http.Request) bool {
	return r.TLS != nil
}

// PasswordConfigured reports whether an admin password is configured (from the
// environment or auth.json). main uses it to refuse starting with the removed
// AUTH_DISABLED set and an open /setup.
func (s *Server) PasswordConfigured() bool { return s.auth.isConfigured() }
