package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
)

const hmcDepID = "0b7c8a3e-1111-4222-8333-944455556666"

// fakeHMC is an appliance that accepts the keys in valid. fail maps a path
// (without the API prefix and query) to the status it answers.
type fakeHMC struct {
	mu      sync.Mutex
	valid   map[string]bool
	fail    map[string]int
	revoked []string
	calls   []string // "METHOD path body" of every write
	big     int64    // size of the support bundle download
	srv     *httptest.Server
}

func newFakeHMC(t *testing.T, keys ...string) *fakeHMC {
	f := &fakeHMC{valid: map[string]bool{}, fail: map[string]int{}}
	for _, k := range keys {
		f.valid[k] = true
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeHMC) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	problem := func(code int, typ string, scopes []string) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": code, "exception": map[string]string{"type": typ}, "requiredScopes": scopes})
	}
	if !f.valid[key] {
		problem(401, "GenericError", nil)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/public/v1/")
	if r.Method != http.MethodGet {
		b, _ := io.ReadAll(r.Body)
		f.calls = append(f.calls, strings.TrimSpace(r.Method+" "+p+" "+string(b)))
	}
	if code := f.fail[p]; code != 0 {
		problem(code, "GenericError", []string{"monitoring"})
		return
	}
	js := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
	switch p {
	case "keys/self":
		js(map[string]any{"name": "k", "permission": map[string]any{"scopes": []string{"time", "monitoring"}}, "expiresUtcUnix": time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC).Unix()})
	case "keys/self/revoke":
		f.revoked = append(f.revoked, key)
		delete(f.valid, key)
		w.WriteHeader(204)
	case "appliance":
		js(map[string]any{"productName": "Veeam Software Appliance", "productVersion": "13.2.0.1", "hostName": "vsa-01", "applianceType": "VSA"})
	case "time":
		js(map[string]any{"timezone": "Europe/Paris", "unixtimeLocal": 1700000000})
	case "time/ntp":
		js(map[string]any{"servers": []map[string]any{{"type": "server", "server": "pool.example"}}})
	case "time/ntp/status":
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("synchronised"))
	case "users/password/maxAge":
		js(map[string]any{"maxAgeDays": -1})
	case "monitoring/resourceUsage":
		js(map[string]any{"cpuCount": 4, "cpuTotalUsage": 7, "totalRam": 8 << 30, "freeRam": 2 << 30})
	case "monitoring/volumes":
		js([]map[string]any{{"name": "g", "storageGroupItems": []map[string]any{{"displayName": "root", "totalSizeBytes": 100 << 30, "usedSizeBytes": 10 << 30}}}})
	case "monitoring/syslog", "monitoring/nodeExporter":
		js(map[string]any{"status": "Disabled"})
	case "services":
		js(map[string]any{"results": []map[string]any{{"name": "veeam-a", "activity": "active"}, {"name": "veeam-b", "activity": "failed"}}, "totalCount": 2})
	case "events":
		js(map[string]any{"results": []map[string]any{{"timestampUtc": 1700000000, "severity": "Info", "userName": "admin", "description": "Logged in"}}})
	case "supportBundles":
		if r.Method == http.MethodPost {
			js("b-1")
			return
		}
		js([]map[string]any{{"id": "b-1", "status": "Success", "fileSize": 1234, "finishTimeUtc": 1700000000}})
	case "supportBundles/b-1":
		w.WriteHeader(204)
	case "supportBundles/b-1/content":
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Length", strconv.FormatInt(f.big, 10))
		f.mu.Unlock()
		_, _ = io.CopyN(w, zeroReader{}, f.big)
		f.mu.Lock()
	case "time/timezones":
		js([]string{"Europe/Paris", "UTC"})
	case "time/timezone", "users/password/maxAge/x", "time/ntp/sync", "storage/rescan", "appliance/reboot", "appliance/shutdown":
		w.WriteHeader(204)
	case "logs/hardware/task":
		if r.Method == http.MethodPost {
			w.WriteHeader(204)
			return
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

// hmcServer is a server with one done seed deployment (node 0 eligible,
// node 1 without build output) and a key store.
func hmcServer(t *testing.T, f *fakeHMC, state deploy.State) (*Server, http.Handler, *hmc.KeyStore) {
	t.Helper()
	s, h := newSeedServer(t)
	ks := withKeyStore(t, s)
	st, err := deploy.OpenStore(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	v := deploy.View{ID: hmcDepID, Kind: "vsa", State: state, CreatedAt: time.Now(), Seed: true, Nodes: []deploy.NodeStatus{
		{Hostname: "vsa-01", Role: "VSA", Step: "ready", IP: "10.0.0.1", OutputID: "seed1"},
		{Hostname: "vsa-02", Role: "VSA", Step: "ready", IP: "10.0.0.2"},
	}}
	if err := st.Save(deploy.PersistedDeployment{View: v, Lines: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	s.deps.DeployManager = deploy.NewManager(st)
	s.hmcNew = func(host, key string) *hmc.Client {
		return hmc.New(hmc.Config{Host: host, Key: key, BaseURL: f.srv.URL})
	}
	return s, h, ks
}

func hmcDo(t *testing.T, s *Server, h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.AddCookie(sessionCookieFor(s))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const nodeURL = "/deploy/" + hmcDepID + "/nodes/0/host"

func TestHMCNodeRendersStatus(t *testing.T) {
	key := "vhmk_" + strings.Repeat("k", 64)
	f := newFakeHMC(t, key)
	s, h, _ := hmcServer(t, f, deploy.StateDone)
	hmcOutput(t, s, "seed1", key)

	rec := hmcDo(t, s, h, "GET", nodeURL, nil)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, body)
	}
	for _, want := range []string{`id="hmc-0"`, "13.2.0.1", "Europe/Paris", "pool.example", "never expires", "veeam-b", "failed", "1 / 2 services running", "Logged in", "vhmk_••••" + hmc.Last4(key), "2027-01-02", "https://10.0.0.1:10443", "generated at build"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment lacks %q", want)
		}
	}
	if strings.Contains(body, key) {
		t.Error("the key is in the response")
	}
	if strings.Contains(body, "Forget key") {
		t.Error("Forget offered for a build key")
	}
	if strings.Contains(body, "<html") {
		t.Error("fragment rendered with the page layout")
	}
	// The build's NTP server differs from the appliance's.
	seedOutput(t, s, "seed1", map[string]any{"NtpServer": []string{"ntp.build"}, "Users": nil})
	if body := hmcDo(t, s, h, "GET", nodeURL, nil).Body.String(); !strings.Contains(body, "Differs from the build") || !strings.Contains(body, "ntp.build") {
		t.Error("NTP difference not shown")
	}
}

func TestHMCNodeErrorsNever401(t *testing.T) {
	key := "vhmk_" + strings.Repeat("e", 64)
	cases := []struct {
		name  string
		setup func(f *fakeHMC, s *Server)
		want  string
	}{
		{"no key", func(f *fakeHMC, s *Server) {}, "No Host Management API key"},
		{"refused", func(f *fakeHMC, s *Server) { hmcOutput(t, s, "seed1", key); delete(f.valid, key) }, "refused the key (401)"},
		{"not 13.2", func(f *fakeHMC, s *Server) { hmcOutput(t, s, "seed1", key); f.fail["keys/self"] = 404 }, "13.2 or later"},
		{"missing scope", func(f *fakeHMC, s *Server) { hmcOutput(t, s, "seed1", key); f.fail["monitoring/volumes"] = 403 }, "lacks the scope: monitoring"},
		{"unreachable", func(f *fakeHMC, s *Server) { hmcOutput(t, s, "seed1", key); f.srv.Close() }, "did not answer on port 10443"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeHMC(t, key)
			s, h, _ := hmcServer(t, f, deploy.StateDone)
			c.setup(f, s)
			rec := hmcDo(t, s, h, "GET", nodeURL, nil)
			if rec.Code != 200 {
				t.Fatalf("status %d", rec.Code)
			}
			if !strings.Contains(htmlUnescape(rec.Body.String()), c.want) {
				t.Errorf("body lacks %q", c.want)
			}
		})
	}
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&#39;", "'", "&amp;", "&", "&#34;", `"`).Replace(s)
}

func TestHMCNodeRefusals(t *testing.T) {
	f := newFakeHMC(t)
	s, h, _ := hmcServer(t, f, deploy.StateRemoved)
	if rec := hmcDo(t, s, h, "GET", nodeURL, nil); rec.Code != 404 {
		t.Errorf("removed deployment: %d", rec.Code)
	}
	s, h, _ = hmcServer(t, f, deploy.StateDone)
	for _, p := range []string{"/deploy/" + hmcDepID + "/nodes/1/host", "/deploy/" + hmcDepID + "/nodes/9/host", "/deploy/" + hmcDepID + "/nodes/x/host", "/deploy/nope/nodes/0/host"} {
		if rec := hmcDo(t, s, h, "GET", p, nil); rec.Code != 404 {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	// The detail page offers the block for node 0 only.
	p := getPage(t, s, h, "/deploy/"+hmcDepID, "en")
	if !strings.Contains(p, `hx-get="`+nodeURL+`"`) || strings.Contains(p, "/nodes/1/host") {
		t.Error("detail page: block shown for the wrong nodes")
	}
}

func TestHMCPasteAndForget(t *testing.T) {
	good := "vhmk_" + strings.Repeat("p", 64)
	bad := "vhmk_" + strings.Repeat("q", 64)
	f := newFakeHMC(t, good)
	s, h, ks := hmcServer(t, f, deploy.StateDone)

	for _, c := range []struct{ key, want string }{
		{"not-a-key", "This is not a Host Management API key"},
		{bad, "Key not saved"},
	} {
		rec := hmcDo(t, s, h, "POST", nodeURL+"/key", url.Values{"key": {c.key}})
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("paste %q: %d, body lacks %q", c.key[:5], rec.Code, c.want)
		}
		if strings.Contains(rec.Body.String(), c.key) {
			t.Error("pasted key echoed back")
		}
	}
	if _, err := ks.Info(hmcDepID, 0); err == nil {
		t.Fatal("a refused key was stored")
	}

	rec := hmcDo(t, s, h, "POST", nodeURL+"/key", url.Values{"key": {good}})
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Key checked and saved") || !strings.Contains(body, "Forget key") || strings.Contains(body, good) {
		t.Fatalf("paste good key: %d", rec.Code)
	}
	r, err := ks.Info(hmcDepID, 0)
	if err != nil || r.Source != hmc.SourcePasted || r.ExpiresAt.Year() != 2027 || len(r.Scopes) != 2 {
		t.Fatalf("stored record %+v, %v", r, err)
	}

	rec = hmcDo(t, s, h, "POST", nodeURL+"/forget", url.Values{})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Key revoked and deleted") {
		t.Fatalf("forget: %d", rec.Code)
	}
	if len(f.revoked) != 1 || f.revoked[0] != good {
		t.Error("key not revoked on the appliance")
	}
	if _, err := ks.Info(hmcDepID, 0); err == nil {
		t.Error("key file kept after forget")
	}
	d, _ := s.deps.DeployManager.Get(hmcDepID)
	log := strings.Join(d.Snapshot(), "\n")
	if !strings.Contains(log, "pasted a Host Management API key ending in "+hmc.Last4(good)) || !strings.Contains(log, "revoked and forgot") {
		t.Errorf("audit lines missing:\n%s", log)
	}
	if strings.Contains(log, good) {
		t.Error("key in the deployment log")
	}

	// A build key cannot be forgotten.
	hmcOutput(t, s, "seed1", good)
	f.valid[good] = true
	if rec := hmcDo(t, s, h, "POST", nodeURL+"/forget", url.Values{}); !strings.Contains(rec.Body.String(), "Only a pasted key") {
		t.Error("build key forgotten")
	}
}

func TestHMCPasteWithoutStore(t *testing.T) {
	f := newFakeHMC(t)
	s, h, _ := hmcServer(t, f, deploy.StateDone)
	s.deps.HMCKeys = nil
	rec := hmcDo(t, s, h, "POST", nodeURL+"/key", url.Values{"key": {"vhmk_" + strings.Repeat("z", 64)}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Keys cannot be saved") {
		t.Errorf("no store: %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `name="key"`) {
		t.Error("paste form offered without a key store")
	}
}

// TestHMCNodeI18nKeys: every key the block uses exists in both languages.
func TestHMCNodeI18nKeys(t *testing.T) {
	raw, err := viewsFS.ReadFile("views/hmc_node.html")
	if err != nil {
		t.Fatal(err)
	}
	keys := regexp.MustCompile(`t "(hmc\.[a-z0-9_.]+)"`).FindAllStringSubmatch(string(raw), -1)
	list := []string{"hmc.key.source_build", "hmc.key.source_pasted", "hmc.block.title", "hmc.block.loading"}
	for _, k := range keys {
		list = append(list, k[1])
	}
	src, _ := os.ReadFile("hmc_handlers.go")
	act, _ := os.ReadFile("hmc_actions.go")
	src = append(src, act...)
	for _, k := range regexp.MustCompile(`"(hmc\.(?:err|key|act)\.[a-z0-9_]+)"`).FindAllStringSubmatch(string(src), -1) {
		list = append(list, k[1])
	}
	if len(list) < 30 {
		t.Fatalf("only %d keys found", len(list))
	}
	for _, k := range list {
		if en, fr := translate("en", k), translate("fr", k); en == k || fr == k {
			t.Errorf("key %s missing (en %q fr %q)", k, en, fr)
		}
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func TestHMCActions(t *testing.T) {
	key := "vhmk_" + strings.Repeat("a", 64)
	f := newFakeHMC(t, key)
	s, h, _ := hmcServer(t, f, deploy.StateDone)
	hmcOutput(t, s, "seed1", key)
	act := func(name string, v url.Values) string {
		t.Helper()
		rec := hmcDo(t, s, h, "POST", nodeURL+"/action/"+name, v)
		if rec.Code != 200 {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		return htmlUnescape(rec.Body.String())
	}
	cases := []struct {
		name string
		form url.Values
		call string
	}{
		{"ntp", url.Values{"servers": {"ntp1.example, 10.0.0.5"}}, `PUT time/ntp {"servers":[{"type":"server","server":"ntp1.example","options":[]},{"type":"server","server":"10.0.0.5","options":[]}]}`},
		{"ntp-sync", url.Values{}, "POST time/ntp/sync "},
		{"timezone", url.Values{"timezone": {"UTC"}}, `PUT time/timezone {"timezone":"UTC"}`},
		{"max-age", url.Values{"days": {"90"}, "confirm": {"VSA-01"}}, `PUT users/password/maxAge {"maxAgeDays":90}`},
		{"rescan", url.Values{}, "POST storage/rescan "},
		{"bundle-create", url.Values{}, `POST supportBundles {"includeConfigDb":false}`},
		{"bundle-delete", url.Values{"bundle": {"b-1"}}, "DELETE supportBundles/b-1 "},
		{"hardware", url.Values{}, "POST logs/hardware/task "},
		{"reboot", url.Values{"confirm": {"vsa-01"}}, "POST appliance/reboot "},
		{"shutdown", url.Values{"confirm": {"vsa-01"}}, "POST appliance/shutdown "},
	}
	for _, c := range cases {
		f.calls = nil
		body := act(c.name, c.form)
		if len(f.calls) != 1 || f.calls[0] != strings.TrimSpace(c.call) {
			t.Errorf("%s: calls %q, want %q", c.name, f.calls, c.call)
		}
		if !strings.Contains(body, "Done.") && !strings.Contains(body, "Request sent") {
			t.Errorf("%s: no success notice", c.name)
		}
	}
	d, _ := s.deps.DeployManager.Get(hmcDepID)
	log := strings.Join(d.Snapshot(), "\n")
	for _, want := range []string{"set the NTP servers to ntp1.example, 10.0.0.5", "set the timezone to UTC", "set the password maximum age to 90 days", "asked the appliance to reboot", "deleted the support bundle b-1"} {
		if !strings.Contains(log, "Host management · vsa-01: "+want) {
			t.Errorf("audit lacks %q", want)
		}
	}

	// Refusals happen before any HMC write.
	for _, c := range []struct {
		name string
		form url.Values
		want string
	}{
		{"max-age", url.Values{"days": {"90"}, "confirm": {"vsa-02"}}, "hostname typed does not match"},
		{"reboot", url.Values{}, "hostname typed does not match"},
		{"shutdown", url.Values{"confirm": {"other"}}, "hostname typed does not match"},
		{"max-age", url.Values{"days": {"0"}, "confirm": {"vsa-01"}}, "must be -1"},
		{"timezone", url.Values{"timezone": {"Mars/Base"}}, "unknown timezone"},
		{"ntp", url.Values{"servers": {"bad host!"}}, "1 to 10 NTP server"},
		{"ntp", url.Values{"servers": {""}}, "1 to 10 NTP server"},
		{"bundle-delete", url.Values{"bundle": {"../x"}}, "Unknown support bundle"},
	} {
		f.calls = nil
		if body := act(c.name, c.form); !strings.Contains(body, c.want) {
			t.Errorf("%s %v: body lacks %q", c.name, c.form, c.want)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s %v: HMC written: %q", c.name, c.form, f.calls)
		}
	}
	if rec := hmcDo(t, s, h, "POST", nodeURL+"/action/format-disk", url.Values{}); rec.Code != 404 {
		t.Errorf("unknown action: %d", rec.Code)
	}
}

func TestHMCActionErrorNot401(t *testing.T) {
	key := "vhmk_" + strings.Repeat("b", 64)
	f := newFakeHMC(t, key)
	s, h, _ := hmcServer(t, f, deploy.StateDone)
	hmcOutput(t, s, "seed1", key)
	f.fail["storage/rescan"] = 401
	rec := hmcDo(t, s, h, "POST", nodeURL+"/action/rescan", url.Values{})
	if rec.Code != 200 || !strings.Contains(htmlUnescape(rec.Body.String()), "Not done:") {
		t.Errorf("status %d", rec.Code)
	}
}

func TestHMCBundlesCard(t *testing.T) {
	key := "vhmk_" + strings.Repeat("c", 64)
	f := newFakeHMC(t, key)
	s, h, _ := hmcServer(t, f, deploy.StateDone)
	hmcOutput(t, s, "seed1", key)
	rec := hmcDo(t, s, h, "GET", nodeURL+"/bundles", nil)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, `id="hmc-bundles-0"`) || !strings.Contains(body, "/bundles/b-1/download") {
		t.Fatalf("bundles card: %d", rec.Code)
	}
	if strings.Contains(body, "every 5s") {
		t.Error("card polls although no bundle is running")
	}
	// The download link looks like the other buttons, and a refresh button
	// re-reads the card alone.
	if !strings.Contains(body, `download class="ad-btn ad-btn-secondary hmc-btn"`) {
		t.Error("the bundle download link is not styled as a button")
	}
	if !strings.Contains(body, `hx-get="/deploy/`) || !strings.Contains(body, `/bundles" hx-target="#hmc-bundles-0"`) {
		t.Error("the bundles card has no refresh button")
	}
}

// TestHMCDownloadStreams: a 100 MiB bundle goes through without being held in
// memory.
func TestHMCDownloadStreams(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("large download; heap figures are not meaningful under -race")
	}
	key := "vhmk_" + strings.Repeat("d", 64)
	f := newFakeHMC(t, key)
	f.big = 100 << 20
	s, h, _ := hmcServer(t, f, deploy.StateDone)
	hmcOutput(t, s, "seed1", key)

	req := httptest.NewRequest("GET", nodeURL+"/bundles/b-1/download", nil)
	req.AddCookie(sessionCookieFor(s))
	pr, pw := io.Pipe()
	w := &pipeWriter{h: http.Header{}, w: pw}
	var before runtime.MemStats
	var peak atomic.Uint64
	runtime.GC()
	runtime.ReadMemStats(&before)
	done := make(chan int64)
	go func() {
		n, _ := io.Copy(io.Discard, pr)
		done <- n
	}()
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		for {
			select {
			case <-stop:
				return
			default:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				if m.HeapAlloc > peak.Load() {
					peak.Store(m.HeapAlloc)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	h.ServeHTTP(w, req)
	_ = pw.Close()
	n := <-done
	close(stop)
	<-sampled
	if n != f.big {
		t.Fatalf("got %d bytes, want %d (status %d)", n, f.big, w.code)
	}
	if w.h.Get("Content-Length") != strconv.FormatInt(f.big, 10) || !strings.Contains(w.h.Get("Content-Disposition"), "support-bundle-vsa-01-b-1.zip") {
		t.Errorf("headers %v", w.h)
	}
	if grow := int64(peak.Load()) - int64(before.HeapAlloc); grow > 8<<20 {
		t.Errorf("heap grew by %d MiB", grow>>20)
	}
}

type pipeWriter struct {
	h    http.Header
	w    io.Writer
	code int
}

func (p *pipeWriter) Header() http.Header         { return p.h }
func (p *pipeWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeWriter) WriteHeader(c int)           { p.code = c }
