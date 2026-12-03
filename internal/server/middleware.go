package server

import (
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

type statusRecorder struct {
	http.ResponseWriter
	code int
	n    int64
}

func (r *statusRecorder) WriteHeader(code int) {
	r.code = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	n, err := r.ResponseWriter.Write(b)
	r.n += int64(n)
	return n, err
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer (needed for
// SetReadDeadline on /login and /setup).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Printf("%s %s -> %d (%d bytes, %s)",
			r.Method, r.URL.EscapedPath(), rec.code, rec.n, time.Since(start))
	})
}

func recover_(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rv := recover(); rv != nil {
				log.Printf("PANIC %s %s: %v\n%s", r.Method, r.URL.Path, rv, debug.Stack())
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// ambiguousPathReason returns a non-empty reason when the escaped request path
// contains an encoding the app never needs and that could make the router and
// a path check disagree: an encoded slash, backslash, NUL, or an encoded dot
// segment ("%2e", "%2e%2e", ".%2e", "%2e.").
func ambiguousPathReason(escaped string) string {
	low := strings.ToLower(escaped)
	switch {
	case strings.Contains(low, "%2f"):
		return "encoded slash"
	case strings.Contains(low, "%5c"):
		return "encoded backslash"
	case strings.Contains(low, "%00"):
		return "encoded NUL"
	}
	if strings.Contains(low, "%2e") {
		for _, seg := range strings.Split(low, "/") {
			d := strings.ReplaceAll(seg, "%2e", ".")
			if d != seg && (d == "." || d == "..") {
				return "encoded dot segment"
			}
		}
	}
	return ""
}

// pathGuard rejects ambiguous encodings with 400 before any routing or auth
// decision (second layer behind route-pattern auth).
func pathGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reason := ambiguousPathReason(r.URL.EscapedPath()); reason != "" {
			log.Printf("pathGuard: rejected %s %s (%s)", r.Method, r.URL.EscapedPath(), reason)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeaders sets the hardening headers on every response, and
// Cache-Control: no-store on everything except the static assets.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		// same-origin, not no-referrer: with no-referrer browsers send
		// "Origin: null" on same-site form POSTs, and over plain HTTP they send no
		// Sec-Fetch-Site either, so CrossOriginProtection would reject the login.
		h.Set("Referrer-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
