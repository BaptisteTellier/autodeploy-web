package hypervisor

import (
	"context"
	"strings"
	"testing"
)

func newFakeWorkstation(t *testing.T, running bool) (*Workstation, *scriptRecorder) {
	t.Helper()
	w, err := NewWorkstation(WorkstationConfig{Host: "h", Username: "u", VMBaseDir: `C:\VMs`, ISODir: `C:\ISOs`, VNet: "vmnet0"})
	if err != nil {
		t.Fatal(err)
	}
	rec := &scriptRecorder{answer: func(s string) (string, error) {
		if strings.Contains(s, " -T ws list") && running {
			return `Total running VMs: 1` + "\n" + `C:\VMs\vm\vm.vmx`, nil
		}
		return "", nil
	}}
	w.runner = rec.run
	return w, rec
}

// patched lists the key = value pairs of the patchVMXLine scripts, in order.
func patched(t *testing.T, scripts []string) [][2]string {
	t.Helper()
	var out [][2]string
	for _, s := range scripts {
		if !strings.Contains(s, "$key  = '") {
			continue
		}
		get := func(prefix string) string {
			i := strings.Index(s, prefix)
			if i < 0 {
				t.Fatalf("no %q in script:\n%s", prefix, s)
			}
			rest := s[i+len(prefix):]
			return rest[:strings.Index(rest, "'")]
		}
		out = append(out, [2]string{get("$key  = '"), get("$val  = '")})
	}
	return out
}

const wsVMX = `C:\VMs\vm\vm.vmx`

// The classic single-CD path still edits exactly the same .vmx keys, and the
// VMX template of a classic VM (no MAC) is unchanged.
func TestWorkstationClassicISOUnchanged(t *testing.T) {
	w, rec := newFakeWorkstation(t, false)
	ctx := context.Background()
	vm := VMRef{ID: wsVMX}
	if err := w.AttachISO(ctx, vm, `C:\ISOs\a.iso`); err != nil {
		t.Fatal(err)
	}
	if err := w.DetachISO(ctx, vm); err != nil {
		t.Fatal(err)
	}
	want := [][2]string{
		{"sata0:1.fileName", `C:\ISOs\a.iso`},
		{"sata0:1.present", "TRUE"},
		{"sata0:1.present", "FALSE"},
	}
	got := patched(t, rec.scripts)
	if len(got) != len(want) || len(rec.scripts) != len(want) {
		t.Fatalf("got %v (%d scripts)", got, len(rec.scripts))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("patch %d: got %v want %v", i, got[i], want[i])
		}
	}
	vmx := buildVMX("n", VMSpec{CPUs: 2, MemoryMiB: 1024}, "", "vmnet0", 5910)
	if !strings.Contains(vmx, `ethernet0.addressType = "generated"`) || strings.Contains(vmx, "ethernet0.address ") {
		t.Errorf("classic VMX NIC changed:\n%s", vmx)
	}
}

func TestWorkstationSeedSlotsVMOff(t *testing.T) {
	w, rec := newFakeWorkstation(t, false)
	ctx := context.Background()
	var _ SeedCapable = w
	vm := VMRef{ID: wsVMX}
	if err := w.AttachISOToSlot(ctx, vm, SlotInstaller, `C:\ISOs\v.iso`); err != nil {
		t.Fatal(err)
	}
	if err := w.AttachISOToSlot(ctx, vm, SlotSeed, `C:\ISOs\seed.iso`); err != nil {
		t.Fatal(err)
	}
	if err := w.DetachISOFromSlot(ctx, vm, SlotSeed); err != nil {
		t.Fatal(err)
	}
	if err := w.DetachISOFromSlot(ctx, vm, 2); err == nil {
		t.Error("unknown slot must be refused")
	}
	want := [][2]string{
		{"sata0:1.fileName", `C:\ISOs\v.iso`},
		{"sata0:1.present", "TRUE"},
		{"sata0:2.deviceType", "cdrom-image"},
		{"sata0:2.fileName", `C:\ISOs\seed.iso`},
		{"sata0:2.startConnected", "TRUE"},
		{"sata0:2.present", "TRUE"},
		{"sata0:2.present", "FALSE"},
	}
	got := patched(t, rec.scripts)
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("patch %d: got %v want %v", i, got[i], want[i])
		}
	}
}

// With the VM running the .vmx is never edited: the drive is disconnected
// through vmrun.
func TestWorkstationDetachWhileRunning(t *testing.T) {
	w, rec := newFakeWorkstation(t, true)
	ctx := context.Background()
	if err := w.DetachISOFromSlot(ctx, VMRef{ID: wsVMX}, SlotSeed); err != nil {
		t.Fatal(err)
	}
	if len(patched(t, rec.scripts)) != 0 {
		t.Error("the .vmx must not be edited while the VM runs")
	}
	last := rec.scripts[len(rec.scripts)-1]
	if !strings.Contains(last, `vmrun.exe' -T ws disconnectNamedDevice 'C:\VMs\vm\vm.vmx' 'sata0:2'`) {
		t.Errorf("disconnect script:\n%s", last)
	}
}

func TestWorkstationMAC(t *testing.T) {
	vmx := buildVMX("n", VMSpec{CPUs: 2, MemoryMiB: 1024, MAC: "00:50:56:12:34:56"}, "", "vmnet0", 5910)
	if !strings.Contains(vmx, `ethernet0.addressType = "static"`) || !strings.Contains(vmx, `ethernet0.address = "00:50:56:12:34:56"`) {
		t.Errorf("static MAC missing:\n%s", vmx)
	}
	if strings.Contains(vmx, `"generated"`) {
		t.Errorf("generated address type must be replaced:\n%s", vmx)
	}
}

func TestWorkstationDeleteISO(t *testing.T) {
	w, rec := newFakeWorkstation(t, false)
	ctx := context.Background()
	if err := w.DeleteISO(ctx, `C:\ISOs\seed.iso`); err != nil {
		t.Fatal(err)
	}
	if len(rec.scripts) != 1 || !strings.Contains(rec.scripts[0], `$p = 'C:\ISOs\seed.iso'`) {
		t.Fatalf("delete script: %v", rec.scripts)
	}
	for _, bad := range []string{`C:\Other\x.iso`, `C:\ISOs\..\x.iso`, `C:\ISOs\a\b.iso`, `C:\ISOs\x.vmdk`} {
		if err := w.DeleteISO(ctx, bad); err == nil {
			t.Errorf("DeleteISO(%q) must be refused", bad)
		}
	}
}
