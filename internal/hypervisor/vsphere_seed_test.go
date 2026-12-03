package hypervisor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/simulator"
	"github.com/vmware/govmomi/vim25/types"
)

// newSimVSphere starts govmomi's in-process vCenter simulator (a loopback test
// server, no real host) and returns a driver pointed at it.
func newSimVSphere(t *testing.T) *VSphere {
	t.Helper()
	model := simulator.VPX()
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(model.Remove)
	srv := model.Service.NewServer()
	t.Cleanup(srv.Close)
	v, err := NewVSphere(VSphereConfig{
		URL: srv.URL.String(), Username: "u", Password: "p", Insecure: true,
		Datacenter: "DC0", Cluster: "DC0_C0", Datastore: "LocalDS_0", Network: "VM Network",
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func vsCDs(t *testing.T, v *VSphere, vm VMRef) []*types.VirtualCdrom {
	t.Helper()
	vmObj, err := v.vmObject(context.Background(), vm)
	if err != nil {
		t.Fatal(err)
	}
	devs, err := vmObj.Device(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []*types.VirtualCdrom
	for _, d := range devs.SelectByType((*types.VirtualCdrom)(nil)) {
		out = append(out, d.(*types.VirtualCdrom))
	}
	return out
}

func cdIso(c *types.VirtualCdrom) string {
	if b, ok := c.Backing.(*types.VirtualCdromIsoBackingInfo); ok {
		return b.FileName
	}
	return ""
}

// The classic single-CD path is unchanged: CreateVM makes exactly one CD-ROM,
// AttachISO backs it with the ISO and connects it, DetachISO ejects and
// disconnects it, and neither adds a second drive.
func TestVSphereClassicSingleCDUnchanged(t *testing.T) {
	v := newSimVSphere(t)
	ctx := context.Background()
	vm, err := v.CreateVM(ctx, VMSpec{Name: "classic", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(vsCDs(t, v, vm)); n != 1 {
		t.Fatalf("CreateVM made %d CD-ROMs, want 1", n)
	}
	if err := v.AttachISO(ctx, vm, "[LocalDS_0] iso/a.iso"); err != nil {
		t.Fatal(err)
	}
	cds := vsCDs(t, v, vm)
	if len(cds) != 1 || cdIso(cds[0]) != "[LocalDS_0] iso/a.iso" || !cds[0].Connectable.StartConnected {
		t.Fatalf("after AttachISO: %d CDs, iso %q", len(cds), cdIso(cds[0]))
	}
	if err := v.DetachISO(ctx, vm); err != nil {
		t.Fatal(err)
	}
	cds = vsCDs(t, v, vm)
	if len(cds) != 1 || cdIso(cds[0]) != "" || cds[0].Connectable.Connected {
		t.Fatalf("after DetachISO: %d CDs, iso %q, connected %v", len(cds), cdIso(cds[0]), cds[0].Connectable.Connected)
	}
}

func TestVSphereSeedSlots(t *testing.T) {
	v := newSimVSphere(t)
	ctx := context.Background()
	var _ SeedCapable = v
	vm, err := v.CreateVM(ctx, VMSpec{Name: "seeded", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}})
	if err != nil {
		t.Fatal(err)
	}
	// Slot 0 reuses the drive CreateVM made; slot 1 adds the second drive.
	if err := v.AttachISOToSlot(ctx, vm, SlotInstaller, "[LocalDS_0] iso/veeam.iso"); err != nil {
		t.Fatal(err)
	}
	if err := v.AttachISOToSlot(ctx, vm, SlotSeed, "[LocalDS_0] iso/seed.iso"); err != nil {
		t.Fatal(err)
	}
	cds := vsCDs(t, v, vm)
	if len(cds) != 2 {
		t.Fatalf("want 2 CD-ROMs, got %d", len(cds))
	}
	c0, _ := cdromForSlot(objDevices(t, v, vm), SlotInstaller)
	c1, _ := cdromForSlot(objDevices(t, v, vm), SlotSeed)
	if cdIso(c0) != "[LocalDS_0] iso/veeam.iso" || cdIso(c1) != "[LocalDS_0] iso/seed.iso" {
		t.Fatalf("slots: %q / %q", cdIso(c0), cdIso(c1))
	}
	if c0.ControllerKey != c1.ControllerKey || *c0.UnitNumber == *c1.UnitNumber {
		t.Errorf("both drives must share the IDE controller on different units")
	}
	// Re-attaching a slot edits the same drive.
	if err := v.AttachISOToSlot(ctx, vm, SlotSeed, "[LocalDS_0] iso/seed2.iso"); err != nil {
		t.Fatal(err)
	}
	if n := len(vsCDs(t, v, vm)); n != 2 {
		t.Fatalf("re-attach changed the drive count to %d", n)
	}

	// Detach the seed only: the installer stays attached; twice is harmless.
	for i := 0; i < 2; i++ {
		if err := v.DetachISOFromSlot(ctx, vm, SlotSeed); err != nil {
			t.Fatal(err)
		}
	}
	c0, _ = cdromForSlot(objDevices(t, v, vm), SlotInstaller)
	c1, _ = cdromForSlot(objDevices(t, v, vm), SlotSeed)
	if cdIso(c1) != "" || c1.Connectable.Connected {
		t.Errorf("seed slot not ejected: %q", cdIso(c1))
	}
	if cdIso(c0) != "[LocalDS_0] iso/veeam.iso" {
		t.Errorf("installer slot touched: %q", cdIso(c0))
	}
	if err := v.DetachISOFromSlot(ctx, vm, SlotInstaller); err != nil {
		t.Fatal(err)
	}
	if err := v.DetachISOFromSlot(ctx, vm, 2); err == nil {
		t.Error("unknown slot must be refused")
	}
}

func objDevices(t *testing.T, v *VSphere, vm VMRef) object.VirtualDeviceList {
	t.Helper()
	vmObj, err := v.vmObject(context.Background(), vm)
	if err != nil {
		t.Fatal(err)
	}
	devs, err := vmObj.Device(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return devs
}

func TestVSphereMAC(t *testing.T) {
	v := newSimVSphere(t)
	ctx := context.Background()
	const mac = "00:50:56:12:34:56"
	vm, err := v.CreateVM(ctx, VMSpec{Name: "mac", CPUs: 1, MemoryMiB: 1024, Disks: []int{8}, MAC: mac})
	if err != nil {
		t.Fatal(err)
	}
	nics := objDevices(t, v, vm).SelectByType((*types.VirtualVmxnet3)(nil))
	if len(nics) != 1 {
		t.Fatalf("want 1 NIC, got %d", len(nics))
	}
	card := nics[0].(types.BaseVirtualEthernetCard).GetVirtualEthernetCard()
	if card.AddressType != "manual" || !strings.EqualFold(card.MacAddress, mac) {
		t.Errorf("NIC address type %q mac %q", card.AddressType, card.MacAddress)
	}
	// Without a MAC the NIC stays generated, as before.
	vm2, err := v.CreateVM(ctx, VMSpec{Name: "nomac", CPUs: 1, MemoryMiB: 1024, Disks: []int{8}})
	if err != nil {
		t.Fatal(err)
	}
	card2 := objDevices(t, v, vm2).SelectByType((*types.VirtualVmxnet3)(nil))[0].(types.BaseVirtualEthernetCard).GetVirtualEthernetCard()
	if card2.AddressType == "manual" {
		t.Errorf("no MAC given but address type is manual")
	}
}

func TestVSphereDeleteISO(t *testing.T) {
	v := newSimVSphere(t)
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "seed.iso")
	if err := os.WriteFile(src, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	ref, err := v.UploadISO(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := v.FindISO(ctx, "seed.iso"); got != ref {
		t.Fatalf("uploaded ISO not found: %q vs %q", got, ref)
	}
	if err := v.DeleteISO(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if got, _ := v.FindISO(ctx, "seed.iso"); got != "" {
		t.Errorf("ISO still present after DeleteISO: %q", got)
	}
}
