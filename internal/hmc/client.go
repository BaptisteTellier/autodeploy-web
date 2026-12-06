// Package hmc is a client for the Veeam Host Management (HMC) public REST API
// (v1), served by VSA and VIA appliances on port 10443 and authenticated with
// a bearer API key ("vhmk_...").
//
// The client only calls the endpoints listed in Endpoints (endpoints.go); a
// drift test checks that table against the saved spec. The key is never put
// in an error, a log line or a URL.
package hmc

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Port is the HMC API port on every appliance.
const Port = "10443"

// apiPrefix is prepended to every Endpoint path.
const apiPrefix = "/api/public/v1/"

const (
	// callTimeout bounds one attempt of a non-streaming call.
	callTimeout = 10 * time.Second
	// maxRespBytes caps every non-streaming response body.
	maxRespBytes = 1 << 20
	// errBodyBytes is how much of a non-problem error body is kept as Detail.
	errBodyBytes = 200
)

// Config describes one appliance.
type Config struct {
	// Host is the appliance IP or name.
	Host string
	// Key is the HMC API key (vhmk_...).
	Key string
	// BaseURL overrides "https://<Host>:10443" (tests).
	BaseURL string
	// Transport overrides the default transport (tests).
	Transport http.RoundTripper
}

// Client is one appliance seen through one key.
type Client struct {
	base   string
	key    string
	calls  *http.Client // bounded calls
	stream *http.Client // downloads: no client timeout, the context bounds them
}

// New builds a client without any network I/O.
//
// TLS verification is off: the appliances ship self-signed certificates, as
// the VBR client (internal/veeam) already assumes.
func New(cfg Config) *Client {
	base := cfg.BaseURL
	if base == "" {
		base = "https://" + net.JoinHostPort(cfg.Host, Port)
	}
	rt := cfg.Transport
	if rt == nil {
		rt = &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // self-signed appliance certificate
			TLSHandshakeTimeout: callTimeout,
		}
	}
	return &Client{
		base:   strings.TrimRight(base, "/"),
		key:    cfg.Key,
		calls:  &http.Client{Transport: rt, Timeout: callTimeout},
		stream: &http.Client{Transport: rt},
	}
}

// Sentinel errors. An *Error matches the first three with errors.Is.
var (
	ErrUnauthorized = errors.New("hmc: the API key was refused")
	ErrForbidden    = errors.New("hmc: the API key lacks a scope")
	ErrNotFound     = errors.New("hmc: not found")
	ErrUnreachable  = errors.New("hmc: appliance unreachable")
	// ErrNotReady is a 502, 503 or 504 from the appliance's web front end:
	// the Host Management service behind it is not running (yet).
	ErrNotReady = errors.New("hmc: the Host Management service is not ready")
	ErrTooLarge = fmt.Errorf("hmc: response exceeded %d MiB", maxRespBytes>>20)
)

// Error is a non-2xx answer from the appliance.
type Error struct {
	Status int
	// Type is ProblemDetails.exception.type (for example MfaNotConfigured).
	Type   string
	Detail string
	// RequiredScopes lists the scopes a 403 asks for.
	RequiredScopes []string
}

func (e *Error) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "hmc: HTTP %d", e.Status)
	if e.Type != "" {
		b.WriteString(" " + e.Type)
	}
	if e.Detail != "" {
		b.WriteString(": " + e.Detail)
	}
	if len(e.RequiredScopes) > 0 {
		b.WriteString(" (required scopes: " + strings.Join(e.RequiredScopes, ", ") + ")")
	}
	return b.String()
}

// Is maps the HTTP status to the sentinel errors.
func (e *Error) Is(target error) bool {
	switch target {
	case ErrUnauthorized:
		return e.Status == http.StatusUnauthorized
	case ErrForbidden:
		return e.Status == http.StatusForbidden
	case ErrNotFound:
		return e.Status == http.StatusNotFound
	case ErrNotReady:
		return e.Status == http.StatusBadGateway || e.Status == http.StatusServiceUnavailable || e.Status == http.StatusGatewayTimeout
	}
	return false
}

// problemDetails is the spec's ProblemDetails schema.
type problemDetails struct {
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	Status    int    `json:"status"`
	Exception struct {
		Type string `json:"type"`
	} `json:"exception"`
	RequiredScopes []string `json:"requiredScopes"`
}

// expand fills "{id}" in an endpoint path.
func expand(path string, args []string) string {
	for _, a := range args {
		path = strings.Replace(path, "{id}", url.PathEscape(a), 1)
	}
	return path
}

func (c *Client) newRequest(ctx context.Context, e Endpoint, args []string, body any) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, e.Method, c.base+apiPrefix+expand(e.Path, args), rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json, text/plain")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// retryable reports whether a call may be repeated after a network error:
// GET reads, PUT sets a whole value. POST and DELETE are never repeated.
func retryable(method string) bool {
	return method == http.MethodGet || method == http.MethodPut
}

// call sends one request and decodes the answer into out (nil: discard).
// out may be *string for a text/plain body or a bare JSON string.
func (c *Client) call(ctx context.Context, e Endpoint, args []string, body, out any) error {
	attempts := 1
	if retryable(e.Method) {
		attempts = 2
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		req, err := c.newRequest(ctx, e, args, body)
		if err != nil {
			return err
		}
		resp, err := c.calls.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lastErr = fmt.Errorf("%w: %s", ErrUnreachable, scrub(err))
			continue
		}
		return c.finish(resp, out)
	}
	return lastErr
}

// scrub keeps a transport error message short and without the URL query.
func scrub(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

func (c *Client) finish(resp *http.Response, out any) error {
	defer resp.Body.Close()
	lr := &io.LimitedReader{R: resp.Body, N: maxRespBytes + 1}
	data, err := io.ReadAll(lr)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrUnreachable, err)
	}
	if lr.N <= 0 {
		return ErrTooLarge
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return parseError(resp.StatusCode, resp.Header.Get("Content-Type"), data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if s, ok := out.(*string); ok && !strings.HasSuffix(mt, "json") {
		*s = string(data)
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("hmc: decode %s: %w", mt, err)
	}
	return nil
}

func parseError(status int, contentType string, data []byte) *Error {
	e := &Error{Status: status}
	mt, _, _ := mime.ParseMediaType(contentType)
	if strings.HasSuffix(mt, "json") {
		var pd problemDetails
		if json.Unmarshal(data, &pd) == nil && (pd.Status != 0 || pd.Exception.Type != "" || pd.Detail != "" || len(pd.RequiredScopes) > 0) {
			e.Type = pd.Exception.Type
			e.Detail = pd.Detail
			if e.Detail == "" && pd.Title != "about:blank" {
				e.Detail = pd.Title
			}
			e.RequiredScopes = pd.RequiredScopes
			return e
		}
		var s string
		if json.Unmarshal(data, &s) == nil {
			e.Detail = clip(s)
			return e
		}
	}
	if mt == "text/html" || strings.HasPrefix(strings.TrimSpace(string(data)), "<") {
		// An error page of the web front end (nginx): keep its title only.
		if m := htmlTitleRe.FindSubmatch(data); m != nil {
			e.Detail = clip(string(m[1]))
		}
		return e
	}
	e.Detail = clip(string(data))
	return e
}

var htmlTitleRe = regexp.MustCompile(`(?is)<title>\s*(.*?)\s*</title>`)

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > errBodyBytes {
		s = s[:errBodyBytes]
	}
	return s
}
