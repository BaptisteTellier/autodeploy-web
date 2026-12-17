package server

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

// TestDeployViewJSON: an API client reads a deployment's nodes (steps, VM ids,
// IPs) and log as JSON; unknown ids and requests without a session are refused.
func TestDeployViewJSON(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	store, err := deploy.OpenStore(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	v := deploy.View{ID: "dep1", Kind: "vsa+proxy", State: deploy.StateDone, CreatedAt: time.Now(), FinishedAt: time.Now(),
		Nodes: []deploy.NodeStatus{
			{Hostname: "vsa-01", Role: "VSA", Step: "ready", VMID: "101", IP: "10.0.0.5", OutputID: "o1"},
			{Hostname: "via-01", Role: "VIA-Proxy", Step: "failed", VMID: "102", Error: "boom"},
		}}
	if err := store.Save(deploy.PersistedDeployment{View: v}); err != nil {
		t.Fatal(err)
	}
	s.deps.DeployManager = deploy.NewManager(store)

	get := func(path string, session bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if session {
			req.AddCookie(sessionCookieFor(s))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	w := get("/deploy/dep1/view.json", true)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("view: %d cache=%q %s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	var got struct {
		Deployment deploy.View `json:"deployment"`
		Lines      []string    `json:"lines"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Deployment.ID != "dep1" || got.Deployment.State != deploy.StateDone || len(got.Deployment.Nodes) != 2 {
		t.Fatalf("deployment: %+v", got.Deployment)
	}
	if n := got.Deployment.Nodes[0]; n.VMID != "101" || n.IP != "10.0.0.5" || n.Step != "ready" {
		t.Errorf("node 0: %+v", n)
	}
	if n := got.Deployment.Nodes[1]; n.Error != "boom" || n.Step != "failed" {
		t.Errorf("node 1: %+v", n)
	}
	if got.Lines == nil {
		t.Errorf("lines should be an array, got null")
	}

	if w := get("/deploy/nope/view.json", true); w.Code != 404 {
		t.Errorf("unknown id: %d", w.Code)
	}
	if w := get("/deploy/dep1/view.json", false); w.Code == 200 {
		t.Errorf("no session: got 200")
	}
}
