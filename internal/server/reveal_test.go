package server

import (
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

// TestDeployReveal: POST /deploy/{id}/reveal answers the VSA admin password of
// a done deployment, never cached; 409 when not done; 404 once the build
// output is gone or when the topology has no VSA.
func TestDeployReveal(t *testing.T) {
	s, h := newSeedServer(t)
	store, err := deploy.OpenStore(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seedOutput(t, s, "out1", map[string]any{"VeeamAdminIsTempPassword": true})
	rec := func(id string, st deploy.State, role, out string) {
		v := deploy.View{ID: id, Kind: "vsa", State: st, CreatedAt: time.Now(), FinishedAt: time.Now(),
			Nodes: []deploy.NodeStatus{{Hostname: "vsa-out1", Role: role, Step: "ready", IP: "10.0.0.5", OutputID: out}}}
		if err := store.Save(deploy.PersistedDeployment{View: v}); err != nil {
			t.Fatal(err)
		}
	}
	rec("done1", deploy.StateDone, "VSA", "out1")
	rec("fail1", deploy.StateFailed, "VSA", "out1")
	rec("gone1", deploy.StateDone, "VSA", "out-missing")
	rec("hr1", deploy.StateDone, "VIA-HR", "out1")
	s.deps.DeployManager = deploy.NewManager(store)

	post := func(id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/deploy/"+id+"/reveal", nil)
		req.AddCookie(sessionCookieFor(s))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	w := post("done1")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("done: %d cache=%q %s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	var got struct {
		User      string `json:"user"`
		Password  string `json:"password"`
		Temporary bool   `json:"temporary"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.User != "veeamadmin" || got.Password != "Adm1n!Passw0rd#xyz" || !got.Temporary {
		t.Errorf("reveal answer: %+v", got)
	}
	for id, want := range map[string]int{"fail1": 409, "gone1": 404, "hr1": 404, "nope": 404} {
		if w := post(id); w.Code != want {
			t.Errorf("%s: %d, want %d (%s)", id, w.Code, want, w.Body)
		}
	}
	if w := post("gone1"); !strings.Contains(w.Body.String(), "no longer available") {
		t.Errorf("gone: %s", w.Body)
	}

	// The result card renders without the password in the page.
	p := getPage(t, s, h, "/deploy/done1", "en")
	if !strings.Contains(p, `id="result-card"`) || !strings.Contains(p, "https://10.0.0.5/") {
		t.Error("result card missing")
	}
	if strings.Contains(p, "Adm1n!Passw0rd") {
		t.Error("password leaked into the page")
	}
	_ = os.RemoveAll(filepath.Join(s.deps.DataDir, "output", "out1"))
	if w := post("done1"); w.Code != 404 {
		t.Errorf("output removed: %d", w.Code)
	}
}

// TestFailureHintBanner: a known error text gets the "Possible cause" line
// above the raw error; an unknown one shows the raw error only.
func TestFailureHintBanner(t *testing.T) {
	s, h := newSeedServer(t)
	store, err := deploy.OpenStore(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for id, msg := range map[string]string{"ipuse": "IP in use: 10.0.0.5:443", "other": "veeam: HTTP 500 GET /x: boom"} {
		v := deploy.View{ID: id, Kind: "vsa", State: deploy.StateFailed, CreatedAt: time.Now(), Error: msg,
			Nodes: []deploy.NodeStatus{{Hostname: "vsa-01", Role: "VSA", Step: "failed"}}}
		if err := store.Save(deploy.PersistedDeployment{View: v}); err != nil {
			t.Fatal(err)
		}
	}
	s.deps.DeployManager = deploy.NewManager(store)
	for _, lang := range []string{"en", "fr"} {
		p := getPage(t, s, h, "/deploy/ipuse", lang)
		if !strings.Contains(p, `id="failure-hint"`) || !strings.Contains(p, template.HTMLEscapeString(translate(lang, "hint.ip_in_use"))) ||
			!strings.Contains(p, "IP in use: 10.0.0.5:443") {
			t.Errorf("%s: hint or raw error missing", lang)
		}
		if p := getPage(t, s, h, "/deploy/other", lang); strings.Contains(p, `id="failure-hint"`) || !strings.Contains(p, "HTTP 500") {
			t.Errorf("%s: unknown error should show the raw text only", lang)
		}
	}
}
