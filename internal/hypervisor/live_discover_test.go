package hypervisor

import (
	"bufio"
	"context"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Live discovery tests: run the same inventory listing as the deploy form's
// Connect button against real lab hosts and log what each picker would offer.
// All four are read-only (log in, list, log out) and skip when their gitignored
// credentials file is absent, so CI stays green:
//
//	internal/hypervisor/.pvetest.env   Proxmox VE  (PVE_*)
//	internal/hypervisor/.vstest.env    vSphere     (VS_*)
//	internal/hypervisor/.hvtest.env    Hyper-V     (HV_*)
//	internal/hypervisor/.wstest.env    Workstation (WS_*)
//
// Run them all with: go test ./internal/hypervisor/ -run DiscoverLive -v

// loadTestEnv reads KEY=VALUE lines from file (if present); process
// environment variables starting with prefix override it.
func loadTestEnv(file, prefix string) map[string]string {
	env := map[string]string{}
	if f, err := os.Open(file); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if k, v, ok := strings.Cut(line, "="); ok {
				if i := strings.Index(v, " #"); i >= 0 {
					v = v[:i]
				}
				env[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
		f.Close()
	}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, prefix) && v != "" {
			env[k] = v
		}
	}
	return env
}

func envBool(env map[string]string, k string) bool {
	b, _ := strconv.ParseBool(env[k])
	return b
}

func envInt(env map[string]string, k string) int {
	n, _ := strconv.Atoi(env[k])
	return n
}

// logDiscovered prints every option and fails when a required picker is empty
// (the form would then fall back to a blank text field).
func logDiscovered(t *testing.T, res map[string][]Option, required ...string) {
	t.Helper()
	keys := make([]string, 0, len(res))
	for k := range res {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, o := range res[k] {
			label := o.Label
			if label == "" {
				label = o.Value
			}
			t.Logf("%-18s %s", k, label)
		}
	}
	for _, k := range required {
		if len(res[k]) == 0 {
			t.Errorf("%s: nothing discovered — the deploy form would show an empty field", k)
		}
	}
}

func liveCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestProxmoxDiscoverLive(t *testing.T) {
	env := loadTestEnv(".pvetest.env", "PVE_")
	if env["PVE_URL"] == "" {
		t.Skip("no PVE_URL — fill internal/hypervisor/.pvetest.env to run this test")
	}
	res, err := DiscoverProxmox(liveCtx(t), ProxmoxConnConfig{
		BaseURL: env["PVE_URL"], Username: env["PVE_USER"], Password: env["PVE_PASSWORD"],
		TokenID: env["PVE_TOKEN_ID"], TokenSecret: env["PVE_TOKEN_SECRET"],
		Insecure: envBool(env, "PVE_INSECURE"), Node: env["PVE_NODE"],
	})
	if err != nil {
		skipIfUnreachable(t, err)
		t.Fatalf("discover: %v", err)
	}
	logDiscovered(t, res, "pve_node")
}

func TestVSphereDiscoverLive(t *testing.T) {
	env := loadTestEnv(".vstest.env", "VS_")
	if env["VS_URL"] == "" {
		t.Skip("no VS_URL — fill internal/hypervisor/.vstest.env to run this test")
	}
	res, err := DiscoverVSphere(liveCtx(t), VSphereConnConfig{
		URL: env["VS_URL"], Username: env["VS_USER"], Password: env["VS_PASSWORD"],
		Insecure: envBool(env, "VS_INSECURE"), Datacenter: env["VS_DATACENTER"],
	})
	if err != nil {
		skipIfUnreachable(t, err)
		t.Fatalf("discover: %v", err)
	}
	logDiscovered(t, res, "vs_datacenter", "vs_datastore", "vs_iso_datastore", "vs_network")
}

func TestHyperVDiscoverLive(t *testing.T) {
	env := loadTestEnv(".hvtest.env", "HV_")
	if env["HV_HOST"] == "" {
		t.Skip("no HV_HOST — fill internal/hypervisor/.hvtest.env to run this test")
	}
	res, err := DiscoverHyperV(liveCtx(t), HyperVConnConfig{
		Host: env["HV_HOST"], Port: envInt(env, "HV_PORT"),
		Username: env["HV_USER"], Password: env["HV_PASSWORD"],
		HTTPS: envBool(env, "HV_HTTPS"), Insecure: envBool(env, "HV_INSECURE"),
	})
	if err != nil {
		skipIfUnreachable(t, err)
		t.Fatalf("discover: %v", err)
	}
	logDiscovered(t, res, "hv_switch", "hv_vm_path")
}

func TestWorkstationDiscoverLive(t *testing.T) {
	env := loadTestEnv(".wstest.env", "WS_")
	if env["WS_HOST"] == "" {
		t.Skip("no WS_HOST — fill internal/hypervisor/.wstest.env to run this test")
	}
	res, err := DiscoverWorkstation(liveCtx(t), WorkstationConnConfig{
		Host: env["WS_HOST"], Port: envInt(env, "WS_PORT"),
		Username: env["WS_USER"], Password: env["WS_PASSWORD"],
		HTTPS: envBool(env, "WS_HTTPS"), Insecure: envBool(env, "WS_INSECURE"),
	})
	if err != nil {
		skipIfUnreachable(t, err)
		t.Fatalf("discover: %v", err)
	}
	logDiscovered(t, res, "ws_install_dir", "ws_vnet")
}
