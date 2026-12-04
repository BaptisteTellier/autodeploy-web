package hypervisor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakePVE is a minimal Proxmox VE API: enough for node/VM lookups, config
// writes, task polling, storage status and content deletion. It records every
// state-changing request.
type fakePVE struct {
	mu      sync.Mutex
	configs []map[string]any // bodies of POST .../qemu/{id}/config, in order
	creates []map[string]any // bodies of POST .../qemu
	deletes []string         // paths of DELETE requests
	ide3    string           // last ide3 value written, returned by GET .../config
}

const fakeUPID = "UPID:pve:00000001:00000002:00000003:qmconfig:100:root@pam:"

func newFakePVE(t *testing.T) (*Proxmox, *fakePVE) {
	t.Helper()
	f := &fakePVE{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api2/json")
		reply := func(data any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}
		body := map[string]any{}
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &body)
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodDelete:
			f.deletes = append(f.deletes, path)
			reply(fakeUPID)
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/config"):
			f.configs = append(f.configs, body)
			if v, ok := body["ide3"].(string); ok {
				f.ide3 = v
			}
			reply(fakeUPID)
		case r.Method == http.MethodPost && path == "/nodes/pve/qemu":
			f.creates = append(f.creates, body)
			reply(fakeUPID)
		case strings.HasSuffix(path, "/cluster/status"):
			reply([]any{})
		case strings.HasSuffix(path, "/cluster/nextid"):
			reply("100")
		case strings.Contains(path, "/tasks/"):
			reply(map[string]any{"status": "stopped", "exitstatus": "OK"})
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/config"):
			cfg := map[string]any{}
			if f.ide3 != "" {
				cfg["ide3"] = f.ide3
			}
			reply(cfg)
		case strings.HasSuffix(path, "/status/current"):
			reply(map[string]any{"vmid": 100, "status": "stopped"})
		default: // node status, VM config, storage status, cluster status
			reply(map[string]any{})
		}
	}))
	t.Cleanup(srv.Close)
	p, err := NewProxmox(ProxmoxConfig{
		BaseURL: srv.URL + "/api2/json", Node: "pve", Storage: "local-lvm", ISOStorage: "local",
		TokenID: "root@pam!t", TokenSecret: "s", Insecure: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p, f
}

func (f *fakePVE) lastConfig(t *testing.T) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.configs) == 0 {
		t.Fatal("no config request recorded")
	}
	return f.configs[len(f.configs)-1]
}

func TestProxmoxSeedSlots(t *testing.T) {
	p, f := newFakePVE(t)
	ctx := context.Background()
	vm := VMRef{ID: "100", Node: "pve"}

	if err := p.AttachISOToSlot(ctx, vm, SlotSeed, "local:iso/seed.iso"); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); len(got) != 1 || got[proxmoxSeedCDKey] != "local:iso/seed.iso,media=cdrom" {
		t.Fatalf("attach slot 1 sent %v", got)
	}
	if proxmoxSeedCDKey != "ide3" {
		t.Fatalf("seed slot key changed to %q: update the design doc and this test together", proxmoxSeedCDKey)
	}

	if err := p.AttachISOToSlot(ctx, vm, SlotInstaller, "local:iso/veeam.iso"); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); len(got) != 1 || got["ide2"] != "local:iso/veeam.iso,media=cdrom" {
		t.Fatalf("attach slot 0 sent %v", got)
	}

	if err := p.DetachISOFromSlot(ctx, vm, SlotSeed); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); len(got) != 1 || got[proxmoxSeedCDKey] != "none,media=cdrom" {
		t.Fatalf("detach slot 1 sent %v", got)
	}
	if err := p.DetachISOFromSlot(ctx, vm, SlotInstaller); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); len(got) != 1 || got["ide2"] != "none,media=cdrom" {
		t.Fatalf("detach slot 0 sent %v", got)
	}

	// Seed attached: OVMF must see it, so it joins the boot order (last).
	if err := p.AttachISOToSlot(ctx, vm, SlotSeed, "local:iso/seed.iso"); err != nil {
		t.Fatal(err)
	}
	if err := p.SetBootDiskThenCD(ctx, vm); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); got["boot"] != "order=scsi0;ide2;ide3" {
		t.Fatalf("boot order with a seed sent %v", got)
	}

	if err := p.AttachISOToSlot(ctx, vm, 2, "x"); err == nil {
		t.Error("an unknown slot must be refused")
	}
}

// TestProxmoxClassicAttachUsesOnlyIDE2 is the regression guard for the classic
// and kickstart paths: AttachISO and DetachISO keep writing ide2 and nothing else.
func TestProxmoxClassicAttachUsesOnlyIDE2(t *testing.T) {
	p, f := newFakePVE(t)
	ctx := context.Background()
	vm := VMRef{ID: "100", Node: "pve"}
	if err := p.AttachISO(ctx, vm, "local:iso/a.iso"); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); len(got) != 1 || got["ide2"] != "local:iso/a.iso,media=cdrom" {
		t.Fatalf("AttachISO sent %v, want only ide2", got)
	}
	if err := p.DetachISO(ctx, vm); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); len(got) != 1 || got["ide2"] != "none,media=cdrom" {
		t.Fatalf("DetachISO sent %v, want only ide2", got)
	}
	if err := p.SetBootDiskThenCD(ctx, vm); err != nil {
		t.Fatal(err)
	}
	if got := f.lastConfig(t); got["boot"] != "order=scsi0;ide2" {
		t.Fatalf("boot order sent %v", got)
	}
}

func TestProxmoxCreateVMMAC(t *testing.T) {
	p, f := newFakePVE(t)
	ctx := context.Background()
	if _, err := p.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 4096, Disks: []int{256}, Bridge: "vmbr0", UEFI: true, MAC: "00:50:56:00:00:01"}); err != nil {
		t.Fatal(err)
	}
	if got := f.creates[0]["net0"]; got != "virtio=00:50:56:00:00:01,bridge=vmbr0" {
		t.Fatalf("net0 = %v", got)
	}
	// Without a MAC (classic, kickstart, interface-name seed) net0 is unchanged.
	if _, err := p.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 4096, Disks: []int{256}, Bridge: "vmbr0", VLAN: 20, UEFI: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.creates[1]["net0"]; got != "virtio,bridge=vmbr0,tag=20" {
		t.Fatalf("net0 without MAC = %v", got)
	}
}

func TestProxmoxDeleteISO(t *testing.T) {
	p, f := newFakePVE(t)
	if err := p.DeleteISO(context.Background(), "local:iso/adw-12345678-0-seed.iso"); err != nil {
		t.Fatal(err)
	}
	if len(f.deletes) != 1 || !strings.HasSuffix(f.deletes[0], "/nodes/pve/storage/local/content/local:iso/adw-12345678-0-seed.iso") {
		t.Fatalf("DELETE paths = %v", f.deletes)
	}
}

// TestSupportsSeedMatchesBackends keeps the provider predicate and the driver
// implementations in agreement (design S3.1): a provider is offered seed
// outputs only when its backend implements SeedCapable.
func TestSupportsSeedMatchesBackends(t *testing.T) {
	backends := map[Provider]Hypervisor{
		ProviderProxmox:     &Proxmox{},
		ProviderVSphere:     &VSphere{},
		ProviderHyperV:      &HyperV{},
		ProviderNutanix:     &Nutanix{},
		ProviderXCPng:       &XCPng{},
		ProviderWorkstation: &Workstation{},
	}
	for p, hv := range backends {
		_, capable := hv.(SeedCapable)
		if SupportsSeed(p) != capable {
			t.Errorf("%s: SupportsSeed=%v but SeedCapable=%v", p, SupportsSeed(p), capable)
		}
	}
	if !SupportsSeed(ProviderProxmox) {
		t.Error("Proxmox must support seed deploy")
	}
}
