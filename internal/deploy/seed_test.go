package deploy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
)

// seedManager returns a Manager whose seed timings are milliseconds and whose
// dial stub accepts connections for the given IPs only (any port).
func seedManager(t *testing.T, accept ...string) *Manager {
	t.Helper()
	m := newTestManager()
	m.SetWorkDir(t.TempDir())
	m.seedPoll = 2 * time.Millisecond
	m.mismatchWindow = 30 * time.Millisecond
	m.cleanupTimeout = 2 * time.Second
	m.seedSettle = 10 * time.Millisecond
	set := map[string]bool{}
	for _, ip := range accept {
		set[ip] = true
	}
	m.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		if set[host] {
			return fakeConn{}, nil
		}
		return nil, context.DeadlineExceeded
	}
	return m
}

// seedNode builds a static seed node with a real (tiny) seed file on disk.
func seedNode(t *testing.T, name, output, ip string) NodeDeploy {
	t.Helper()
	p := filepath.Join(t.TempDir(), name+"_seed.iso")
	if err := os.WriteFile(p, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	return NodeDeploy{
		Name: name, Role: "VSA", Disks: []int{256, 256}, IP: ip, Seed: true,
		SeedPath: p, BaseISOPath: "/data/iso/vsa.iso", OutputID: output,
		MAC: "02:aa:bb:cc:dd:01",
	}
}

func seedSpec(hv hypervisor.Hypervisor, nodes ...NodeDeploy) Spec {
	return Spec{
		Label: "seed", Nodes: nodes, HV: hv, SkipIPCheck: true,
		VM: hypervisor.VMSpec{CPUs: 2, MemoryMiB: 4096, Bridge: "vmbr0", UEFI: true},
	}
}

func okReady(context.Context, NodeDeploy, string, func(string)) error { return nil }

func callsOf(hv *mockHV) []string {
	hv.mu.Lock()
	defer hv.mu.Unlock()
	return append([]string(nil), hv.calls...)
}

// indexOf returns the position of the first call with the given prefix, or -1.
func indexOf(calls []string, prefix string) int {
	for i, c := range calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

func TestSeedFlowOrderAndPowerOn(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1")
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.PowerOn = false // a seed node boots whatever the box says
	var readyIP string
	spec.Ready = func(_ context.Context, n NodeDeploy, ip string, _ func(string)) error {
		readyIP = ip
		return nil
	}
	d, err := m.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, d)
	v := d.View()
	if v.State != StateDone {
		t.Fatalf("state %s err %q log %v", v.State, v.Error, d.Snapshot())
	}
	if readyIP != "10.0.0.1" {
		t.Errorf("Ready ip = %q", readyIP)
	}
	calls := callsOf(hv)
	// Order: installer, seed upload, create, attach 0 and 1, boot order, power on,
	// detach seed, detach installer, delete.
	order := []string{"findiso:vsa.iso", "upload:/data/iso/vsa.iso", "upload:", "create:vsa-01", "attach0:101:local:iso//data/iso/vsa.iso", "attach1:101:local:iso/", "bootdiskthencd:101", "poweron:101", "detach1:101", "detach0:101", "delete:local:iso/"}
	last := -1
	for _, want := range order {
		idx := -1
		for i := last + 1; i < len(calls); i++ {
			if strings.HasPrefix(calls[i], want) {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("call %q missing or out of order in %v", want, calls)
		}
		last = idx
	}
	// The seed is uploaded from the work copy under its unique name, not from the output.
	seedUpload := calls[indexOf(calls[indexOf(calls, "upload:/data/iso/vsa.iso")+1:], "upload:")+indexOf(calls, "upload:/data/iso/vsa.iso")+1]
	if !strings.Contains(seedUpload, "adw-"+short8(d.ID)+"-0-seed.iso") {
		t.Errorf("seed upload %q lacks the unique name", seedUpload)
	}
	// Seed state, node step, MAC on the VM, local copy removed.
	if n := v.Nodes[0]; n.SeedState != SeedDeleted || n.Step != "ready" || n.OutputID != "outA" || !strings.HasPrefix(n.SeedRef, "local:iso/") {
		t.Errorf("node = %+v", n)
	}
	if got := hv.specs[0].MAC; got != "02:aa:bb:cc:dd:01" {
		t.Errorf("VMSpec.MAC = %q", got)
	}
	if _, err := os.Stat(m.deployWorkDir(d.ID)); !os.IsNotExist(err) {
		t.Errorf("local seed copy not removed: %v", err)
	}
	// Readiness ran although wiring is off: the node reached "ready" through it.
}

func TestSeedInterfaceNameLeavesMACEmpty(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1")
	n := seedNode(t, "vsa-01", "outA", "10.0.0.1")
	n.MAC, n.IfName = "", "enp6s18"
	spec := seedSpec(hv, n)
	spec.Ready = okReady
	d, _ := m.Start(spec)
	waitDone(t, d)
	if d.View().State != StateDone {
		t.Fatalf("state %s", d.View().State)
	}
	if hv.specs[0].MAC != "" {
		t.Errorf("interface-name seed must leave VMSpec.MAC empty, got %q", hv.specs[0].MAC)
	}
}

func TestSeedNilReadySettles(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1")
	m.seedSettle = 60 * time.Millisecond
	start := time.Now()
	d, _ := m.Start(seedSpec(hv, seedNode(t, "via-01", "outA", "10.0.0.1"))) // Ready == nil
	waitDone(t, d)
	if d.View().State != StateDone || time.Since(start) < 60*time.Millisecond {
		t.Fatalf("state %s after %s: the settle delay must apply", d.View().State, time.Since(start))
	}
	// ErrSettle from the hook behaves the same.
	hv2 := &mockHV{}
	spec := seedSpec(hv2, seedNode(t, "via-02", "outB", "10.0.0.1"))
	spec.Ready = func(context.Context, NodeDeploy, string, func(string)) error { return ErrSettle }
	start = time.Now()
	d2, _ := m.Start(spec)
	waitDone(t, d2)
	if d2.View().State != StateDone || time.Since(start) < 60*time.Millisecond {
		t.Fatalf("ErrSettle: state %s after %s", d2.View().State, time.Since(start))
	}
}

func TestSeedCleanupOnReadyFailure(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1")
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = func(context.Context, NodeDeploy, string, func(string)) error { return errors.New("boom") }
	d, _ := m.Start(spec)
	waitDone(t, d)
	v := d.View()
	if v.State != StateFailed || !strings.Contains(v.Error, "boom") {
		t.Fatalf("state %s err %q", v.State, v.Error)
	}
	calls := callsOf(hv)
	if indexOf(calls, "detach1:101") < 0 || indexOf(calls, "detach0:101") < indexOf(calls, "detach1:101") || indexOf(calls, "delete:") < 0 {
		t.Errorf("clean-up must detach seed, installer, then delete: %v", calls)
	}
	if v.Nodes[0].SeedState != SeedDeleted {
		t.Errorf("SeedState = %q", v.Nodes[0].SeedState)
	}
}

func TestSeedCleanupOnStop(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1")
	started := make(chan struct{})
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = func(ctx context.Context, _ NodeDeploy, _ string, _ func(string)) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	d, _ := m.Start(spec)
	<-started
	m.Cancel(d.ID)
	waitDone(t, d)
	v := d.View()
	if v.State != StateCanceled {
		t.Fatalf("state %s err %q", v.State, v.Error)
	}
	// The run context was canceled, yet the clean-up (own context) completed.
	if indexOf(callsOf(hv), "delete:") < 0 || v.Nodes[0].SeedState != SeedDeleted {
		t.Errorf("seed not cleaned after STOP: %v / %+v", callsOf(hv), v.Nodes[0])
	}
}

func TestSeedCleanupWhenALaterNodeFailsToDeploy(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1")
	n2 := seedNode(t, "vsa-02", "outB", "10.0.0.2")
	n2.BaseISOPath = "/data/iso/bad.iso"
	hv.uploadErr = "/data/iso/bad.iso"
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"), n2)
	spec.Ready = okReady
	d, _ := m.Start(spec)
	waitDone(t, d)
	v := d.View()
	if v.State != StateFailed {
		t.Fatalf("state %s", v.State)
	}
	// Node 1's seed was uploaded before node 2 failed: the run-end clean-up removes it.
	if v.Nodes[0].SeedState != SeedDeleted || indexOf(callsOf(hv), "delete:") < 0 {
		t.Errorf("node 0 = %+v, calls %v", v.Nodes[0], callsOf(hv))
	}
}

func TestSeedDeleteFailedThenRemoveRetries(t *testing.T) {
	hv := &mockHV{deleteErr: errors.New("403 forbidden")}
	m := seedManager(t, "10.0.0.1")
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = okReady
	d, _ := m.Start(spec)
	waitDone(t, d)
	v := d.View()
	if v.State != StateDone || v.Nodes[0].SeedState != SeedDeleteFailed {
		t.Fatalf("state %s node %+v", v.State, v.Nodes[0])
	}
	// The deployment keeps its record: Delete refuses, MarkSeedCleared clears.
	if err := m.Delete(d.ID); !errors.Is(err, ErrSeedLeft) {
		t.Fatalf("Delete = %v, want ErrSeedLeft", err)
	}
	// Remove retries the delete (now allowed) before destroying the VM.
	hv.mu.Lock()
	hv.deleteErr = nil
	hv.mu.Unlock()
	if _, err := m.Remove(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	if got := d.View().Nodes[0].SeedState; got != SeedDeleted {
		t.Errorf("after Remove SeedState = %q", got)
	}
	if err := m.Delete(d.ID); err != nil {
		t.Errorf("Delete after clean-up: %v", err)
	}
}

func TestSeedMarkClearedAndPruning(t *testing.T) {
	hv := &mockHV{deleteErr: errors.New("403")}
	m := seedManager(t, "10.0.0.1")
	m.SetKeepCompleted(1)
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = okReady
	d, _ := m.Start(spec)
	waitDone(t, d)
	// Two more finished classic deployments exceed the cap of 1.
	for i := 0; i < 2; i++ {
		c, _ := m.Start(Spec{Label: "c", Nodes: twoNodes(), HV: &mockHV{}, SkipIPCheck: true})
		waitDone(t, c)
	}
	if _, ok := m.Get(d.ID); !ok {
		t.Fatal("pruning dropped a deployment whose seed is still on the hypervisor")
	}
	if err := m.MarkSeedCleared(d.ID); err != nil {
		t.Fatal(err)
	}
	if got := d.View().Nodes[0].SeedState; got != SeedDeleted {
		t.Fatalf("SeedState = %q after MarkSeedCleared", got)
	}
	c, _ := m.Start(Spec{Label: "c", Nodes: twoNodes(), HV: &mockHV{}, SkipIPCheck: true})
	waitDone(t, c)
	if _, ok := m.Get(d.ID); ok {
		t.Error("once cleared, the deployment is prunable again")
	}
	// MarkSeedCleared refuses a running deployment.
	block := make(chan struct{})
	spec2 := seedSpec(&mockHV{}, seedNode(t, "vsa-02", "outB", "10.0.0.1"))
	spec2.Ready = func(ctx context.Context, _ NodeDeploy, _ string, _ func(string)) error {
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil
	}
	r, _ := m.Start(spec2)
	if err := m.MarkSeedCleared(r.ID); err == nil {
		t.Error("MarkSeedCleared must refuse a running deployment")
	}
	close(block)
	waitDone(t, r)
}

func TestSeedPendingIsPersistedBeforeUpload(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1")
	var seen NodeStatus
	hv.onUpload = func(p string) {
		if strings.HasPrefix(filepath.Base(p), "adw-") {
			seen = m.List()[0].Nodes[0]
		}
	}
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = okReady
	d, _ := m.Start(spec)
	waitDone(t, d)
	want := "adw-" + short8(d.ID) + "-0-seed.iso"
	if seen.SeedState != SeedPending || seen.SeedRef != want {
		t.Errorf("at upload time the node was %+v, want pending with ref %q", seen, want)
	}
}

func TestSeedCleanupResolvesBareNameThroughFindISO(t *testing.T) {
	// The seed upload fails (a crash at that point leaves the same record): the
	// pending SeedRef is a bare name, resolved with FindISO and then deleted.
	hv := &mockHV{uploadErrSeed: true, seedInLib: true}
	m := seedManager(t, "10.0.0.1")
	d, _ := m.Start(seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1")))
	waitDone(t, d)
	calls := callsOf(hv)
	want := "adw-" + short8(d.ID) + "-0-seed.iso"
	if indexOf(calls, "findiso:"+want) < 0 || indexOf(calls, "delete:local:iso/"+want) < 0 {
		t.Errorf("bare name not resolved and deleted: %v", calls)
	}
	if got := d.View().Nodes[0].SeedState; got != SeedDeleted {
		t.Errorf("SeedState = %q", got)
	}
	// Nothing in the library: nothing to delete, the record is closed.
	hv2 := &mockHV{uploadErrSeed: true}
	d2, _ := m.Start(seedSpec(hv2, seedNode(t, "vsa-02", "outB", "10.0.0.1")))
	waitDone(t, d2)
	if indexOf(callsOf(hv2), "delete:") >= 0 || d2.View().Nodes[0].SeedState != SeedDeleted {
		t.Errorf("calls %v node %+v", callsOf(hv2), d2.View().Nodes[0])
	}
}

func TestSeedIPMismatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mac, ifn string
		want     []string
	}{
		{"mac", "02:aa:bb:cc:dd:01", "", []string{"expected 10.0.0.1", "the hypervisor reports 10.0.0.99", "MAC 02:aa:bb:cc:dd:01 was written in the seed"}},
		{"ifname", "", "enp6s18", []string{"expected 10.0.0.1", "the hypervisor reports 10.0.0.99", "interface enp6s18 was written in the seed", "fall back to DHCP"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hv := &mockHV{ips: map[string]string{"101": "10.0.0.99"}}
			m := seedManager(t) // the expected IP never answers
			n := seedNode(t, "vsa-01", "outA", "10.0.0.1")
			n.MAC, n.IfName = tc.mac, tc.ifn
			spec := seedSpec(hv, n)
			spec.Ready = okReady
			d, _ := m.Start(spec)
			waitDone(t, d)
			v := d.View()
			if v.State != StateFailed {
				t.Fatalf("state %s err %q", v.State, v.Error)
			}
			for _, w := range tc.want {
				if !strings.Contains(v.Nodes[0].Error, w) {
					t.Errorf("node error %q lacks %q", v.Nodes[0].Error, w)
				}
			}
			if v.Nodes[0].Step != "failed" || v.Nodes[0].SeedState != SeedDeleted {
				t.Errorf("node = %+v: the run-end clean-up must still delete the seed", v.Nodes[0])
			}
		})
	}
}

func TestSeedMismatchNeedsTheSameAddressForTheWindow(t *testing.T) {
	// The hypervisor flips between two other addresses: no stable mismatch, so
	// the node waits until the expected IP answers.
	hv := &flipHV{mockHV: &mockHV{}, addrs: []string{"10.0.0.98", "10.0.0.99"}}
	m := seedManager(t)
	var answer sync.Map
	m.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
		if _, ok := answer.Load("up"); ok && strings.HasPrefix(addr, "10.0.0.1:") {
			return fakeConn{}, nil
		}
		return nil, context.DeadlineExceeded
	}
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = okReady
	d, _ := m.Start(spec)
	time.Sleep(150 * time.Millisecond) // several mismatch windows
	answer.Store("up", true)
	waitDone(t, d)
	if v := d.View(); v.State != StateDone {
		t.Fatalf("state %s err %q: alternating addresses are not a stable mismatch", v.State, v.Error)
	}
}

// flipHV reports a different address on each GetVMIP call.
type flipHV struct {
	*mockHV
	mu2   sync.Mutex
	n     int
	addrs []string
}

func (h *flipHV) GetVMIP(context.Context, hypervisor.VMRef) (string, error) {
	h.mu2.Lock()
	defer h.mu2.Unlock()
	h.n++
	return h.addrs[h.n%len(h.addrs)], nil
}

func TestSeedTimeoutHints(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mac, ifn string
		want     []string
	}{
		{"mac", "02:aa:bb:cc:dd:01", "", []string{"timed out", "possible IP mismatch: no address reported", "MAC 02:aa:bb:cc:dd:01 was written in the seed"}},
		{"ifname", "", "enp6s18", []string{"timed out", "possible IP mismatch: no address reported", "interface enp6s18 was written in the seed", "fall back to DHCP"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hv := &mockHV{} // reports no address at all (no guest agent)
			m := seedManager(t)
			n := seedNode(t, "vsa-01", "outA", "10.0.0.1")
			n.MAC, n.IfName = tc.mac, tc.ifn
			spec := seedSpec(hv, n)
			spec.WireTimeout = 80 * time.Millisecond
			spec.Ready = okReady
			d, _ := m.Start(spec)
			waitDone(t, d)
			v := d.View()
			if v.State != StateFailed {
				t.Fatalf("state %s err %q", v.State, v.Error)
			}
			for _, w := range tc.want {
				if !strings.Contains(v.Nodes[0].Error, w) {
					t.Errorf("node error %q lacks %q", v.Nodes[0].Error, w)
				}
			}
			if v.Nodes[0].SeedState != SeedDeleted {
				t.Errorf("seed must still be cleaned: %+v", v.Nodes[0])
			}
		})
	}
}

func TestSeedDHCPNodeWaitsForReportedAddress(t *testing.T) {
	hv := &mockHV{ips: map[string]string{"101": "10.0.0.7"}}
	m := seedManager(t, "10.0.0.7")
	n := seedNode(t, "vsa-01", "outA", "")
	n.DHCP, n.MAC = true, ""
	spec := seedSpec(hv, n)
	var got string
	spec.Ready = func(_ context.Context, _ NodeDeploy, ip string, _ func(string)) error { got = ip; return nil }
	d, _ := m.Start(spec)
	waitDone(t, d)
	v := d.View()
	if v.State != StateDone || got != "10.0.0.7" || v.Nodes[0].IP != "10.0.0.7" {
		t.Fatalf("state %s ready ip %q node %+v", v.State, got, v.Nodes[0])
	}
	// No address ever reported: the timeout names the guest agent, not a MAC.
	hv2 := &mockHV{}
	n2 := seedNode(t, "vsa-02", "outB", "")
	n2.DHCP, n2.MAC = true, ""
	spec2 := seedSpec(hv2, n2)
	spec2.WireTimeout = 60 * time.Millisecond
	d2, _ := m.Start(spec2)
	waitDone(t, d2)
	if e := d2.View().Nodes[0].Error; !strings.Contains(e, "guest agent") || strings.Contains(e, "MAC") {
		t.Errorf("DHCP timeout message = %q", e)
	}
}

func TestSeedNodesRunInParallel(t *testing.T) {
	const wait = 250 * time.Millisecond
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1", "10.0.0.2", "10.0.0.3")
	spec := seedSpec(hv,
		seedNode(t, "vsa-01", "o1", "10.0.0.1"),
		seedNode(t, "vsa-02", "o2", "10.0.0.2"),
		seedNode(t, "vsa-03", "o3", "10.0.0.3"))
	spec.Ready = func(ctx context.Context, _ NodeDeploy, _ string, _ func(string)) error {
		select {
		case <-time.After(wait):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	start := time.Now()
	d, _ := m.Start(spec)
	waitDone(t, d)
	if v := d.View(); v.State != StateDone {
		t.Fatalf("state %s err %q", v.State, v.Error)
	}
	if el := time.Since(start); el >= 2*wait {
		t.Errorf("3 nodes took %s, want < %s (sum would be %s)", el, 2*wait, 3*wait)
	}
}

func TestSeedFirstFailureCancelsOthers(t *testing.T) {
	hv := &mockHV{}
	m := seedManager(t, "10.0.0.1", "10.0.0.2")
	spec := seedSpec(hv, seedNode(t, "vsa-01", "o1", "10.0.0.1"), seedNode(t, "vsa-02", "o2", "10.0.0.2"))
	spec.Ready = func(ctx context.Context, n NodeDeploy, _ string, _ func(string)) error {
		if n.Name == "vsa-01" {
			return errors.New("boom")
		}
		select {
		case <-time.After(10 * time.Second):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	start := time.Now()
	d, _ := m.Start(spec)
	waitDone(t, d)
	v := d.View()
	if time.Since(start) > 3*time.Second {
		t.Fatalf("the second node was not cancelled (%s)", time.Since(start))
	}
	if v.State != StateFailed || !strings.Contains(v.Error, "vsa-01") || !strings.Contains(v.Error, "boom") {
		t.Fatalf("state %s err %q", v.State, v.Error)
	}
	if v.Nodes[1].Step != "canceled" {
		t.Errorf("node 2 step = %q, want canceled", v.Nodes[1].Step)
	}
	// Both seeds are cleaned by the run-end clean-up.
	if v.Nodes[0].SeedState != SeedDeleted || v.Nodes[1].SeedState != SeedDeleted {
		t.Errorf("seed states %q / %q", v.Nodes[0].SeedState, v.Nodes[1].SeedState)
	}
}

func TestSeedD16WarnsOnLiveOutputRefusesRetry(t *testing.T) {
	for _, tc := range []struct{ name, mac, ifn string }{
		{"mac", "02:aa:bb:cc:dd:01", ""},
		{"ifname-no-mac", "", "enp6s18"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hv := &mockHV{}
			m := seedManager(t, "10.0.0.1")
			mk := func() Spec {
				n := seedNode(t, "vsa-01", "outA", "10.0.0.1")
				n.MAC, n.IfName = tc.mac, tc.ifn
				s := seedSpec(hv, n)
				s.Ready = okReady
				return s
			}
			d, err := m.Start(mk())
			if err != nil {
				t.Fatal(err)
			}
			waitDone(t, d)

			// D16 is advisory for a new launch: the form is told, the launch runs.
			if got := m.SeedOutputUsers()["outA"]; got != d.ID {
				t.Fatalf("SeedOutputUsers[outA] = %q, want %s", got, d.ID)
			}
			second, err := m.Start(mk())
			if err != nil {
				t.Fatalf("second start of a live seed output refused: %v", err)
			}
			waitDone(t, second)
			if err := (&SeedInUseError{DeploymentID: d.ID}).Error(); err != "Remove deployment "+short8(d.ID)+" first" {
				t.Errorf("message = %q", err)
			}
			// A retry still refuses while the run's own VM exists.
			var inUse *SeedInUseError
			if _, err := m.Retry(d.ID); !errors.As(err, &inUse) {
				t.Fatalf("Retry before Remove = %v, want SeedInUseError", err)
			}
			// A different output is fine.
			other := seedSpec(hv, seedNode(t, "vsa-02", "outB", "10.0.0.1"))
			other.Ready = okReady
			o, err := m.Start(other)
			if err != nil {
				t.Fatalf("different output refused: %v", err)
			}
			waitDone(t, o)

			if _, err := m.Remove(context.Background(), d.ID); err != nil {
				t.Fatal(err)
			}
			d2, err := m.Retry(d.ID)
			if err != nil {
				t.Fatalf("Retry after Remove: %v", err)
			}
			waitDone(t, d2)
			if d2.View().State != StateDone {
				t.Errorf("retry state %s err %q", d2.View().State, d2.View().Error)
			}
			if d2.View().Nodes[0].SeedRef == d.View().Nodes[0].SeedRef {
				t.Error("a retry must upload a fresh, uniquely named seed")
			}
		})
	}
}

func TestSeedD16SurvivesRestart(t *testing.T) {
	store := newTestDeployStore(t)
	hv := &mockHV{}
	m := NewManager(store)
	m.dial = seedManager(t, "10.0.0.1").dial
	m.SetWorkDir(t.TempDir())
	m.seedPoll, m.seedSettle, m.cleanupTimeout = 2*time.Millisecond, 10*time.Millisecond, 2*time.Second
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = okReady
	d, _ := m.Start(spec)
	waitDone(t, d)

	// A new Manager on the same store: Spec is gone, NodeStatus.OutputID is not.
	m2 := NewManager(store)
	if got := m2.SeedOutputUsers()["outA"]; got != d.ID {
		t.Fatalf("after a restart the live seed output must still be reported: %q", got)
	}
	got, ok := m2.Get(d.ID)
	if !ok || got.View().Nodes[0].OutputID != "outA" || got.View().Nodes[0].SeedState != SeedDeleted {
		t.Fatalf("reloaded node = %+v", got.View().Nodes)
	}
	// The reloaded record has no hypervisor client: the page uses these two flags
	// to tell the user to delete the VM by hand before removing it.
	if rv := got.View(); !rv.Seed || rv.HasHV {
		t.Errorf("reloaded view Seed=%v HasHV=%v, want true/false", rv.Seed, rv.HasHV)
	}
	// Remove on it only marks it removed (nothing to destroy with)...
	if _, err := m2.Remove(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	// ...which is the user's word that the VM is gone (D16).
	if got := m2.SeedOutputUsers()["outA"]; got != "" {
		t.Fatalf("after Remove the output must be free again, still held by %q", got)
	}
}

func TestSeedStartValidation(t *testing.T) {
	m := seedManager(t)
	hv := &mockHV{}
	good := seedNode(t, "vsa-01", "outA", "10.0.0.1")

	noBase := good
	noBase.BaseISOPath = ""
	noSeed := good
	noSeed.SeedPath = ""
	noOut := good
	noOut.OutputID = ""
	both := good
	both.KSUrl = "http://h/ks"
	dup := seedNode(t, "vsa-02", "outA", "10.0.0.2")
	classic := NodeDeploy{Name: "c", Role: "VIA-Proxy", ISOPath: "/x.iso"}
	for name, nodes := range map[string][]NodeDeploy{
		"no base ISO":        {noBase},
		"no seed file":       {noSeed},
		"no output id":       {noOut},
		"seed and kickstart": {both},
		"same output twice":  {good, dup},
		"seed and classic":   {good, classic},
	} {
		if _, err := m.Start(Spec{Nodes: nodes, HV: hv}); err == nil {
			t.Errorf("%s: Start must refuse", name)
		}
	}
	// A driver that is not SeedCapable is refused (safety net behind SupportsSeed).
	if _, err := m.Start(Spec{Nodes: []NodeDeploy{good}, HV: plainHV{hv}}); err == nil || !strings.Contains(err.Error(), "cannot deploy configuration disks") {
		t.Errorf("non-SeedCapable hypervisor: %v", err)
	}
}

// plainHV hides the SeedCapable methods of a mockHV.
type plainHV struct{ hypervisor.Hypervisor }

// TestClassicAndKickstartNeverTouchSeedMethods: the seed code paths stay out of
// the classic and kickstart flows.
func TestClassicAndKickstartNeverTouchSeedMethods(t *testing.T) {
	hv := &mockHV{}
	m := newTestManager()
	d, _ := m.Start(Spec{Label: "x", Nodes: twoNodes(), HV: hv, PowerOn: true})
	waitDone(t, d)
	d2, _ := m.Start(Spec{Label: "ks", HV: hv, BootWait: time.Millisecond, Nodes: []NodeDeploy{
		{Name: "vsa-01", Role: "VSA", KSUrl: "http://h/ks/a/vbr-ks.cfg", BaseISOPath: "/data/iso/vsa.iso", Disks: []int{256}},
	}})
	waitDone(t, d2)
	for _, c := range callsOf(hv) {
		if strings.HasPrefix(c, "attach0:") || strings.HasPrefix(c, "attach1:") || strings.HasPrefix(c, "detach0:") || strings.HasPrefix(c, "detach1:") || strings.HasPrefix(c, "delete:") {
			t.Errorf("classic/kickstart used a seed method: %s", c)
		}
	}
	for _, v := range []View{d.View(), d2.View()} {
		if v.Seed || v.Nodes[0].SeedState != "" || v.Nodes[0].OutputID != "" {
			t.Errorf("classic view carries seed data: %+v", v)
		}
	}
	// And the classic Remove still works on a deployment that has no seed.
	if _, err := m.Remove(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	_ = fmt.Sprint()
}

// A run that failed before creating any VM (here: the base ISO upload) and left
// no seed on the storage does not hold its seed output: a new Start and a Retry
// of that run are both allowed without removing it first.
func TestSeedD16FailedBeforeVMDoesNotHold(t *testing.T) {
	hv := &mockHV{uploadErr: "/data/iso/vsa.iso"}
	m := seedManager(t, "10.0.0.1")
	spec := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	spec.Ready = okReady
	d, err := m.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, d)
	if v := d.View(); v.State != StateFailed || v.Nodes[0].VMID != "" || v.Nodes[0].SeedState == SeedPending {
		t.Fatalf("first run = %s, node %+v; want failed with no VM and no seed left", v.State, v.Nodes[0])
	}
	again := seedSpec(hv, seedNode(t, "vsa-01", "outA", "10.0.0.1"))
	again.Ready = okReady
	d2, err := m.Start(again)
	if err != nil {
		t.Fatalf("new Start after a run that left nothing: %v", err)
	}
	waitDone(t, d2)
	if _, err := m.Retry(d.ID); err != nil {
		t.Fatalf("Retry of a run that left nothing: %v", err)
	}
}

// A node this server cannot reach is installed when Spec.Installed says so.
func TestSeedInstalledReplacesTheProbe(t *testing.T) {
	m := seedManager(t) // the dial stub accepts nothing
	hv := &mockHV{}
	spec := seedSpec(hv, seedNode(t, "via01", "out1", "10.9.9.9"))
	spec.Ready = okReady
	asked := 0
	spec.Installed = func(_ context.Context, ip string) bool {
		if ip != "10.9.9.9" {
			t.Errorf("asked about %s", ip)
		}
		asked++
		return asked > 2
	}
	d, err := m.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, d)
	if v := d.View(); v.State != StateDone {
		t.Fatalf("state %s: %s", v.State, v.Error)
	}
	if asked != 3 {
		t.Errorf("asked %d times, want 3", asked)
	}
}
