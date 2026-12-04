package hypervisor

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This is an INTEGRATION test that talks to a real Proxmox VE. It is skipped
// unless credentials are provided, so `go test ./...` stays green in CI.
//
// Provide credentials either as environment variables or — easier — in a
// gitignored file next to this test: internal/hypervisor/.pvetest.env
// (KEY=VALUE per line). See README / the value names in envCreds() below.
//
// Per scope: this test only creates a VM and uploads+attaches the ISO. It does
// NOT power the VM on. It cleans up the VM (and the uploaded test ISO) on exit.

func loadPVEEnv(t *testing.T) map[string]string {
	t.Helper()
	env := map[string]string{}
	// 1) file (next to this test) — optional.
	if f, err := os.Open(".pvetest.env"); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if ok {
				// Strip an inline " # comment" (space before #) so a value like
				// `proxmox   # node name` becomes just `proxmox`.
				if i := strings.Index(v, " #"); i >= 0 {
					v = v[:i]
				}
				env[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	// 2) process env overrides the file.
	for _, k := range []string{
		"PVE_URL", "PVE_NODE", "PVE_STORAGE", "PVE_ISO_STORAGE", "PVE_BRIDGE",
		"PVE_USER", "PVE_PASSWORD", "PVE_TOKEN_ID", "PVE_TOKEN_SECRET",
		"PVE_INSECURE", "PVE_TEST_ISO",
	} {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

// makeDummyISO writes a tiny placeholder .iso so the upload path can be
// exercised without shipping a 20 GB image. Proxmox stores ISO content by
// extension and does not validate ISO9660 structure on upload.
func makeDummyISO(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "autodeploy-itest.iso")
	if err := os.WriteFile(path, []byte("autodeploy-web proxmox integration test placeholder\n"), 0o644); err != nil {
		t.Fatalf("write dummy iso: %v", err)
	}
	return path
}

// skipIfUnreachable converts a network-connectivity failure (host down / no
// route / timeout / refused) into t.Skip, so a stale .pvetest.env pointing at an
// offline lab does not fail `go test ./...` on a dev box. Genuine API/logic
// errors still fail the test.
func skipIfUnreachable(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	s := err.Error()
	for _, m := range []string{
		"dial tcp", "no route to host", "connection refused", "i/o timeout",
		"context deadline exceeded", "TLS handshake timeout", "network is unreachable",
	} {
		if strings.Contains(s, m) {
			t.Skipf("host unreachable (%v) — skipping integration test", err)
		}
	}
}

func TestProxmoxCreateAndAttachISO(t *testing.T) {
	env := loadPVEEnv(t)
	if env["PVE_URL"] == "" {
		t.Skip("no PVE_URL — set credentials in internal/hypervisor/.pvetest.env or env vars to run this integration test")
	}

	cfg := ProxmoxConfig{
		BaseURL:     env["PVE_URL"],
		Node:        env["PVE_NODE"],
		Storage:     env["PVE_STORAGE"],
		ISOStorage:  env["PVE_ISO_STORAGE"],
		Username:    env["PVE_USER"],
		Password:    env["PVE_PASSWORD"],
		TokenID:     env["PVE_TOKEN_ID"],
		TokenSecret: env["PVE_TOKEN_SECRET"],
		Insecure:    env["PVE_INSECURE"] != "false", // self-signed by default
	}
	bridge := env["PVE_BRIDGE"]
	if bridge == "" {
		bridge = "vmbr0"
	}

	hv, err := NewProxmox(cfg)
	if err != nil {
		t.Fatalf("NewProxmox: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	// --- Upload ISO (real one if provided, else a tiny placeholder) ---
	isoPath := env["PVE_TEST_ISO"]
	if isoPath == "" {
		isoPath = makeDummyISO(t)
	}
	isoRef, err := hv.UploadISO(ctx, isoPath, func(done, total int64) {
		t.Logf("upload progress: %d/%d bytes", done, total)
	})
	if err != nil {
		skipIfUnreachable(t, err) // stale .pvetest.env pointing at an offline lab → skip, not fail
		t.Fatalf("UploadISO: %v", err)
	}
	t.Logf("uploaded ISO: %s", isoRef)
	// Best-effort ISO cleanup (only the placeholder we created).
	if env["PVE_TEST_ISO"] == "" {
		t.Cleanup(func() {
			n, err := hv.client.Node(context.Background(), cfg.Node)
			if err != nil {
				return
			}
			store, err := n.Storage(context.Background(), cfg.isoStorage())
			if err != nil {
				return
			}
			if task, err := store.DeleteContent(context.Background(), isoRef); err == nil {
				_ = waitTask(context.Background(), task, time.Minute)
			}
		})
	}

	// --- Create VM (powered off) ---
	spec := VMSpec{
		Name:      "autodeploy-itest",
		CPUs:      1,
		MemoryMiB: 1024,
		Disks:     []int{1},
		Bridge:    bridge,
		UEFI:      true, // exercise the OVMF + EFI-disk path
	}
	vm, err := hv.CreateVM(ctx, spec)
	if err != nil {
		t.Fatalf("CreateVM: %v", err)
	}
	t.Logf("created VM %s on node %s", vm.ID, vm.Node)
	t.Cleanup(func() {
		if err := hv.Destroy(context.Background(), vm); err != nil {
			t.Logf("cleanup: destroy VM %s: %v", vm.ID, err)
		}
	})

	// --- Attach ISO + set boot order (config only, NO power on) ---
	if err := hv.AttachISO(ctx, vm, isoRef); err != nil {
		t.Fatalf("AttachISO: %v", err)
	}
	if err := hv.SetBootFromCD(ctx, vm); err != nil {
		t.Fatalf("SetBootFromCD: %v", err)
	}

	// The VM must remain powered off — this test never boots it.
	state, err := hv.Status(ctx, vm)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if state != PowerOff {
		t.Errorf("VM state = %q, want %q (test must not boot the VM)", state, PowerOff)
	}
	t.Logf("OK: VM %s created with ISO %s attached, left powered off", vm.ID, isoRef)
}

// TestProxmoxSeedSlotsLab is the opt-in lab check of the seed-deploy driver
// calls (design S3.9, open questions 4 and 12). It is skipped unless
// PVE_SEED_TEST=1 is set in the process environment, on top of the usual PVE_*
// credentials, so a plain `go test ./...` never reaches a hypervisor for it.
//
// It uploads two placeholder ISOs, creates a q35/OVMF VM with a fixed MAC,
// attaches both CD slots, detaches both, and deletes the "seed" through the API
// token. It never powers the VM on. Questions it answers in the lab:
//   - Q12: does attaching slot 1 (ide3) succeed on this q35 VM? If not, change
//     proxmoxSeedCDKey to "sata1".
//   - Q4: can the configured token delete ISO content? A 403 here means the
//     deployment would end in delete-failed.
//
// Question 13 (the first adapter name of a 13.2 VSA on q35) cannot be read
// from here: boot a real VSA with a seed and read the name on its console.
func TestProxmoxSeedSlotsLab(t *testing.T) {
	if os.Getenv("PVE_SEED_TEST") == "" {
		t.Skip("opt-in lab test: set PVE_SEED_TEST=1 and the PVE_* credentials to run it")
	}
	env := loadPVEEnv(t)
	if env["PVE_URL"] == "" {
		t.Skip("no PVE_URL")
	}
	cfg := ProxmoxConfig{
		BaseURL: env["PVE_URL"], Node: env["PVE_NODE"], Storage: env["PVE_STORAGE"], ISOStorage: env["PVE_ISO_STORAGE"],
		Username: env["PVE_USER"], Password: env["PVE_PASSWORD"], TokenID: env["PVE_TOKEN_ID"], TokenSecret: env["PVE_TOKEN_SECRET"],
		Insecure: env["PVE_INSECURE"] != "false",
	}
	bridge := env["PVE_BRIDGE"]
	if bridge == "" {
		bridge = "vmbr0"
	}
	hv, err := NewProxmox(cfg)
	if err != nil {
		t.Fatalf("NewProxmox: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	upload := func(name string) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, []byte("autodeploy-web seed lab test placeholder\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ref, err := hv.UploadISO(ctx, p, nil)
		if err != nil {
			skipIfUnreachable(t, err)
			t.Fatalf("UploadISO %s: %v", name, err)
		}
		return ref
	}
	installer := upload("adw-lab-installer.iso")
	t.Cleanup(func() { _ = hv.DeleteISO(context.Background(), installer) })
	seed := upload("adw-lab-seed.iso")
	seedGone := false
	t.Cleanup(func() {
		if !seedGone {
			_ = hv.DeleteISO(context.Background(), seed)
		}
	})

	vm, err := hv.CreateVM(ctx, VMSpec{Name: "autodeploy-seed-itest", CPUs: 1, MemoryMiB: 1024, Disks: []int{1}, Bridge: bridge, UEFI: true, MAC: "02:00:00:ad:00:01"})
	if err != nil {
		t.Fatalf("CreateVM with MAC: %v", err)
	}
	t.Cleanup(func() { _ = hv.Destroy(context.Background(), vm) })

	if err := hv.AttachISOToSlot(ctx, vm, SlotInstaller, installer); err != nil {
		t.Fatalf("attach slot 0: %v", err)
	}
	if err := hv.AttachISOToSlot(ctx, vm, SlotSeed, seed); err != nil {
		t.Fatalf("attach slot 1 (%s): %v: if this is a q35 limit, change proxmoxSeedCDKey to sata1", proxmoxSeedCDKey, err)
	}
	if err := hv.SetBootDiskThenCD(ctx, vm); err != nil {
		t.Fatalf("SetBootDiskThenCD: %v", err)
	}
	// OVMF only exposes boot-order devices to GRUB: without the seed drive in
	// the order, the installer stops at its menu instead of installing.
	if v, err := hv.vm(ctx, vm); err != nil {
		t.Fatalf("read VM config: %v", err)
	} else if got := v.VirtualMachineConfig.Boot; got != "order=scsi0;ide2;"+proxmoxSeedCDKey {
		t.Errorf("boot order %q, want the seed drive listed last", got)
	}
	for _, slot := range []int{SlotSeed, SlotInstaller} {
		if err := hv.DetachISOFromSlot(ctx, vm, slot); err != nil {
			t.Fatalf("detach slot %d: %v", slot, err)
		}
	}
	if err := hv.DeleteISO(ctx, seed); err != nil {
		t.Fatalf("DeleteISO %s: %v: the token cannot delete ISO content (delete-failed in a real deployment)", seed, err)
	}
	seedGone = true
	if st, err := hv.Status(ctx, vm); err != nil || st != PowerOff {
		t.Errorf("VM state %q err %v, want off", st, err)
	}
	t.Logf("OK: both CD slots attach and detach, the seed %s was deleted", seed)
}
