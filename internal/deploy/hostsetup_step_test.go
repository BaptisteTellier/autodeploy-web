package deploy

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeHostSetup struct {
	mu       sync.Mutex
	deployID string
	nodes    int
	block    chan struct{} // when set, Run waits on it or on ctx
	results  map[int][]HostResult
}

func (f *fakeHostSetup) Run(ctx context.Context, id string, nodes []NodeDeploy, log func(string)) map[int][]HostResult {
	f.mu.Lock()
	f.deployID, f.nodes = id, len(nodes)
	f.mu.Unlock()
	log("host setup ran")
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
		}
	}
	return f.results
}

func TestHostSetupFailuresDoNotFailTheRun(t *testing.T) {
	hs := &fakeHostSetup{results: map[int][]HostResult{
		0: {{Action: "Timezone", OK: false, Message: "HMC refused the key"}, {Action: "PasswordMaxAge", OK: true}},
		7: {{Action: "Timezone", OK: true}}, // out of range: ignored
	}}
	w := &mockWirer{}
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: &mockHV{}, PowerOn: true, Wirer: w, HostSetup: hs})
	waitDone(t, d)
	v := d.View()
	if v.State != StateDone {
		t.Fatalf("state %q, want done", v.State)
	}
	if hs.deployID != v.ID || hs.nodes != 2 {
		t.Errorf("Run got id %q nodes %d", hs.deployID, hs.nodes)
	}
	r := v.Nodes[0].HostSetup
	if r["Timezone"].OK || r["Timezone"].Message == "" || !r["PasswordMaxAge"].OK {
		t.Errorf("node 0 results: %+v", r)
	}
	if v.Nodes[1].HostSetup != nil {
		t.Errorf("node 1 results: %+v", v.Nodes[1].HostSetup)
	}
	if !w.called {
		t.Error("wiring skipped after host setup")
	}
}

func TestHostSetupSkippedWhenNotPoweredOn(t *testing.T) {
	hs := &fakeHostSetup{}
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: &mockHV{}, PowerOn: false, HostSetup: hs})
	waitDone(t, d)
	if hs.nodes != 0 {
		t.Error("host setup ran without power-on")
	}
}

func TestStopDuringHostSetupCancels(t *testing.T) {
	hs := &fakeHostSetup{block: make(chan struct{})}
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: &mockHV{}, PowerOn: true, HostSetup: hs})
	for i := 0; i < 500; i++ {
		hs.mu.Lock()
		started := hs.nodes > 0
		hs.mu.Unlock()
		if started {
			break
		}
		waitALittle()
	}
	m.Cancel(d.ID)
	waitDone(t, d)
	if s := d.View().State; s != StateCanceled {
		t.Fatalf("state %q, want canceled", s)
	}
}

func TestAppendAuditPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "deployments.db")
	st, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st)
	m.dial = noDial
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: &mockHV{}, PowerOn: false})
	waitDone(t, d)
	if err := m.AppendAudit(d.ID, "host: NTP set to pool.ntp.org"); err != nil {
		t.Fatal(err)
	}
	if err := m.AppendAudit("missing", "x"); err == nil {
		t.Error("unknown deployment accepted")
	}
	_ = st.Close()

	st2, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	m2 := NewManager(st2)
	d2, ok := m2.Get(d.ID)
	if !ok {
		t.Fatal("record not reloaded")
	}
	if !strings.Contains(strings.Join(d2.Snapshot(), "\n"), "NTP set to pool.ntp.org") {
		t.Error("audit line lost after reload")
	}
}

func waitALittle() { time.Sleep(10 * time.Millisecond) }
