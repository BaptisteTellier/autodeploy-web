package hypervisor

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	prismgoclient "github.com/nutanix-cloud-native/prism-go-client"
	v3client "github.com/nutanix-cloud-native/prism-go-client/v3"
)

const (
	nxVMID    = "11111111-1111-1111-1111-111111111111"
	nxImgID   = "22222222-2222-2222-2222-222222222222"
	nxSeedID  = "33333333-3333-3333-3333-333333333333"
	nxCluster = "44444444-4444-4444-4444-444444444444"
	nxSubnet  = "55555555-5555-5555-5555-555555555555"
)

// fakePrism is a minimal Prism v3 API (loopback test server): one VM whose spec
// round-trips through GET/PUT, plus VM create and image delete. It records the
// body of every state-changing request.
type fakePrism struct {
	mu      sync.Mutex
	spec    map[string]any
	puts    []map[string]any
	creates []map[string]any
	deletes []string
}

func newFakePrism(t *testing.T, disks ...map[string]any) (*Nutanix, *fakePrism) {
	t.Helper()
	f := &fakePrism{spec: map[string]any{
		"name":      "vm",
		"resources": map[string]any{"disk_list": toAnySlice(disks), "power_state": "ON"},
	}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/nutanix/v3")
		switch {
		case r.Method == http.MethodGet && path == "/vms/"+nxVMID:
			reply(map[string]any{"metadata": map[string]any{"kind": "vm", "uuid": nxVMID, "spec_version": 1}, "spec": f.spec})
		case r.Method == http.MethodPut && path == "/vms/"+nxVMID:
			f.puts = append(f.puts, body)
			f.spec, _ = body["spec"].(map[string]any)
			reply(map[string]any{"metadata": map[string]any{"uuid": nxVMID}})
		case r.Method == http.MethodPost && path == "/vms":
			f.creates = append(f.creates, body)
			reply(map[string]any{"metadata": map[string]any{"uuid": nxVMID}})
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "/images/"):
			f.deletes = append(f.deletes, path)
			reply(map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	port, _ := strconv.Atoi(portStr)
	nx, err := NewNutanix(NutanixConfig{
		Endpoint: host, Port: port, Username: "u", Password: "p", Insecure: true,
		Cluster: nxCluster, StorageContainer: "sc", Subnet: nxSubnet,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Build the v3 client against the loopback server and hand it to the driver.
	// (NewNutanix.client() does not set Credentials.URL, which the SDK needs as
	// its base URL; that is outside this change and reported separately.)
	c, err := v3client.NewV3Client(prismgoclient.Credentials{
		URL: srv.URL, Endpoint: host, Port: portStr, Username: "u", Password: "p", Insecure: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	nx.once.Do(func() { nx.svc = c.V3 })
	return nx, f
}

func toAnySlice(m []map[string]any) []any {
	out := make([]any, len(m))
	for i, v := range m {
		out[i] = v
	}
	return out
}

func nxCD(index int, image string) map[string]any {
	d := map[string]any{"device_properties": map[string]any{
		"device_type":  "CDROM",
		"disk_address": map[string]any{"adapter_type": "IDE", "device_index": index},
	}}
	if image != "" {
		d["data_source_reference"] = map[string]any{"kind": "image", "uuid": image}
	}
	return d
}

func nxDisk() map[string]any {
	return map[string]any{
		"device_properties": map[string]any{"device_type": "DISK", "disk_address": map[string]any{"adapter_type": "SCSI", "device_index": 0}},
		"disk_size_mib":     1024,
	}
}

func (f *fakePrism) diskList() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	res, _ := f.spec["resources"].(map[string]any)
	var out []map[string]any
	for _, d := range res["disk_list"].([]any) {
		out = append(out, d.(map[string]any))
	}
	return out
}

func cdImage(d map[string]any) string {
	ref, _ := d["data_source_reference"].(map[string]any)
	s, _ := ref["uuid"].(string)
	return s
}

func cdIndex(d map[string]any) int {
	dp := d["device_properties"].(map[string]any)
	return int(dp["disk_address"].(map[string]any)["device_index"].(float64))
}

// Classic path: AttachISO appends one IDE index 0 CD-ROM, DetachISO removes
// every CD-ROM and keeps the disks. Both are still a single PUT each.
func TestNutanixClassicISOUnchanged(t *testing.T) {
	nx, f := newFakePrism(t, nxDisk())
	ctx := context.Background()
	vm := VMRef{ID: nxVMID}
	if err := nx.AttachISO(ctx, vm, nxImgID); err != nil {
		t.Fatal(err)
	}
	dl := f.diskList()
	if len(f.puts) != 1 || len(dl) != 2 || cdIndex(dl[1]) != 0 || cdImage(dl[1]) != nxImgID {
		t.Fatalf("after AttachISO: %d puts, disk list %v", len(f.puts), dl)
	}
	if err := nx.DetachISO(ctx, vm); err != nil {
		t.Fatal(err)
	}
	dl = f.diskList()
	if len(f.puts) != 2 || len(dl) != 1 {
		t.Fatalf("after DetachISO: %d puts, disk list %v", len(f.puts), dl)
	}
	if dt := dl[0]["device_properties"].(map[string]any)["device_type"]; dt != "DISK" {
		t.Errorf("DetachISO removed the wrong device: %v", dl[0])
	}
}

func TestNutanixSeedSlots(t *testing.T) {
	nx, f := newFakePrism(t, nxDisk())
	ctx := context.Background()
	var _ SeedCapable = nx
	vm := VMRef{ID: nxVMID}
	if err := nx.AttachISOToSlot(ctx, vm, SlotInstaller, nxImgID); err != nil {
		t.Fatal(err)
	}
	if err := nx.AttachISOToSlot(ctx, vm, SlotSeed, nxSeedID); err != nil {
		t.Fatal(err)
	}
	dl := f.diskList()
	if len(dl) != 3 || cdIndex(dl[1]) != 0 || cdImage(dl[1]) != nxImgID || cdIndex(dl[2]) != 1 || cdImage(dl[2]) != nxSeedID {
		t.Fatalf("disk list after both attaches: %v", dl)
	}
	// Slot 0 builds the very entry the classic AttachISO builds.
	nx2, f2 := newFakePrism(t, nxDisk())
	if err := nx2.AttachISO(ctx, vm, nxImgID); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(f2.diskList()[1])
	b, _ := json.Marshal(dl[1])
	if string(a) != string(b) {
		t.Errorf("slot 0 entry differs from the classic one:\n%s\n%s", a, b)
	}

	puts := len(f.puts)
	if err := nx.DetachISOFromSlot(ctx, vm, SlotSeed); err != nil {
		t.Fatal(err)
	}
	dl = f.diskList()
	if len(dl) != 3 || cdImage(dl[2]) != "" || cdImage(dl[1]) != nxImgID {
		t.Fatalf("seed not ejected alone: %v", dl)
	}
	// Detaching an empty or missing slot sends nothing.
	if err := nx.DetachISOFromSlot(ctx, vm, SlotSeed); err != nil {
		t.Fatal(err)
	}
	if len(f.puts) != puts+1 {
		t.Errorf("second detach sent an update")
	}
	// Re-attaching reuses the drive.
	if err := nx.AttachISOToSlot(ctx, vm, SlotSeed, nxSeedID); err != nil {
		t.Fatal(err)
	}
	if len(f.diskList()) != 3 {
		t.Errorf("re-attach added a drive")
	}
	if err := nx.DetachISOFromSlot(ctx, vm, 5); err == nil {
		t.Error("unknown slot must be refused")
	}
}

func TestNutanixMACAndDeleteISO(t *testing.T) {
	nx, f := newFakePrism(t)
	ctx := context.Background()
	const mac = "00:50:56:12:34:56"
	if _, err := nx.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}, MAC: mac}); err != nil {
		t.Fatal(err)
	}
	if _, err := nx.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}}); err != nil {
		t.Fatal(err)
	}
	nic := func(i int) map[string]any {
		res := f.creates[i]["spec"].(map[string]any)["resources"].(map[string]any)
		return res["nic_list"].([]any)[0].(map[string]any)
	}
	if nic(0)["mac_address"] != mac {
		t.Errorf("NIC mac_address = %v", nic(0)["mac_address"])
	}
	if _, has := nic(1)["mac_address"]; has {
		t.Errorf("no MAC given but the NIC has one: %v", nic(1))
	}
	if err := nx.DeleteISO(ctx, nxSeedID); err != nil {
		t.Fatal(err)
	}
	if len(f.deletes) != 1 || f.deletes[0] != "/images/"+nxSeedID {
		t.Errorf("deletes: %v", f.deletes)
	}
	if err := nx.DeleteISO(ctx, "../vms/x"); err == nil {
		t.Error("a non-UUID image ref must be refused")
	}
}
