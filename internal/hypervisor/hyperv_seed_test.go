package hypervisor

import (
	"context"
	"strings"
	"sync"
	"testing"
)

// scriptRecorder is a fake WinRM runner shared by the Hyper-V and Workstation
// tests: it records every script and answers the VM-name lookup.
type scriptRecorder struct {
	mu      sync.Mutex
	scripts []string
	answer  func(script string) (string, error)
}

func (r *scriptRecorder) run(_ context.Context, script string) (string, error) {
	r.mu.Lock()
	r.scripts = append(r.scripts, script)
	r.mu.Unlock()
	if r.answer != nil {
		return r.answer(script)
	}
	return "", nil
}

func newFakeHyperV(t *testing.T) (*HyperV, *scriptRecorder) {
	t.Helper()
	h, err := NewHyperV(HyperVConfig{Host: "h", Username: "u", SwitchName: "sw", VMPath: `C:\VMs`, ISOPath: `C:\ISOs`})
	if err != nil {
		t.Fatal(err)
	}
	rec := &scriptRecorder{answer: func(s string) (string, error) {
		if strings.HasPrefix(s, "(Get-VM -Id") {
			return "vm1", nil
		}
		return "", nil
	}}
	h.runner = rec.run
	return h, rec
}

// The classic single-DVD scripts are byte-for-byte what they were before the
// seed support landed.
func TestHyperVClassicISOScriptsUnchanged(t *testing.T) {
	h, rec := newFakeHyperV(t)
	ctx := context.Background()
	vm := VMRef{ID: "guid-1"}
	if err := h.AttachISO(ctx, vm, `C:\ISOs\a.iso`); err != nil {
		t.Fatal(err)
	}
	if err := h.DetachISO(ctx, vm); err != nil {
		t.Fatal(err)
	}
	wantAttach := "\n$ErrorActionPreference = 'Stop'\n" +
		"$dvd = Get-VMDvdDrive -VMName 'vm1' -ErrorAction SilentlyContinue | Select-Object -First 1\n" +
		"if ($dvd) {\n" +
		"    Set-VMDvdDrive -VMName 'vm1' -ControllerNumber $dvd.ControllerNumber -ControllerLocation $dvd.ControllerLocation -Path 'C:\\ISOs\\a.iso'\n" +
		"} else {\n" +
		"    Add-VMDvdDrive -VMName 'vm1' -Path 'C:\\ISOs\\a.iso'\n" +
		"}\n"
	wantDetach := "\n$ErrorActionPreference = 'Stop'\n" +
		"$dvd = Get-VMDvdDrive -VMName 'vm1' -ErrorAction SilentlyContinue | Select-Object -First 1\n" +
		"if ($dvd) {\n" +
		"    Set-VMDvdDrive -VMName 'vm1' -ControllerNumber $dvd.ControllerNumber -ControllerLocation $dvd.ControllerLocation -Path $null\n" +
		"}\n"
	if len(rec.scripts) != 4 {
		t.Fatalf("want 4 scripts (name+attach, name+detach), got %d", len(rec.scripts))
	}
	if rec.scripts[1] != wantAttach {
		t.Errorf("classic AttachISO script changed:\n%q", rec.scripts[1])
	}
	if rec.scripts[3] != wantDetach {
		t.Errorf("classic DetachISO script changed:\n%q", rec.scripts[3])
	}
}

func TestHyperVSeedSlots(t *testing.T) {
	h, rec := newFakeHyperV(t)
	ctx := context.Background()
	var _ SeedCapable = h
	vm := VMRef{ID: "guid-1"}

	if err := h.AttachISOToSlot(ctx, vm, SlotInstaller, `C:\ISOs\v.iso`); err != nil {
		t.Fatal(err)
	}
	if err := h.AttachISOToSlot(ctx, vm, SlotSeed, `C:\ISOs\seed.iso`); err != nil {
		t.Fatal(err)
	}
	if err := h.DetachISOFromSlot(ctx, vm, SlotSeed); err != nil {
		t.Fatal(err)
	}
	if err := h.AttachISOToSlot(ctx, vm, 2, "x"); err == nil {
		t.Error("unknown slot must be refused")
	}
	var scripts []string
	for _, s := range rec.scripts {
		if !strings.HasPrefix(s, "(Get-VM -Id") {
			scripts = append(scripts, s)
		}
	}
	if len(scripts) != 3 {
		t.Fatalf("want 3 slot scripts, got %d", len(scripts))
	}
	a0, a1, d1 := scripts[0], scripts[1], scripts[2]
	for _, s := range scripts {
		if !strings.Contains(s, "Sort-Object ControllerNumber, ControllerLocation") {
			t.Errorf("slot script must sort the drives:\n%s", s)
		}
	}
	for _, want := range []string{"$dvds.Count -gt 0", "$dvds[0]", "$dvds.Count -eq 0", `Add-VMDvdDrive -VMName 'vm1' -Path 'C:\ISOs\v.iso'`} {
		if !strings.Contains(a0, want) {
			t.Errorf("slot 0 script lacks %q:\n%s", want, a0)
		}
	}
	for _, want := range []string{"$dvds.Count -gt 1", "$dvds[1]", "$dvds.Count -eq 1", `Add-VMDvdDrive -VMName 'vm1' -Path 'C:\ISOs\seed.iso'`, `-Path 'C:\ISOs\seed.iso'`} {
		if !strings.Contains(a1, want) {
			t.Errorf("slot 1 script lacks %q:\n%s", want, a1)
		}
	}
	if !strings.Contains(d1, "$dvds.Count -gt 1") || !strings.Contains(d1, "$dvds[1]") || !strings.Contains(d1, "-Path $null") {
		t.Errorf("slot 1 detach script wrong:\n%s", d1)
	}
}

func TestHyperVMAC(t *testing.T) {
	h, rec := newFakeHyperV(t)
	ctx := context.Background()
	rec.answer = func(string) (string, error) { return "guid-9", nil }
	if _, err := h.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}, MAC: "00:50:56:ab:cd:ef"}); err != nil {
		t.Fatal(err)
	}
	withMAC := rec.scripts[0]
	if !strings.Contains(withMAC, "Set-VMNetworkAdapter -VM $vm -StaticMacAddress '005056ABCDEF'") {
		t.Errorf("static MAC missing:\n%s", withMAC)
	}
	if _, err := h.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rec.scripts[1], "StaticMacAddress") {
		t.Errorf("no MAC given but a static MAC is set:\n%s", rec.scripts[1])
	}
	// The MAC line is the only difference.
	if strings.Replace(withMAC, "Set-VMNetworkAdapter -VM $vm -StaticMacAddress '005056ABCDEF'\n", "", 1) != rec.scripts[1] {
		t.Error("CreateVM script differs by more than the MAC line")
	}
	if _, err := h.CreateVM(ctx, VMSpec{Name: "n", CPUs: 1, MemoryMiB: 1024, MAC: "zz"}); err == nil {
		t.Error("invalid MAC must be refused")
	}
}

func TestHyperVDeleteISO(t *testing.T) {
	h, rec := newFakeHyperV(t)
	ctx := context.Background()
	if err := h.DeleteISO(ctx, `C:\ISOs\seed.iso`); err != nil {
		t.Fatal(err)
	}
	if len(rec.scripts) != 1 || !strings.Contains(rec.scripts[0], `$p = 'C:\ISOs\seed.iso'`) || !strings.Contains(rec.scripts[0], "Remove-Item -LiteralPath $p -Force") {
		t.Fatalf("delete script: %v", rec.scripts)
	}
	for _, bad := range []string{`C:\Windows\x.iso`, `C:\ISOs\..\x.iso`, `C:\ISOs\sub\x.iso`, `C:\ISOs\x.txt`, `C:\ISOs\`, "seed.iso"} {
		if err := h.DeleteISO(ctx, bad); err == nil {
			t.Errorf("DeleteISO(%q) must be refused", bad)
		}
	}
	if len(rec.scripts) != 1 {
		t.Errorf("refused deletes must not reach the host, got %d scripts", len(rec.scripts))
	}
}
