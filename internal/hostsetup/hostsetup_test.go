package hostsetup

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
)

// fakeHMC is an appliance with a timezone and a password max age.
type fakeHMC struct {
	mu     sync.Mutex
	tz     string
	maxAge int
	puts   []string
	status int // forced status for keys/self (0 = 200)
	body   string
	// notReady answers keys/self with an nginx 502 page that many times first.
	notReady int
}

func (f *fakeHMC) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := strings.TrimPrefix(r.URL.Path, "/api/public/v1/")
	if p == "keys/self" && f.notReady > 0 {
		f.notReady--
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "<html><head><title>502 Bad Gateway</title></head><body>nginx</body></html>")
		return
	}
	if p == "keys/self" && f.status != 0 {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(f.status)
		_, _ = io.WriteString(w, f.body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + p {
	case "GET keys/self":
		_, _ = io.WriteString(w, `{"status":"Active"}`)
	case "GET time":
		_ = json.NewEncoder(w).Encode(map[string]any{"timezone": f.tz})
	case "GET time/timezones":
		_, _ = io.WriteString(w, `["Etc/UTC","Europe/Paris"]`)
	case "PUT time/timezone":
		var b struct{ Timezone string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.tz = b.Timezone
		f.puts = append(f.puts, "timezone")
		w.Header().Set("Content-Type", "text/plain")
	case "GET users/password/maxAge":
		_ = json.NewEncoder(w).Encode(map[string]int{"maxAgeDays": f.maxAge})
	case "PUT users/password/maxAge":
		var b struct{ MaxAgeDays int }
		_ = json.NewDecoder(r.Body).Decode(&b)
		f.maxAge = b.MaxAgeDays
		f.puts = append(f.puts, "maxAge")
	default:
		w.WriteHeader(404)
	}
}

func newSetup(t *testing.T, s Settings, f *fakeHMC) *Setup {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	st := New(s, func(string, int) (string, bool) { return "vhmk_test", true })
	st.Client = func(host, key string) *hmc.Client { return hmc.New(hmc.Config{Key: key, BaseURL: srv.URL}) }
	return st
}

func seedNode(name string) deploy.NodeDeploy {
	return deploy.NodeDeploy{Name: name, IP: "192.0.2.10", Seed: true}
}

func ip(n int) *int { return &n }

func byAction(rs []deploy.HostResult) map[string]deploy.HostResult {
	m := map[string]deploy.HostResult{}
	for _, r := range rs {
		m[r.Action] = r
	}
	return m
}

func TestValidMaxAge(t *testing.T) {
	for _, n := range []int{-1, 1, 365} {
		if !ValidMaxAge(n) {
			t.Errorf("%d refused", n)
		}
	}
	for _, n := range []int{0, -2, 366} {
		if ValidMaxAge(n) {
			t.Errorf("%d accepted", n)
		}
	}
}

func TestAppliesAndReadsBack(t *testing.T) {
	f := &fakeHMC{tz: "Etc/UTC", maxAge: 90}
	s := newSetup(t, Settings{Timezone: "Europe/Paris", MaxAgeDays: ip(-1)}, f)
	var lines []string
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(l string) { lines = append(lines, l) })
	r := byAction(out[0])
	if !r[ActionTimezone].OK || !r[ActionPasswordMaxAge].OK {
		t.Fatalf("results %+v", out[0])
	}
	if f.tz != "Europe/Paris" || f.maxAge != -1 {
		t.Fatalf("appliance tz=%s maxAge=%d", f.tz, f.maxAge)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "never expires") {
		t.Errorf("log: %v", lines)
	}
}

func TestNoWriteWhenAlreadySet(t *testing.T) {
	f := &fakeHMC{tz: "Europe/Paris", maxAge: -1}
	s := newSetup(t, Settings{Timezone: "Europe/Paris", MaxAgeDays: ip(-1)}, f)
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(string) {})
	if len(f.puts) != 0 {
		t.Fatalf("PUTs sent: %v", f.puts)
	}
	if r := byAction(out[0]); !r[ActionTimezone].OK || !strings.HasPrefix(r[ActionTimezone].Message, "already") {
		t.Errorf("results %+v", out[0])
	}
}

func TestUnknownTimezoneRefused(t *testing.T) {
	f := &fakeHMC{tz: "Etc/UTC"}
	s := newSetup(t, Settings{Timezone: "Mars/Olympus"}, f)
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(string) {})
	if r := byAction(out[0])[ActionTimezone]; r.OK || len(f.puts) != 0 {
		t.Fatalf("result %+v puts %v", r, f.puts)
	}
}

func TestFinalErrors(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{401, `{"status":401,"exception":{"type":"MfaNotConfigured"}}`, "MfaNotConfigured"},
		{403, `{"status":403,"requiredScopes":["time"]}`, "scope time"},
		{404, `{"status":404}`, "not available"},
	}
	for _, tc := range cases {
		f := &fakeHMC{status: tc.status, body: tc.body}
		s := newSetup(t, Settings{Timezone: "Europe/Paris"}, f)
		slept := 0
		s.Sleep = func(context.Context, time.Duration) error { slept++; return nil }
		out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(string) {})
		r := out[0][0]
		if r.Action != ActionKey || r.OK || !strings.Contains(r.Message, tc.want) {
			t.Errorf("%d: %+v", tc.status, r)
		}
		if slept != 0 {
			t.Errorf("%d: retried an HTTP answer", tc.status)
		}
	}
}

func TestUnreachableStopsAtLimit(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	_ = ln.Close()
	s := New(Settings{Timezone: "Europe/Paris"}, func(string, int) (string, bool) { return "vhmk_test", true })
	s.Client = func(host, key string) *hmc.Client { return hmc.New(hmc.Config{Key: key, BaseURL: "https://" + addr}) }
	clock := time.Unix(0, 0)
	s.Now = func() time.Time { return clock }
	slept := 0
	s.Sleep = func(_ context.Context, d time.Duration) error { slept++; clock = clock.Add(d); return nil }
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(string) {})
	if r := out[0][0]; r.OK || !strings.Contains(r.Message, "did not answer") {
		t.Fatalf("result %+v", r)
	}
	if want := int(ProbeLimit/ProbeInterval) - 1; slept != want {
		t.Errorf("slept %d times, want %d", slept, want)
	}
}

func TestNodesAreIndependent(t *testing.T) {
	f := &fakeHMC{tz: "Etc/UTC"}
	s := newSetup(t, Settings{Timezone: "Europe/Paris"}, f)
	s.keys = func(_ string, n int) (string, bool) { return "vhmk_test", n != 1 }
	nodes := []deploy.NodeDeploy{seedNode("a"), seedNode("b"), {Name: "legacy", IP: "192.0.2.11"}}
	out := s.Run(context.Background(), "d1", nodes, func(string) {})
	if !out[0][0].OK {
		t.Errorf("node 0: %+v", out[0])
	}
	if out[1][0].Action != ActionKey || out[1][0].OK {
		t.Errorf("node 1: %+v", out[1])
	}
	if _, ran := out[2]; ran {
		t.Error("non-seed node processed")
	}
}

func TestEmptySettingsDoNothing(t *testing.T) {
	s := New(Settings{}, func(string, int) (string, bool) { t.Fatal("key asked"); return "", false })
	if out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(string) {}); len(out) != 0 {
		t.Fatalf("out %v", out)
	}
}

// TestG1FinishSeedKeysShareField enforces rule G1 (one value, two appliers):
// a Finish setting that is also a seed or shared config key must name that
// config field in SeededFinishSettings, so the step defaults to the build's
// value instead of a second, independent source.
func TestG1FinishSeedKeysShareField(t *testing.T) {
	seed := map[string]string{}
	for _, k := range append(append([]string(nil), config.SharedKeys...), config.SeedKeys...) {
		seed[strings.ToLower(k)] = k
	}
	for _, k := range FinishSettings {
		key, isSeed := seed[strings.ToLower(k)]
		field, mapped := SeededFinishSettings[k]
		switch {
		case isSeed && !mapped:
			t.Errorf("%s is a seed key and a Finish setting but is not in SeededFinishSettings", k)
		case mapped && field != key:
			t.Errorf("%s maps to config field %q, want %q", k, field, key)
		case mapped && !isSeed:
			t.Errorf("%s is in SeededFinishSettings but is not a seed key", k)
		}
	}
}

// A node without a form override gets its own build timezone; a node with
// no build timezone is left alone.
func TestNodeTimezoneDefault(t *testing.T) {
	f := &fakeHMC{tz: "Etc/UTC", maxAge: 90}
	s := newSetup(t, Settings{NodeTimezones: map[int]string{0: "Europe/Paris"}}, f)
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa"), seedNode("via")}, func(string) {})
	if r := byAction(out[0])[ActionTimezone]; !r.OK || f.tz != "Europe/Paris" {
		t.Fatalf("node 0: %+v, appliance tz=%s", out[0], f.tz)
	}
	if _, ok := byAction(out[1])[ActionTimezone]; ok {
		t.Errorf("node 1 has no build timezone but got a timezone result: %+v", out[1])
	}
}

// The form override wins over the build value.
func TestTimezoneOverrideWins(t *testing.T) {
	st := Settings{Timezone: "UTC", NodeTimezones: map[int]string{0: "Europe/Paris"}}
	if got := st.TimezoneFor(0); got != "UTC" {
		t.Fatalf("TimezoneFor(0) = %q, want UTC", got)
	}
	if (Settings{NodeTimezones: map[int]string{0: ""}}).Empty() != true {
		t.Error("empty node timezones must count as empty")
	}
	if (Settings{NodeTimezones: map[int]string{1: "UTC"}}).Empty() {
		t.Error("a node timezone must not count as empty")
	}
}

func TestDescribe(t *testing.T) {
	cases := map[string]error{
		"Security Officer": &hmc.Error{Status: 403, Type: "SecofApprovalRequired"},
		"not allowed":      &hmc.Error{Status: 403},
		"stopped":          context.Canceled,
		"did not answer":   context.DeadlineExceeded,
		"HTTP 500":         &hmc.Error{Status: 500},
		"refused the key":  &hmc.Error{Status: 401, Type: "GenericError"},
	}
	for want, err := range cases {
		if got := Describe(err); !strings.Contains(got, want) {
			t.Errorf("Describe(%v) = %q, want %q", err, got, want)
		}
	}
	if Describe(nil) != "" {
		t.Error("Describe(nil)")
	}
}

func TestNoIPAndInvalidMaxAge(t *testing.T) {
	f := &fakeHMC{maxAge: 30}
	s := newSetup(t, Settings{MaxAgeDays: ip(0)}, f)
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{{Name: "noip", Seed: true}, seedNode("vsa")}, func(string) {})
	if r := out[0][0]; r.OK || !strings.Contains(r.Message, "IP") {
		t.Errorf("no IP: %+v", r)
	}
	if r := out[1][0]; r.OK || !strings.Contains(r.Message, "invalid") || len(f.puts) != 0 {
		t.Errorf("invalid max age: %+v puts %v", r, f.puts)
	}
}

// On first boot the Host Management service starts after the Veeam REST API:
// its front end answers 502 until then, which the probe must wait out.
func TestNotReadyIsRetried(t *testing.T) {
	f := &fakeHMC{tz: "Etc/UTC", notReady: 2}
	s := newSetup(t, Settings{Timezone: "Europe/Paris"}, f)
	slept := 0
	s.Sleep = func(context.Context, time.Duration) error { slept++; return nil }
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(string) {})
	if r := byAction(out[0])[ActionTimezone]; !r.OK {
		t.Fatalf("result %+v", out[0])
	}
	if slept != 2 {
		t.Errorf("slept %d times, want 2", slept)
	}
}

func TestNotReadyStopsAtLimit(t *testing.T) {
	f := &fakeHMC{notReady: 1 << 30}
	s := newSetup(t, Settings{Timezone: "Europe/Paris"}, f)
	clock := time.Unix(0, 0)
	s.Now = func() time.Time { return clock }
	s.Sleep = func(_ context.Context, d time.Duration) error { clock = clock.Add(d); return nil }
	var lines []string
	out := s.Run(context.Background(), "d1", []deploy.NodeDeploy{seedNode("vsa")}, func(l string) { lines = append(lines, l) })
	r := out[0][0]
	if r.OK || !strings.Contains(r.Message, "not ready (HTTP 502)") {
		t.Fatalf("result %+v", r)
	}
	if strings.Contains(strings.Join(lines, "\n"), "<html") {
		t.Errorf("the log holds the HTML error page: %q", lines)
	}
}
