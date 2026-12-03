package deploy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
	"github.com/BaptisteTellier/autodeploy-web/internal/logbus"
)

// mockHV records the calls made to it, in order, and hands out sequential VM IDs.
// uploadErr, if set, makes UploadISO fail for the matching ISO path.
type mockHV struct {
	mu        sync.Mutex
	calls     []string
	nextID    int
	uploadErr string            // ISO path that should fail to upload ("" = none)
	libISOs   map[string]bool   // ISO names already present in the library
	ips       map[string]string // VM id -> guest IP reported by GetVMIP
	typed     [][]string        // keys passed to SendKeys, in order

	// Seed deploy (SeedCapable).
	specs         []hypervisor.VMSpec // VMSpec of every CreateVM, in order
	deleteErr     error               // DeleteISO fails with it (nil = succeeds)
	uploadErrSeed bool                // UploadISO fails for seed copies (adw-*-seed.iso)
	seedInLib     bool                // FindISO reports adw-* names as present
	onUpload      func(path string)   // called at the start of UploadISO
}

var _ hypervisor.SeedCapable = (*mockHV)(nil)

func (h *mockHV) AttachISOToSlot(_ context.Context, vm hypervisor.VMRef, slot int, ref string) error {
	h.log(fmt.Sprintf("attach%d:%s:%s", slot, vm.ID, ref))
	return nil
}
func (h *mockHV) DetachISOFromSlot(_ context.Context, vm hypervisor.VMRef, slot int) error {
	h.log(fmt.Sprintf("detach%d:%s", slot, vm.ID))
	return nil
}
func (h *mockHV) DeleteISO(_ context.Context, ref string) error {
	h.log("delete:" + ref)
	return h.deleteErr
}

func (h *mockHV) log(s string) { h.mu.Lock(); h.calls = append(h.calls, s); h.mu.Unlock() }

func (h *mockHV) UploadISO(_ context.Context, p string, progress hypervisor.ProgressFunc) (string, error) {
	h.log("upload:" + p)
	if h.onUpload != nil {
		h.onUpload(p)
	}
	if h.uploadErr != "" && p == h.uploadErr {
		return "", fmt.Errorf("synthetic upload failure")
	}
	if h.uploadErrSeed && strings.HasPrefix(filepath.Base(p), "adw-") {
		return "", fmt.Errorf("synthetic seed upload failure")
	}
	if progress != nil {
		progress(50, 100) // exercise the progress path
		progress(100, 100)
	}
	return "local:iso/" + p, nil
}
func (h *mockHV) FindISO(_ context.Context, name string) (string, error) {
	h.log("findiso:" + name)
	if h.libISOs[name] || (h.seedInLib && strings.HasPrefix(name, "adw-")) {
		return "local:iso/" + name, nil
	}
	return "", nil
}
func (h *mockHV) SendKeys(_ context.Context, vm hypervisor.VMRef, keys []string) error {
	h.log(fmt.Sprintf("sendkeys:%s:%d", vm.ID, len(keys)))
	h.mu.Lock()
	h.typed = append(h.typed, append([]string(nil), keys...))
	h.mu.Unlock()
	return nil
}
func (h *mockHV) CreateVM(_ context.Context, spec hypervisor.VMSpec) (hypervisor.VMRef, error) {
	h.mu.Lock()
	h.nextID++
	id := fmt.Sprintf("%d", 100+h.nextID)
	h.mu.Unlock()
	h.log(fmt.Sprintf("create:%s:disks=%v", spec.Name, spec.Disks))
	h.mu.Lock()
	h.specs = append(h.specs, spec)
	h.mu.Unlock()
	return hypervisor.VMRef{ID: id, Node: "test"}, nil
}
func (h *mockHV) AttachISO(_ context.Context, vm hypervisor.VMRef, ref string) error {
	h.log("attach:" + vm.ID + ":" + ref)
	return nil
}
func (h *mockHV) DetachISO(_ context.Context, vm hypervisor.VMRef) error {
	h.log("detach:" + vm.ID)
	return nil
}
func (h *mockHV) SetBootFromCD(_ context.Context, vm hypervisor.VMRef) error {
	h.log("bootcd:" + vm.ID)
	return nil
}
func (h *mockHV) SetBootFromDisk(_ context.Context, vm hypervisor.VMRef) error {
	h.log("bootdisk:" + vm.ID)
	return nil
}
func (h *mockHV) SetBootDiskThenCD(_ context.Context, vm hypervisor.VMRef) error {
	h.log("bootdiskthencd:" + vm.ID)
	return nil
}
func (h *mockHV) PowerOn(_ context.Context, vm hypervisor.VMRef) error {
	h.log("poweron:" + vm.ID)
	return nil
}
func (h *mockHV) PowerOff(_ context.Context, vm hypervisor.VMRef) error {
	h.log("poweroff:" + vm.ID)
	return nil
}
func (h *mockHV) Status(_ context.Context, vm hypervisor.VMRef) (hypervisor.PowerState, error) {
	return hypervisor.PowerOff, nil
}
func (h *mockHV) Destroy(_ context.Context, vm hypervisor.VMRef) error {
	h.log("destroy:" + vm.ID)
	return nil
}
func (h *mockHV) GetVMIP(_ context.Context, vm hypervisor.VMRef) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ips[vm.ID], nil
}

// noDial makes the static-IP pre-flight see every port as free without
// touching the network.
func noDial(context.Context, string, string) (net.Conn, error) {
	return nil, context.DeadlineExceeded
}

// newTestManager returns an in-memory Manager whose pre-flight never dials.
func newTestManager() *Manager {
	m := NewManager(nil)
	m.dial = noDial
	return m
}

func waitDone(t *testing.T, d *Deployment) {
	t.Helper()
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("deployment did not finish in time")
	}
}

func twoNodes() []NodeDeploy {
	return []NodeDeploy{
		{Name: "vsa-01", Role: "VSA", ISOPath: "/out/a/vsa.iso", Disks: []int{256, 256}, IP: "10.0.0.1"},
		{Name: "proxy-01", Role: "VIA-Proxy", ISOPath: "/out/b/via.iso", Disks: []int{128, 128}, IP: "10.0.0.2"},
	}
}

func TestDeploySequenceHappyPath(t *testing.T) {
	hv := &mockHV{}
	m := newTestManager()
	d, err := m.Start(Spec{
		Label:   "vsa+proxy",
		Nodes:   twoNodes(),
		HV:      hv,
		VM:      hypervisor.VMSpec{CPUs: 2, MemoryMiB: 4096, Bridge: "vmbr0"},
		PowerOn: false,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitDone(t, d)

	v := d.View()
	if v.State != StateDone {
		t.Fatalf("state = %q, want done (err=%q)", v.State, v.Error)
	}
	for _, n := range v.Nodes {
		// PowerOn=false → nodes are provisioned but left off ("created").
		if n.Step != "created" || n.VMID == "" {
			t.Errorf("node %s = %+v, want created with VMID", n.Hostname, n)
		}
	}
	want := []string{
		"upload:/out/a/vsa.iso", "create:vsa-01:disks=[256 256]", "attach:101:local:iso//out/a/vsa.iso", "bootdiskthencd:101",
		"upload:/out/b/via.iso", "create:proxy-01:disks=[128 128]", "attach:102:local:iso//out/b/via.iso", "bootdiskthencd:102",
	}
	if len(hv.calls) != len(want) {
		t.Fatalf("calls = %v\nwant %v", hv.calls, want)
	}
	for i := range want {
		if hv.calls[i] != want[i] {
			t.Errorf("call[%d] = %q, want %q", i, hv.calls[i], want[i])
		}
	}
}

func TestDeployPowerOnInvokesBoot(t *testing.T) {
	hv := &mockHV{}
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: hv, PowerOn: true})
	waitDone(t, d)
	poweron := 0
	for _, c := range hv.calls {
		if len(c) >= 8 && c[:8] == "poweron:" {
			poweron++
		}
	}
	if poweron != 2 {
		t.Errorf("poweron calls = %d, want 2", poweron)
	}
}

func TestDeployStopsOnNodeFailure(t *testing.T) {
	hv := &mockHV{uploadErr: "/out/a/vsa.iso"} // first node's upload fails
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: hv})
	waitDone(t, d)
	v := d.View()
	if v.State != StateFailed {
		t.Fatalf("state = %q, want failed", v.State)
	}
	if v.Nodes[0].Step != "failed" || v.Nodes[0].Error == "" {
		t.Errorf("node0 = %+v, want failed with error", v.Nodes[0])
	}
	if v.Nodes[1].Step != "queued" {
		t.Errorf("node1 step = %q, want queued (deploy stops on first failure)", v.Nodes[1].Step)
	}
}

// mockWirer records whether/with-what it was called and can force an error.
type mockWirer struct {
	called bool
	nodes  []NodeDeploy
	err    error
}

func (w *mockWirer) Wire(_ context.Context, nodes []NodeDeploy, log func(string)) error {
	w.called = true
	w.nodes = nodes
	log("mock wiring")
	return w.err
}

func TestWirerRunsAfterDeployWhenPoweredOn(t *testing.T) {
	w := &mockWirer{}
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: &mockHV{}, PowerOn: true, Wirer: w})
	waitDone(t, d)
	if d.View().State != StateDone {
		t.Fatalf("state = %q, want done", d.View().State)
	}
	if !w.called || len(w.nodes) != 2 {
		t.Errorf("wirer called=%v nodes=%d, want true/2", w.called, len(w.nodes))
	}
}

func TestWirerSkippedWhenNotPoweredOn(t *testing.T) {
	w := &mockWirer{}
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: &mockHV{}, PowerOn: false, Wirer: w})
	waitDone(t, d)
	if w.called {
		t.Error("wirer must not run when PowerOn is false")
	}
}

func TestWirerFailureMarksDeploymentFailed(t *testing.T) {
	w := &mockWirer{err: fmt.Errorf("boom")}
	m := newTestManager()
	d, _ := m.Start(Spec{Nodes: twoNodes(), HV: &mockHV{}, PowerOn: true, Wirer: w})
	waitDone(t, d)
	v := d.View()
	if v.State != StateFailed || !strings.Contains(v.Error, "wiring") {
		t.Errorf("state=%q err=%q, want failed with wiring error", v.State, v.Error)
	}
}

func TestStartValidation(t *testing.T) {
	m := newTestManager()
	if _, err := m.Start(Spec{Nodes: nil, HV: &mockHV{}}); err == nil {
		t.Error("Start should reject an empty node list")
	}
	if _, err := m.Start(Spec{Nodes: []NodeDeploy{{Name: "x"}}, HV: &mockHV{}}); err == nil {
		t.Error("Start should reject a node with no ISO path")
	}
	if _, err := m.Start(Spec{Nodes: []NodeDeploy{{Name: "x", KSUrl: "http://h/ks"}}, HV: &mockHV{}}); err == nil {
		t.Error("Start should reject a kickstart node with no base ISO")
	}
	if _, err := m.Start(Spec{Nodes: twoNodes(), HV: nil}); err == nil {
		t.Error("Start should reject a nil hypervisor")
	}
}

func TestKickstartFlow(t *testing.T) {
	hv := &mockHV{libISOs: map[string]bool{"via.iso": true}} // VIA ISO already in library
	m := newTestManager()
	nodes := []NodeDeploy{
		{Name: "vsa-01", Role: "VSA", KSUrl: "http://h/media/output/a/vbr-ks.cfg/content", BaseISOPath: "/data/iso/vsa.iso", Disks: []int{256, 256}},
		{Name: "hr-01", Role: "VIA-HR", KSUrl: "http://h/media/output/b/hr-ks.cfg/content", BaseISOPath: "/data/iso/via.iso", Disks: []int{128}},
	}
	d, err := m.Start(Spec{Label: "ks", Nodes: nodes, HV: hv, BootWait: time.Millisecond})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitDone(t, d)
	v := d.View()
	if v.State != StateDone {
		t.Fatalf("state = %q (err=%q), want done", v.State, v.Error)
	}

	joined := strings.Join(hv.calls, "|")
	// Node 1: VSA ISO not in library → findiso then upload; kickstart implies power-on + sendkeys.
	for _, want := range []string{"findiso:vsa.iso", "upload:/data/iso/vsa.iso", "poweron:101", "sendkeys:101:"} {
		if !strings.Contains(joined, want) {
			t.Errorf("calls missing %q: %v", want, hv.calls)
		}
	}
	// Node 2: VIA ISO already in library → findiso but NO upload.
	if !strings.Contains(joined, "findiso:via.iso") || strings.Contains(joined, "upload:/data/iso/via.iso") {
		t.Errorf("library ISO should not be re-uploaded: %v", hv.calls)
	}
}

func TestRemoveDestroysCreatedVMs(t *testing.T) {
	hv := &mockHV{}
	m := newTestManager()
	d, err := m.Start(Spec{Label: "vsa+proxy", Nodes: twoNodes(), HV: hv, VM: hypervisor.VMSpec{Bridge: "vmbr0"}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitDone(t, d)

	removed, err := m.Remove(context.Background(), d.ID)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if removed != 2 {
		t.Errorf("removed = %d, want 2", removed)
	}
	// Both created VMs (101, 102) must have been destroyed.
	joined := strings.Join(hv.calls, "|")
	if !strings.Contains(joined, "destroy:101") || !strings.Contains(joined, "destroy:102") {
		t.Errorf("expected destroy of both VMs, got %v", hv.calls)
	}
	// The record is KEPT (so it can be retried), marked removed with VM ids cleared.
	got, ok := m.Get(d.ID)
	if !ok {
		t.Fatal("deployment should be kept after Remove")
	}
	v := got.View()
	if v.State != StateRemoved {
		t.Errorf("state = %q, want removed", v.State)
	}
	for _, n := range v.Nodes {
		if n.VMID != "" || n.Step != "removed" {
			t.Errorf("node %s = %+v, want removed with empty VMID", n.Hostname, n)
		}
	}
}

func TestRetryRelaunchesSameSpec(t *testing.T) {
	hv := &mockHV{}
	m := newTestManager()
	d, err := m.Start(Spec{Label: "vsa+proxy", Nodes: twoNodes(), HV: hv, VM: hypervisor.VMSpec{Bridge: "vmbr0"}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitDone(t, d)

	d2, err := m.Retry(d.ID)
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if d2.ID == d.ID {
		t.Error("retry should create a new deployment")
	}
	waitDone(t, d2)
	if d2.View().State != StateDone {
		t.Errorf("retried deployment state = %q, want done", d2.View().State)
	}
}

func TestBootCommandOverrideFromText(t *testing.T) {
	// An edited boot command is typed verbatim (one GRUB line per row).
	keys := BootCommandKeysFromText("linuxefi /vmlinuz inst.ks=http://h/k.cfg/content\nboot")
	if keys[0] != "c" {
		t.Errorf("first key = %q, want c", keys[0])
	}
	ret := 0
	for _, k := range keys {
		if k == "ret" {
			ret++
		}
	}
	if ret != 2 { // two non-empty lines
		t.Errorf("ret count = %d, want 2", ret)
	}
}

func TestBootCommandKeys(t *testing.T) {
	keys := BootCommandKeys("VIA-Proxy", "http://10.0.0.1:8080/x.cfg/content", "ip=dhcp", false)
	if keys[0] != "c" {
		t.Errorf("first key = %q, want c (open GRUB console)", keys[0])
	}
	ret := 0
	for _, k := range keys {
		if k == "ret" {
			ret++
		}
	}
	if ret != 3 {
		t.Errorf("ret count = %d, want 3 (one per GRUB line)", ret)
	}
	joined := strings.Join(keys, " ")
	for _, frag := range []string{"shift-semicolon", "slash", "dot", "equal"} {
		if !strings.Contains(joined, frag) {
			t.Errorf("keys missing %q (URL char mapping)", frag)
		}
	}
}

func TestBootCommandRoleSpecific(t *testing.T) {
	// VSA uses LABEL=VeeamSA + fips=1; VIA uses LABEL=VeeamJeOS, no fips.
	vsa := linuxLine("VSA", "http://h/k", "ip=dhcp", false)
	if !strings.Contains(vsa, "LABEL=VeeamSA") || !strings.Contains(vsa, "fips=1") {
		t.Errorf("VSA line wrong: %s", vsa)
	}
	via := linuxLine("VIA-HR", "http://h/k", "ip=dhcp", false)
	if !strings.Contains(via, "LABEL=VeeamJeOS") || strings.Contains(via, "fips=1") {
		t.Errorf("VIA line wrong: %s", via)
	}
	// VIA single-disk must include inst.vsingledisk; VSA must not even when singleDisk=true.
	viaSD := linuxLine("VIA-HR", "http://h/k", "ip=dhcp", true)
	if !strings.Contains(viaSD, "inst.vsingledisk") {
		t.Errorf("VIA single-disk line missing inst.vsingledisk: %s", viaSD)
	}
	vsaSD := linuxLine("VSA", "http://h/k", "ip=dhcp", true)
	if strings.Contains(vsaSD, "inst.vsingledisk") {
		t.Errorf("VSA line must not contain inst.vsingledisk: %s", vsaSD)
	}
}

func TestIPKernelArgStatic(t *testing.T) {
	// DHCP: empty ip yields ip=dhcp.
	if got := ipKernelArg(false, "", "", "", ""); got != "ip=dhcp" {
		t.Errorf("ipKernelArg(\"\",…) = %q, want \"ip=dhcp\"", got)
	}
	// Static: full dracut/anaconda format.
	want := "ip=192.168.1.29::192.168.1.1:255.255.255.0:via-proxy::none"
	if got := ipKernelArg(true, "192.168.1.29", "192.168.1.1", "255.255.255.0", "via-proxy"); got != "ip=dhcp" {
		t.Errorf("ipKernelArg(dhcp=true) = %q, want ip=dhcp", got)
	}
	if got := ipKernelArg(false, "192.168.1.29", "192.168.1.1", "255.255.255.0", "via-proxy"); got != want {
		t.Errorf("ipKernelArg static = %q, want %q", got, want)
	}
	// BootCommandText with a static ip= must contain the static form and must not
	// contain ip=dhcp.
	staticArg := ipKernelArg(false, "192.168.1.29", "192.168.1.1", "255.255.255.0", "via-proxy")
	txt := BootCommandText("VIA-Proxy", "http://h/k", staticArg, false)
	if !strings.Contains(txt, "ip=192.168.1.29::") {
		t.Errorf("BootCommandText missing static ip= arg: %s", txt)
	}
	if strings.Contains(txt, "ip=dhcp") {
		t.Errorf("BootCommandText must not contain ip=dhcp for a static node: %s", txt)
	}
}

func TestNodeStatusLineRoundTrip(t *testing.T) {
	line := NodeStatusLine(2, NodeStatus{Step: "creating-vm", VMID: "101", Error: ""})
	payload, ok := ParseNodeStatusLine(line)
	if !ok {
		t.Fatalf("ParseNodeStatusLine did not recognise its own output: %q", line)
	}
	for _, want := range []string{`"i":2`, `"step":"creating-vm"`, `"vm_id":"101"`} {
		if !strings.Contains(payload, want) {
			t.Errorf("payload %q missing %q", payload, want)
		}
	}
	// A plain log line must not be misrouted as a node-status event.
	if _, ok := ParseNodeStatusLine("just a log line"); ok {
		t.Error("ParseNodeStatusLine matched a plain log line")
	}
}

// recWirer records the node IPs it was asked to wire.
type recWirer struct {
	mu   sync.Mutex
	seen [][]string
}

func (w *recWirer) Wire(_ context.Context, nodes []NodeDeploy, _ func(string)) error {
	ips := make([]string, len(nodes))
	for i, n := range nodes {
		ips[i] = n.IP
	}
	w.mu.Lock()
	w.seen = append(w.seen, ips)
	w.mu.Unlock()
	return nil
}

func TestRetryDHCPNodeTypesDHCPAndKeepsOriginal(t *testing.T) {
	hv := &mockHV{ips: map[string]string{"101": "10.9.9.1", "102": "10.9.9.2"}}
	w := &recWirer{}
	m := newTestManager()
	ks := "http://h/ks/job1/vbr-ks.cfg"
	nodes := []NodeDeploy{{Name: "vsa-01", Role: "VSA", KSUrl: ks, BaseISOPath: "/data/iso/vsa.iso", Disks: []int{256}, DHCP: true}}
	d, err := m.Start(Spec{Label: "ks", Nodes: nodes, HV: hv, PowerOn: true, Wirer: w, BootWait: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, d)
	if v := d.View(); v.State != StateDone || v.Nodes[0].IP != "10.9.9.1" {
		t.Fatalf("first run: %+v", v)
	}
	if nodes[0].IP != "" || nodes[0].Ref.ID != "" {
		t.Fatalf("caller's node slice was mutated: %+v", nodes[0])
	}
	if _, err := m.Remove(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	before := d.View()

	d2, err := m.Retry(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, d2)
	if v := d2.View(); v.State != StateDone || v.Nodes[0].IP != "10.9.9.2" {
		t.Fatalf("retry: %+v", v)
	}
	want := strings.Join(BootCommandKeys("VSA", ks, "ip=dhcp", false), " ")
	if len(hv.typed) != 2 || strings.Join(hv.typed[1], " ") != want {
		t.Fatalf("retry must type ip=dhcp; typed=%d", len(hv.typed))
	}
	if len(w.seen) != 2 || w.seen[1][0] != "10.9.9.2" {
		t.Fatalf("second wiring saw %v", w.seen)
	}
	after := d.View()
	if fmt.Sprint(before.Nodes) != fmt.Sprint(after.Nodes) || before.State != after.State {
		t.Fatalf("original record changed by the retry:\n%+v\n%+v", before, after)
	}
}

type fakeConn struct{ net.Conn }

func (fakeConn) Close() error { return nil }

func TestPreflightRefusesUsedStaticIP(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"accepted", nil}, {"refused", syscall.ECONNREFUSED}} {
		t.Run(tc.name, func(t *testing.T) {
			hv := &mockHV{}
			m := newTestManager()
			var mu sync.Mutex
			var dialed []string
			m.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
				mu.Lock()
				dialed = append(dialed, addr)
				mu.Unlock()
				if strings.HasPrefix(addr, "10.0.0.2:") {
					if tc.err != nil {
						return nil, &net.OpError{Op: "dial", Err: tc.err}
					}
					return fakeConn{}, nil
				}
				return nil, context.DeadlineExceeded
			}
			d, err := m.Start(Spec{Label: "x", Nodes: twoNodes(), HV: hv})
			if err != nil {
				t.Fatal(err)
			}
			waitDone(t, d)
			v := d.View()
			if v.State != StateFailed || !strings.Contains(v.Error, "IP in use") || !strings.Contains(v.Error, "10.0.0.2:22") {
				t.Fatalf("state %s err %q", v.State, v.Error)
			}
			if len(hv.calls) != 0 {
				t.Fatalf("no VM must be created: %v", hv.calls)
			}

			// SkipIPCheck proceeds.
			d2, _ := m.Start(Spec{Label: "x", Nodes: twoNodes(), HV: hv, SkipIPCheck: true})
			waitDone(t, d2)
			if d2.View().State != StateDone {
				t.Fatalf("skip: %+v", d2.View())
			}
			// A retry never dials.
			mu.Lock()
			dialed = nil
			mu.Unlock()
			d3, err := m.Retry(d2.ID)
			if err != nil {
				t.Fatal(err)
			}
			waitDone(t, d3)
			mu.Lock()
			n := len(dialed)
			mu.Unlock()
			if n != 0 || d3.View().State != StateDone {
				t.Fatalf("retry dialed %d times, state %s", n, d3.View().State)
			}
		})
	}
}

func TestPreflightNeverDialsDHCPNodes(t *testing.T) {
	m := newTestManager()
	called := false
	m.dial = func(context.Context, string, string) (net.Conn, error) {
		called = true
		return nil, context.DeadlineExceeded
	}
	nodes := []NodeDeploy{{Name: "a", Role: "VSA", ISOPath: "/x.iso", DHCP: true, IP: "10.0.0.5"}, {Name: "b", Role: "VSA", ISOPath: "/y.iso"}}
	d, _ := m.Start(Spec{Label: "x", Nodes: nodes, HV: &mockHV{}})
	waitDone(t, d)
	if called {
		t.Fatal("DHCP / IP-less nodes must not be probed")
	}
}

func TestProbePortsClassifies(t *testing.T) {
	dial := func(_ context.Context, _, addr string) (net.Conn, error) {
		switch {
		case strings.HasSuffix(addr, ":1"):
			return fakeConn{}, nil
		case strings.HasSuffix(addr, ":2"):
			return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
		}
		return nil, errors.New("timeout")
	}
	acc, ref := ProbePorts(context.Background(), dial, "10.0.0.1", []int{1, 2, 3})
	if fmt.Sprint(acc) != "[1]" || fmt.Sprint(ref) != "[2]" {
		t.Fatalf("accepted=%v refused=%v", acc, ref)
	}
}

func TestRetryWireOnRemovedReturnsErrRemoved(t *testing.T) {
	hv := &mockHV{}
	m := newTestManager()
	d, _ := m.Start(Spec{Label: "x", Nodes: twoNodes(), HV: hv, Wirer: &recWirer{}})
	waitDone(t, d)
	if _, err := m.Remove(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RetryWire(d.ID, 0); !errors.Is(err, ErrRemoved) {
		t.Fatalf("got %v, want ErrRemoved", err)
	}
}

func TestDeploymentFanOutNoPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic: %v", r)
		}
	}()
	for round := 0; round < 20; round++ {
		d := &Deployment{log: newTestBus(), done: make(chan struct{})}
		var wg sync.WaitGroup
		for g := 0; g < 20; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 50; i++ {
					d.AppendLine("x")
					d.emit("y")
					_, _, cancel := d.Subscribe(1)
					cancel()
				}
			}()
		}
		wg.Add(1)
		go func() { defer wg.Done(); d.closeSubs() }()
		wg.Wait()
	}
}

func newTestBus() *logbus.Bus[string] { return logbus.New[string](maxBufferedLines, nil) }
