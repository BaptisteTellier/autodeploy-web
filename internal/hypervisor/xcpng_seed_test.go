package hypervisor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	xenVMUUID   = "11111111-1111-1111-1111-111111111111"
	xenISOUUID  = "22222222-2222-2222-2222-222222222222"
	xenSeedUUID = "33333333-3333-3333-3333-333333333333"
)

type fakeVBD struct {
	ref, typ, userdevice string
	empty                bool
	vdi                  string
}

// fakeXAPI is a minimal XenAPI (XML-RPC over a loopback test server): one VM
// with a list of VBDs, enough for the CD slot calls. Every call is recorded as
// "Method(arg)"; the latest body of each method is kept raw.
type fakeXAPI struct {
	mu      sync.Mutex
	vbds    []*fakeVBD
	calls   []string
	bodies  map[string]string
	nextVBD int
}

var (
	reMethod = regexp.MustCompile(`<methodName>([^<]*)</methodName>`)
	reString = regexp.MustCompile(`<param>\s*<value>(?:<string>)?([^<]*)`)
	reUserDv = regexp.MustCompile(`<name>userdevice</name>\s*<value>(?:<string>)?([^<]*)`)
)

func newFakeXAPI(t *testing.T, vbds ...*fakeVBD) (*XCPng, *fakeXAPI) {
	t.Helper()
	f := &fakeXAPI{vbds: vbds, bodies: map[string]string{}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		method := reMethod.FindStringSubmatch(body)[1]
		var args []string
		for _, m := range reString.FindAllStringSubmatch(body, -1) {
			args = append(args, m[1])
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		arg := ""
		if len(args) > 1 {
			arg = args[1] // args[0] is the session
		}
		f.calls = append(f.calls, method+"("+arg+")")
		f.bodies[method] = body

		str := func(s string) string { return "<value><string>" + s + "</string></value>" }
		value := str("OpaqueRef:x")
		find := func() *fakeVBD {
			for _, v := range f.vbds {
				if v.ref == arg {
					return v
				}
			}
			return &fakeVBD{}
		}
		switch method {
		case "session.login_with_password":
			value = str("OpaqueRef:session")
		case "VM.get_by_uuid":
			value = str("OpaqueRef:vm")
		case "VM.get_VBDs":
			value = "<value><array><data>"
			for _, v := range f.vbds {
				value += str(v.ref)
			}
			value += "</data></array></value>"
		case "VBD.get_type":
			value = str(find().typ)
		case "VBD.get_userdevice":
			value = str(find().userdevice)
		case "VBD.get_empty":
			b := "0"
			if find().empty {
				b = "1"
			}
			value = "<value><boolean>" + b + "</boolean></value>"
		case "VBD.create":
			f.nextVBD++
			ref := fmt.Sprintf("OpaqueRef:newvbd%d", f.nextVBD)
			ud := reUserDv.FindStringSubmatch(body)[1]
			f.vbds = append(f.vbds, &fakeVBD{ref: ref, typ: "CD", userdevice: ud, empty: true})
			value = str(ref)
		case "VBD.insert":
			v := find()
			v.empty, v.vdi = false, args[2]
		case "VBD.eject":
			v := find()
			v.empty, v.vdi = true, ""
		case "VDI.get_by_uuid":
			value = str("OpaqueRef:vdi-" + arg)
		case "VDI.get_uuid":
			value = str(xenISOUUID)
		}
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, `<?xml version="1.0"?><methodResponse><params><param><value><struct>`+
			`<member><name>Status</name><value><string>Success</string></value></member>`+
			`<member><name>Value</name>`+value+`</member></struct></value></param></params></methodResponse>`)
	}))
	t.Cleanup(srv.Close)
	x, err := NewXCPng(XCPngConfig{Host: srv.URL, Username: "u", Password: "p", Insecure: true, SR: xenISOUUID, ISOSR: xenISOUUID, Network: xenSeedUUID})
	if err != nil {
		t.Fatal(err)
	}
	return x, f
}

func (f *fakeXAPI) vbd(ref string) *fakeVBD {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.vbds {
		if v.ref == ref {
			return v
		}
	}
	return nil
}

func (f *fakeXAPI) callsPrefix(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func xenDisks() []*fakeVBD {
	return []*fakeVBD{
		{ref: "OpaqueRef:d0", typ: "Disk", userdevice: "0"},
		{ref: "OpaqueRef:d1", typ: "Disk", userdevice: "1"},
	}
}

// The classic path still inserts into / ejects from the first CD VBD with the
// same XenAPI calls: VBD.insert (no create, no empty check) and VBD.eject.
func TestXCPngClassicISOUnchanged(t *testing.T) {
	vbds := append(xenDisks(), &fakeVBD{ref: "OpaqueRef:cd", typ: "CD", userdevice: "2", empty: true})
	x, f := newFakeXAPI(t, vbds...)
	ctx := context.Background()
	vm := VMRef{ID: xenVMUUID}
	if err := x.AttachISO(ctx, vm, xenISOUUID); err != nil {
		t.Fatal(err)
	}
	if err := x.DetachISO(ctx, vm); err != nil {
		t.Fatal(err)
	}
	if got := f.callsPrefix("VBD.insert"); len(got) != 1 || got[0] != "VBD.insert(OpaqueRef:cd)" {
		t.Errorf("insert calls: %v", got)
	}
	if got := f.callsPrefix("VBD.eject"); len(got) != 1 || got[0] != "VBD.eject(OpaqueRef:cd)" {
		t.Errorf("eject calls: %v", got)
	}
	for _, c := range []string{"VBD.create", "VBD.get_empty", "VDI.destroy"} {
		if got := f.callsPrefix(c); len(got) != 0 {
			t.Errorf("classic path must not call %s: %v", c, got)
		}
	}
}

func TestXCPngSeedSlots(t *testing.T) {
	vbds := append(xenDisks(), &fakeVBD{ref: "OpaqueRef:cd", typ: "CD", userdevice: "2", empty: true})
	x, f := newFakeXAPI(t, vbds...)
	ctx := context.Background()
	var _ SeedCapable = x
	vm := VMRef{ID: xenVMUUID}

	if err := x.AttachISOToSlot(ctx, vm, SlotInstaller, xenISOUUID); err != nil {
		t.Fatal(err)
	}
	if got := f.callsPrefix("VBD.create"); len(got) != 0 {
		t.Fatalf("slot 0 must reuse the existing drive: %v", got)
	}
	if err := x.AttachISOToSlot(ctx, vm, SlotSeed, xenSeedUUID); err != nil {
		t.Fatal(err)
	}
	if got := f.callsPrefix("VBD.create"); len(got) != 1 {
		t.Fatalf("slot 1 must create one CD VBD, got %v", got)
	}
	if got := reUserDv.FindStringSubmatch(f.bodies["VBD.create"]); got == nil || got[1] != "3" {
		t.Errorf("seed CD must take userdevice 3, got %v", got)
	}
	if v := f.vbd("OpaqueRef:cd"); !strings.Contains(v.vdi, xenISOUUID) {
		t.Errorf("installer CD holds %q", v.vdi)
	}
	seed := f.vbd("OpaqueRef:newvbd1")
	if seed == nil || seed.empty || !strings.Contains(seed.vdi, xenSeedUUID) {
		t.Fatalf("seed VBD: %+v", seed)
	}

	// Detach the seed only; twice is harmless (the second sees it empty).
	for i := 0; i < 2; i++ {
		if err := x.DetachISOFromSlot(ctx, vm, SlotSeed); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.callsPrefix("VBD.eject"); len(got) != 1 || got[0] != "VBD.eject(OpaqueRef:newvbd1)" {
		t.Errorf("eject calls: %v", got)
	}
	if f.vbd("OpaqueRef:cd").empty {
		t.Error("installer CD must stay attached")
	}
	if err := x.DetachISOFromSlot(ctx, vm, 2); err == nil {
		t.Error("unknown slot must be refused")
	}
}

// With three data disks the CD drives would land on userdevice 3 and 4: the
// seed would be out of the emulated IDE range, so it is refused.
func TestXCPngSeedRefusedBeyondEmulatedDevices(t *testing.T) {
	vbds := append(xenDisks(),
		&fakeVBD{ref: "OpaqueRef:d2", typ: "Disk", userdevice: "2"},
		&fakeVBD{ref: "OpaqueRef:cd", typ: "CD", userdevice: "3", empty: true})
	x, f := newFakeXAPI(t, vbds...)
	err := x.AttachISOToSlot(context.Background(), VMRef{ID: xenVMUUID}, SlotSeed, xenSeedUUID)
	if err == nil || !strings.Contains(err.Error(), strconv.Itoa(xcpngMaxEmulatedUserdevice)) {
		t.Fatalf("want a device-limit error, got %v", err)
	}
	if got := f.callsPrefix("VBD.create"); len(got) != 0 {
		t.Error("no VBD must be created past the limit")
	}
}

func TestXCPngMACAndDeleteISO(t *testing.T) {
	x, f := newFakeXAPI(t)
	ctx := context.Background()
	reMAC := regexp.MustCompile(`<name>MAC</name>\s*<value>(?:<string>)?([^<]*)`)
	if _, err := x.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}, MAC: "00:50:56:AB:CD:EF"}); err != nil {
		t.Fatal(err)
	}
	if got := reMAC.FindStringSubmatch(f.bodies["VIF.create"]); got == nil || got[1] != "00:50:56:ab:cd:ef" {
		t.Errorf("VIF.create must carry the lower-case MAC, got %v", got)
	}
	if _, err := x.CreateVM(ctx, VMSpec{Name: "n", CPUs: 2, MemoryMiB: 2048, Disks: []int{8}}); err != nil {
		t.Fatal(err)
	}
	if got := reMAC.FindStringSubmatch(f.bodies["VIF.create"]); got == nil || got[1] != "" {
		t.Errorf("no MAC given: the VIF MAC must stay empty, got %v", got)
	}
	if err := x.DeleteISO(ctx, xenSeedUUID); err != nil {
		t.Fatal(err)
	}
	if got := f.callsPrefix("VDI.destroy"); len(got) != 1 || got[0] != "VDI.destroy(OpaqueRef:vdi-"+xenSeedUUID+")" {
		t.Errorf("destroy calls: %v", got)
	}
	if err := x.DeleteISO(ctx, "not-a-uuid"); err == nil {
		t.Error("a non-UUID ref must be refused")
	}
}
