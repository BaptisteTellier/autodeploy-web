package deploy

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
)

// After a restart a deployment has no hypervisor connection: Remove cannot
// destroy its VMs, so it must keep their ids in the record (and name them in
// the log) instead of erasing the only pointer to them.
func TestRemoveAfterRestartKeepsVMIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deployments.db")
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Save(PersistedDeployment{View: View{
		ID: "d1", Kind: "vsa", State: StateFailed, CreatedAt: time.Unix(1, 0),
		Nodes: []NodeStatus{
			{Hostname: "vbr01", Role: "VSA", Step: "installing", VMID: "101", IP: "10.0.0.5"},
			{Hostname: "prx01", Role: "VIA-Proxy", Step: "failed"}, // never created
		},
	}}); err != nil {
		t.Fatal(err)
	}

	m := NewManager(s) // reloads the record: hv nil, as after a container restart
	d, ok := m.Get("d1")
	if !ok {
		t.Fatal("record not reloaded")
	}
	if d.View().HasHV {
		t.Fatal("reloaded deployment must report no hypervisor connection")
	}
	if _, err := m.Remove(context.Background(), "d1"); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	v := d.View()
	if v.State != StateRemoved {
		t.Errorf("state = %s, want removed", v.State)
	}
	if n := v.Nodes[0]; n.VMID != "101" || n.Step != StepVMKept || n.IP != "10.0.0.5" {
		t.Errorf("created node = %+v, want VMID 101 kept with step %s and its IP", n, StepVMKept)
	}
	if n := v.Nodes[1]; n.VMID != "" || n.Step != "removed" {
		t.Errorf("never-created node = %+v, want step removed", n)
	}
	log := strings.Join(d.Snapshot(), "\n")
	if !strings.Contains(log, "vbr01 (VM id 101)") {
		t.Errorf("log does not name the VM left behind:\n%s", log)
	}

	// The persisted record keeps the id too (survives the next restart).
	all, err := s.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if all[0].View.Nodes[0].VMID != "101" {
		t.Errorf("persisted VMID = %q, want 101", all[0].View.Nodes[0].VMID)
	}
}

// reloaded saves one failed deployment with a created VM and reloads it, as
// after a container restart.
func reloaded(t *testing.T, hasWirer bool) *Manager {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "deployments.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Save(PersistedDeployment{View: View{
		ID: "d1", Kind: "vsa", State: StateFailed, CreatedAt: time.Unix(1, 0), HasWirer: hasWirer,
		Nodes: []NodeStatus{{Hostname: "vbr01", Role: "VSA", Step: "installing", VMID: "101", IP: "10.0.0.5"}},
	}}); err != nil {
		t.Fatal(err)
	}
	return NewManager(s)
}

// A reloaded deployment given a hypervisor client again destroys its VMs on
// Remove; a second client is refused.
func TestAttachHVAfterRestart(t *testing.T) {
	m := reloaded(t, true)
	if v, _ := m.Get("d1"); !v.View().HasWirer {
		t.Error("HasWirer lost by the restart: Re-wire would not be offered")
	}
	hv := &mockHV{}
	if err := m.AttachHV("d1", hv); err != nil {
		t.Fatal(err)
	}
	if err := m.AttachHV("d1", &mockHV{}); err != ErrHasClient {
		t.Fatalf("second AttachHV: %v", err)
	}
	if err := m.AttachSpec("d1", Spec{HV: &mockHV{}}); err != ErrHasClient {
		t.Fatalf("AttachSpec over a client: %v", err)
	}
	n, err := m.Remove(context.Background(), "d1")
	if err != nil || n != 1 {
		t.Fatalf("Remove: %d %v", n, err)
	}
	if !strings.Contains(strings.Join(hv.calls, ","), "destroy:101") {
		t.Fatalf("VM not destroyed: %v", hv.calls)
	}
	if err := m.AttachHV("nope", hv); err == nil {
		t.Error("unknown id accepted")
	}
}

// AttachSpec makes RetryWire work again on a reloaded deployment.
func TestAttachSpecRetryWire(t *testing.T) {
	m := reloaded(t, true)
	if _, err := m.RetryWire("d1", time.Minute); err == nil {
		t.Fatal("RetryWire without a spec should fail")
	}
	spec := Spec{Label: "vsa", HV: &mockHV{}, Wirer: &mockWirer{},
		Nodes: []NodeDeploy{{Name: "vbr01", Role: "VSA", Ref: hypervisor.VMRef{ID: "101"}, IP: "10.0.0.5"}}}
	if err := m.AttachSpec("d1", spec); err != nil {
		t.Fatal(err)
	}
	if v, _ := m.Get("d1"); !v.View().HasHV {
		t.Error("AttachSpec did not attach the client")
	}
	d, err := m.RetryWire("d1", time.Minute)
	if err != nil {
		t.Fatalf("RetryWire: %v", err)
	}
	<-d.Done()
}
