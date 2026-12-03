package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

func TestKickstartRouteIsPublic(t *testing.T) {
	if !authPublicPattern("GET /ks/{jobid}/{name}") {
		t.Error("/ks/ must be reachable without a session (a netbooting appliance cannot sign in)")
	}
	if authPublicPattern("POST /ks/{jobid}/open") {
		t.Error("opening a kickstart window must require a session")
	}
}

func TestKsAllowedIn(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	view := func(state deploy.State, finished time.Time, remote bool, jobs ...string) deploy.View {
		return deploy.View{State: state, FinishedAt: finished, Form: deploy.FormSnapshot{RemoteKS: remote, NodeOutputs: jobs}}
	}
	cases := []struct {
		name  string
		views []deploy.View
		want  bool
	}{
		{"no deployment", nil, false},
		{"pending", []deploy.View{view(deploy.StatePending, time.Time{}, true, "j1")}, true},
		{"running", []deploy.View{view(deploy.StateRunning, time.Time{}, true, "j0", "j1")}, true},
		{"failed", []deploy.View{view(deploy.StateFailed, now.Add(-time.Minute), true, "j1")}, false},
		{"canceled", []deploy.View{view(deploy.StateCanceled, now.Add(-time.Minute), true, "j1")}, false},
		{"removed", []deploy.View{view(deploy.StateRemoved, now.Add(-time.Minute), true, "j1")}, false},
		{"done 10 min ago", []deploy.View{view(deploy.StateDone, now.Add(-10*time.Minute), true, "j1")}, true},
		{"done 20 min ago", []deploy.View{view(deploy.StateDone, now.Add(-20*time.Minute), true, "j1")}, false},
		{"not remote kickstart", []deploy.View{view(deploy.StateRunning, time.Time{}, false, "j1")}, false},
		{"other job", []deploy.View{view(deploy.StateRunning, time.Time{}, true, "j2")}, false},
	}
	for _, c := range cases {
		if got := ksAllowedIn(c.views, "j1", now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// TestKickstartServedOnlyInWindow: with no deployment the file is refused; a
// manual open serves it until it expires; the snapshot and non-.cfg files are
// never served.
func TestKickstartServedOnlyInWindow(t *testing.T) {
	dir := t.TempDir()
	jobDir := filepath.Join(dir, "output", "job1")
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(jobDir, "vbr-ks.cfg"), []byte("KS-BODY"), 0o600)
	_ = os.WriteFile(filepath.Join(jobDir, jobConfigName), []byte("SECRET"), 0o600)

	s := &Server{deps: Deps{DataDir: dir}}
	serve := func(name string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/ks/job1/"+name, nil)
		r.SetPathValue("jobid", "job1")
		r.SetPathValue("name", name)
		w := httptest.NewRecorder()
		s.handleKickstart(w, r)
		return w
	}

	if w := serve("vbr-ks.cfg"); w.Code != http.StatusNotFound {
		t.Errorf("closed window: got %d, want 404", w.Code)
	}
	s.manualKS().open("job1", time.Now())
	if w := serve("vbr-ks.cfg"); w.Code != http.StatusOK || w.Body.String() != "KS-BODY" {
		t.Errorf("open window: %d %q, want 200 KS-BODY", w.Code, w.Body.String())
	}
	if w := serve(jobConfigName); w.Code != http.StatusNotFound {
		t.Errorf("config snapshot must 404, got %d", w.Code)
	}
	if w := serve("evil.txt"); w.Code != http.StatusNotFound {
		t.Errorf("non-.cfg must 404, got %d", w.Code)
	}
	// Expired manual window.
	if s.manualKS().allowed("job1", time.Now().Add(ksGrace+time.Second)) {
		t.Error("manual window must expire after ksGrace")
	}
}
