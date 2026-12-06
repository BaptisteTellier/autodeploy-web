package hmc

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const testKey = "vhmk_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789AbCdEfGhIjKlMnOpQrStUvWxYz01"

func fake(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	return New(Config{Key: testKey, BaseURL: srv.URL})
}

func TestBearerAndPath(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
			t.Errorf("Authorization = %q", got)
		}
		if r.URL.Path != "/api/public/v1/services" || r.URL.Query().Get("offset") != "0" {
			t.Errorf("path = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"results":[{"name":"sshd","activity":"Running"}],"totalCount":1}`)
	})
	got, err := c.Services(context.Background())
	if err != nil || len(got.Results) != 1 || got.Results[0].Name != "sshd" {
		t.Fatalf("Services = %+v, %v", got, err)
	}
}

func TestErrors(t *testing.T) {
	cases := []struct {
		name, ctype, body string
		status            int
		want              error
		check             func(*Error) bool
	}{
		{"401 json string", "application/json", `"Unauthorized"`, 401, ErrUnauthorized,
			func(e *Error) bool { return e.Detail == "Unauthorized" }},
		{"403 scopes", "application/problem+json",
			`{"title":"Forbidden","status":403,"exception":{"type":"InsufficientScope"},"requiredScopes":["power"]}`, 403, ErrForbidden,
			func(e *Error) bool {
				return e.Type == "InsufficientScope" && len(e.RequiredScopes) == 1 && e.RequiredScopes[0] == "power"
			}},
		{"400 text", "text/plain", "offset is required", 400, nil,
			func(e *Error) bool { return e.Detail == "offset is required" }},
		{"404 problem", "application/problem+json", `{"status":404,"detail":"no task"}`, 404, ErrNotFound,
			func(e *Error) bool { return e.Detail == "no task" }},
		{"502 nginx page", "text/html",
			"<html>\r\n<head><title>502 Bad Gateway</title></head>\r\n<body>\r\n<center><h1>502 Bad Gateway</h1></center>\r\n<hr><center>nginx</center>\r\n</body>\r\n</html>\r\n",
			502, ErrNotReady, func(e *Error) bool { return e.Detail == "502 Bad Gateway" }},
		{"503 html no title", "text/html", "<html><body>down</body></html>", 503, ErrNotReady,
			func(e *Error) bool { return e.Detail == "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := fake(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.ctype)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			_, err := c.KeySelf(context.Background())
			var he *Error
			if !errors.As(err, &he) || he.Status != tc.status || !tc.check(he) {
				t.Fatalf("err = %#v", err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("errors.Is(%v, %v) = false", err, tc.want)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Fatal("error text contains the key")
			}
		})
	}
}

func TestTextAndBareString(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/v1/time/ntp/status":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "synchronised")
		case "/api/public/v1/supportBundles":
			if b, _ := io.ReadAll(r.Body); string(b) != `{"includeConfigDb":false}` {
				t.Errorf("bundle body = %s", b)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `"bundle-1"`)
		}
	})
	s, err := c.NTPStatus(context.Background())
	if err != nil || s != "synchronised" {
		t.Fatalf("NTPStatus = %q, %v", s, err)
	}
	id, err := c.CreateSupportBundle(context.Background())
	if err != nil || id != "bundle-1" {
		t.Fatalf("CreateSupportBundle = %q, %v", id, err)
	}
}

// dropOnce closes the first connection without an answer.
func dropOnce(t *testing.T) (*Client, *int32) {
	var hits int32
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"maxAgeDays":-1}`)
	})
	return c, &hits
}

func TestRetryRules(t *testing.T) {
	c, hits := dropOnce(t)
	if n, err := c.PasswordMaxAge(context.Background()); err != nil || n != -1 {
		t.Fatalf("GET after one drop = %d, %v", n, err)
	}
	if *hits != 2 {
		t.Fatalf("GET hits = %d, want 2", *hits)
	}

	c, hits = dropOnce(t)
	err := c.Reboot(context.Background())
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("POST after drop = %v, want ErrUnreachable", err)
	}
	if *hits != 1 {
		t.Fatalf("POST hits = %d, want 1 (never retried)", *hits)
	}
}

func TestUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	c := New(Config{Key: testKey, BaseURL: "https://" + addr})
	_, err = c.KeySelf(context.Background())
	if !errors.Is(err, ErrUnreachable) || strings.Contains(err.Error(), testKey) {
		t.Fatalf("err = %v", err)
	}
}

func TestResponseCap(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `"`+strings.Repeat("a", maxRespBytes+10)+`"`)
	})
	if _, err := c.NTPStatus(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestStreamedDownloadKeepsHeapLow(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("heap measure skipped in -short and under -race")
	}
	const size = 100 << 20
	chunk := make([]byte, 64<<10)
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			t.Error("Range header forwarded")
		}
		w.Header().Set("Content-Type", "application/zip")
		for sent := 0; sent < size; sent += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	d, err := c.OpenSupportBundle(context.Background(), "b1")
	if err != nil {
		t.Fatal(err)
	}
	n, err := io.Copy(io.Discard, d.Body)
	_ = d.Body.Close()
	if err != nil || n != size {
		t.Fatalf("copied %d, %v", n, err)
	}
	runtime.ReadMemStats(&after)
	if grow := int64(after.HeapInuse) - int64(before.HeapInuse); grow > 8<<20 {
		t.Fatalf("heap grew by %d MiB", grow>>20)
	}
}

func TestDownloadError(t *testing.T) {
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"status":404}`)
	})
	if _, err := c.OpenHardwareReport(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultBaseURL(t *testing.T) {
	c := New(Config{Host: "192.0.2.10", Key: testKey})
	if c.base != "https://192.0.2.10:10443" {
		t.Fatalf("base = %s", c.base)
	}
	if got := GeneratedScopes(true); got[len(got)-1] != "power" || len(got) != len(DefaultScopes)+1 {
		t.Fatalf("GeneratedScopes(true) = %v", got)
	}
}

// TestEveryMethodUsesItsRow calls every typed method once and checks that the
// set of requests sent equals the Endpoints table.
func TestEveryMethodUsesItsRow(t *testing.T) {
	var mu sync.Mutex
	got := map[Endpoint]bool{}
	c := fake(t, func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, apiPrefix)
		p = strings.Replace(p, "/x1", "/{id}", 1)
		if r.URL.RawQuery != "" {
			p += "?" + r.URL.RawQuery
		}
		mu.Lock()
		got[Endpoint{r.Method, p}] = true
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && (p == "time/timezones" || p == "supportBundles" || p == "monitoring/volumes"):
			_, _ = io.WriteString(w, `[]`)
		case r.Method == http.MethodGet && p == "time/ntp/status":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok")
		case r.Method == http.MethodGet || strings.HasPrefix(p, "supportBundles") || p == "logs/hardware/task":
			if strings.HasSuffix(p, "content") || p == "logs/hardware/file" {
				_, _ = io.WriteString(w, "file")
				return
			}
			if r.Method == http.MethodPost {
				_, _ = io.WriteString(w, `"id"`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	ctx := context.Background()
	steps := []func() error{
		func() error { _, err := c.KeySelf(ctx); return err },
		func() error { return c.RevokeSelf(ctx) },
		func() error { _, err := c.Appliance(ctx); return err },
		func() error { _, err := c.Time(ctx); return err },
		func() error { _, err := c.Timezones(ctx); return err },
		func() error { return c.SetTimezone(ctx, "Europe/Paris") },
		func() error { _, err := c.NTP(ctx); return err },
		func() error { return c.SetNTP(ctx, NTPConfig{}) },
		func() error { return c.SyncNTP(ctx) },
		func() error { _, err := c.NTPStatus(ctx); return err },
		func() error { _, err := c.PasswordMaxAge(ctx); return err },
		func() error { return c.SetPasswordMaxAge(ctx, -1) },
		func() error { _, err := c.ResourceUsage(ctx); return err },
		func() error { _, err := c.Volumes(ctx); return err },
		func() error { _, err := c.Syslog(ctx); return err },
		func() error { _, err := c.NodeExporter(ctx); return err },
		func() error { _, err := c.Services(ctx); return err },
		func() error { _, err := c.Events(ctx); return err },
		func() error { _, err := c.SupportBundles(ctx); return err },
		func() error { _, err := c.SupportBundle(ctx, "x1"); return err },
		func() error { _, err := c.CreateSupportBundle(ctx); return err },
		func() error { return c.DeleteSupportBundle(ctx, "x1") },
		func() error {
			d, err := c.OpenSupportBundle(ctx, "x1")
			if err == nil {
				_ = d.Body.Close()
			}
			return err
		},
		func() error { return c.StartHardwareReport(ctx) },
		func() error { _, err := c.HardwareReportStatus(ctx); return err },
		func() error {
			d, err := c.OpenHardwareReport(ctx)
			if err == nil {
				_ = d.Body.Close()
			}
			return err
		},
		func() error { return c.RescanStorage(ctx) },
		func() error { return c.Reboot(ctx) },
		func() error { return c.Shutdown(ctx) },
	}
	for i, step := range steps {
		if err := step(); err != nil {
			t.Errorf("step %d: %v", i, err)
		}
	}
	for _, e := range Endpoints {
		if !got[e] {
			t.Errorf("no method sent %s %s", e.Method, e.Path)
		}
	}
	if len(got) != len(Endpoints) {
		t.Errorf("sent %d distinct requests, table has %d", len(got), len(Endpoints))
	}
}
