package server

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

// reloadedServer records failed deployments on a Nutanix host (no connection
// test, and a client that only dials on use) and reloads them as after a
// restart. host maps each deployment id to its recorded endpoint.
func reloadedServer(t *testing.T, host map[string]string) (*Server, http.Handler) {
	t.Helper()
	s, h := newConnServer(t)
	store, err := deploy.OpenStore(filepath.Join(t.TempDir(), "deployments.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for id, ep := range host {
		if err := store.Save(deploy.PersistedDeployment{View: deploy.View{
			ID: id, Kind: "vsa", State: deploy.StateFailed, CreatedAt: time.Unix(1, 0),
			Nodes: []deploy.NodeStatus{{Hostname: "vbr01", Role: "VSA", Step: "installing", VMID: "101"}},
			Form: deploy.FormSnapshot{Kind: "vsa", Provider: "nutanix", NodeOutputs: []string{"missing-build"},
				Text: map[string]string{"nx_endpoint": ep, "nx_port": "1", "nx_user": "admin", "nx_storage": "sc", "connection": "nx"}},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	s.deps.DeployManager = deploy.NewManager(store)
	return s, h
}

// TestReconnectAfterRestart: Remove, Retry and Re-wire of a reloaded
// deployment use the typed password or the saved connection (only for the
// recorded host), and keep today's fallback without any password.
func TestReconnectAfterRestart(t *testing.T) {
	s, h := reloadedServer(t, map[string]string{"d-none": "127.0.0.1", "d-saved": "127.0.0.1", "d-moved": "127.0.0.2", "d-typed": "127.0.0.1", "d-retry": "127.0.0.1"})

	// Without a saved connection the dialog asks the password and lists the VMs.
	page := connDo(t, s, h, "GET", "/deploy/d-none", nil).Body.String()
	if !strings.Contains(page, `id="reconnect-remove"`) || !strings.Contains(page, `name="nx_password"`) || !strings.Contains(page, "VM id 101") {
		t.Fatal("reconnect dialog missing")
	}
	// No password: the record is only marked removed, the VM id kept.
	if w := connDo(t, s, h, "POST", "/deploy/d-none/remove", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("fallback remove: %d %s", w.Code, w.Body)
	}
	if d, _ := s.deps.DeployManager.Get("d-none"); d.View().Nodes[0].VMID != "101" {
		t.Error("fallback dropped the VM id")
	}

	// A saved connection for the same host and user: no field, and Remove reconnects
	// (the client dials port 1 and fails, which proves it was used).
	f := url.Values{"connection_name": {"nx"}, "kind": {"hypervisor"}, "provider": {"nutanix"}, "nx_endpoint": {"127.0.0.1"},
		"nx_port": {"1"}, "nx_user": {"admin"}, "nx_password": {"Nx-S3cret"}, "save_password": {"1"}}
	if w := connDo(t, s, h, "POST", "/connections", f); w.Code != 200 {
		t.Fatalf("save connection: %d %s", w.Code, w.Body)
	}
	page = connDo(t, s, h, "GET", "/deploy/d-saved", nil).Body.String()
	if strings.Contains(page, `name="nx_password"`) || !strings.Contains(page, "same host and user as this deployment") {
		t.Error("saved password not offered")
	}
	if w := connDo(t, s, h, "POST", "/deploy/d-saved/remove", url.Values{}); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "VM 101") {
		t.Fatalf("remove with the saved password did not reconnect: %d %s", w.Code, w.Body)
	}

	// The recorded host differs from the connection's: the password is not used.
	page = connDo(t, s, h, "GET", "/deploy/d-moved", nil).Body.String()
	if !strings.Contains(page, `name="nx_password"`) {
		t.Error("moved host: the saved password is offered")
	}
	if w := connDo(t, s, h, "POST", "/deploy/d-moved/remove", url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("moved host: the saved password was used: %d %s", w.Code, w.Body)
	}

	// A typed password reconnects too.
	if w := connDo(t, s, h, "POST", "/deploy/d-typed/remove", url.Values{"nx_password": {"typed"}}); w.Code != http.StatusInternalServerError {
		t.Fatalf("typed password: %d %s", w.Code, w.Body)
	}

	// Retry rebuilds the spec: a missing build folder is reported, Remove still works.
	if w := connDo(t, s, h, "POST", "/deploy/d-retry/retry", url.Values{}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("retry with a missing build: %d %s", w.Code, w.Body)
	}
	if w := connDo(t, s, h, "POST", "/deploy/d-moved/retry", url.Values{}); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "/deploy?copy=") {
		t.Fatalf("retry without password: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := connDo(t, s, h, "POST", "/deploy/d-retry/remove", url.Values{}); w.Code != http.StatusInternalServerError {
		t.Fatalf("remove after a failed retry: %d %s", w.Code, w.Body)
	}
}
