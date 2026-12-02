package deploy

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
