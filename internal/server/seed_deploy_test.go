package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
)

// fakeVSA answers the token endpoint with the given status and body.
func fakeVSA(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/oauth2/token") {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func hookFor(srv *httptest.Server, cfg config.Config) deploy.ReadyFunc {
	return seedReadyHookWith(map[string]config.Config{"out": cfg}, seedReadyOpts{
		baseURL:    func(string) string { return srv.URL },
		tempSettle: 150 * time.Millisecond,
		tempPoll:   5 * time.Millisecond,
	})
}

func vsaCfg(temp bool) config.Config {
	return config.Config{ApplianceType: "VSA", VeeamAdminPassword: "pw", VeeamAdminIsTempPassword: config.FlexBool(temp)}
}

func TestSeedReadyHook(t *testing.T) {
	node := deploy.NodeDeploy{OutputID: "out"}
	noLog := func(string) {}
	ctx := context.Background()

	if seedReadyHook(nil) != nil {
		t.Error("no seed output: the hook must be nil")
	}

	// VSA, normal password: a successful login is "configured".
	ok := fakeVSA(t, 200, `{"access_token":"t"}`)
	if err := hookFor(ok, vsaCfg(false))(ctx, node, "10.0.0.1", noLog); err != nil {
		t.Errorf("VSA login ok: %v", err)
	}

	// VIA nodes have no REST API; an unknown output has no probe either.
	via := vsaCfg(false)
	via.ApplianceType = "VIAHR"
	if err := hookFor(ok, via)(ctx, node, "10.0.0.1", noLog); !errors.Is(err, deploy.ErrSettle) {
		t.Errorf("VIA: %v, want ErrSettle", err)
	}
	if err := hookFor(ok, vsaCfg(false))(ctx, deploy.NodeDeploy{OutputID: "other"}, "10.0.0.1", noLog); !errors.Is(err, deploy.ErrSettle) {
		t.Errorf("unknown output: %v, want ErrSettle", err)
	}

	// VSA, temporary password, appliance asks for a change: configured at once.
	change := fakeVSA(t, 400, `{"message":"The password must be changed before the first login."}`)
	start := time.Now()
	if err := hookFor(change, vsaCfg(true))(ctx, node, "10.0.0.1", noLog); err != nil || time.Since(start) > 100*time.Millisecond {
		t.Errorf("password change answer: err %v after %s", err, time.Since(start))
	}

	// VSA, temporary password, a plain refusal: nothing distinct to see, so the
	// settle delay bounds the wait and then counts as configured.
	deny := fakeVSA(t, 400, `{"message":"Invalid username or password."}`)
	start = time.Now()
	if err := hookFor(deny, vsaCfg(true))(ctx, node, "10.0.0.1", noLog); err != nil || time.Since(start) < 140*time.Millisecond {
		t.Errorf("plain refusal: err %v after %s, want nil after the settle", err, time.Since(start))
	}

	// The wait stops with the context.
	cctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := hookFor(deny, vsaCfg(true))(cctx, node, "10.0.0.1", noLog); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("canceled wait: %v", err)
	}
}

// seedOutput writes a seed output folder; tweak edits the config JSON.
func seedOutput(t *testing.T, s *Server, id string, tweak map[string]any) {
	t.Helper()
	dir := filepath.Join(s.deps.DataDir, "output", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{
		"LegacyISOPatch": false, "ApplianceType": "VSA", "Hostname": "vsa-" + id, "UseDHCP": true,
		"InstallMode": "install", "SeedISO": id + "_seed.iso", "VeeamAdminPassword": "Adm1n!Passw0rd#xyz",
	}
	for k, v := range tweak {
		cfg[k] = v
	}
	raw, _ := json.Marshal(cfg)
	for name, body := range map[string][]byte{jobConfigName: raw, id + "_seed.iso": []byte("iso")} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func classicOutput(t *testing.T, s *Server, id string) {
	t.Helper()
	dir := filepath.Join(s.deps.DataDir, "output", id)
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, jobConfigName), []byte(`{"LegacyISOPatch": true, "ApplianceType": "VSA", "Hostname": "old"}`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "old.iso"), []byte("iso"), 0o600)
}

func postDeploy(t *testing.T, s *Server, h http.Handler, v url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/deploy", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(sessionCookieFor(s))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestDeployStartSeedRefusals covers the refusals that happen before any
// hypervisor connection is built (so nothing here touches a network).
func TestDeployStartSeedRefusals(t *testing.T) {
	s, h := newSeedServer(t)
	s.deps.DeployManager = deploy.NewManager(nil)
	seedOutput(t, s, "seed1", map[string]any{"VeeamAdminIsTempPassword": true})
	seedOutput(t, s, "seed2", nil)
	seedOutput(t, s, "seedvia", map[string]any{"ApplianceType": "VIA"})
	classicOutput(t, s, "classic1")
	// A patched-ISO VIA output, for the mixed-method case.
	viaDir := filepath.Join(s.deps.DataDir, "output", "classicvia")
	_ = os.MkdirAll(viaDir, 0o700)
	_ = os.WriteFile(filepath.Join(viaDir, jobConfigName), []byte(`{"LegacyISOPatch": true, "ApplianceType": "VIA", "Hostname": "oldvia"}`), 0o600)
	_ = os.WriteFile(filepath.Join(viaDir, "oldvia.iso"), []byte("iso"), 0o600)

	base := func() url.Values {
		return url.Values{
			"kind": {"vsa+proxy"}, "provider": {"proxmox"}, "vsa_base_iso": {"a.iso"}, "via_base_iso": {"a.iso"},
			"node_0_output": {"seed2"}, "node_1_output": {"seedvia"},
			// Building the client makes no network call; these only let it be built
			// for the refusals that come after it (the address is never contacted).
			"pve_url": {"https://127.0.0.1:1/api2/json"}, "pve_node": {"pve"}, "pve_storage": {"local-lvm"},
			"pve_token_id": {"u@pam!t"}, "pve_token_secret": {"x"},
		}
	}
	cases := []struct {
		name   string
		mod    func(url.Values)
		status int
		want   string
	}{
		{"mixed outputs", func(v url.Values) { v.Set("node_1_output", "classicvia") }, 422, "either configuration disks or patched ISOs"},
		{"role mismatch", func(v url.Values) { v.Set("node_1_output", "seed1") }, 422, "does not match the slot role"},
		{"same static IP", func(v url.Values) {
			seedOutput(t, s, "ipvsa", map[string]any{"UseDHCP": false, "StaticIP": "10.0.0.5", "MacAddress": "00:50:56:aa:bb:01"})
			seedOutput(t, s, "ipvia", map[string]any{"ApplianceType": "VIA", "UseDHCP": false, "StaticIP": "10.0.0.5", "MacAddress": "00:50:56:aa:bb:02"})
			v.Set("node_0_output", "ipvsa")
			v.Set("node_1_output", "ipvia")
		}, 422, "10.0.0.5"},
		{"kickstart and seed", func(v url.Values) { v.Set("remote_ks", "on") }, 422, "kickstart cannot be combined"},
		{"seed with install mode none", func(v url.Values) {
			seedOutput(t, s, "seed3", map[string]any{"ApplianceType": "VIA", "InstallMode": "none"})
			v.Set("node_1_output", "seed3")
		}, 422, "install mode"},
		{"wiring with a temporary admin password", func(v url.Values) {
			v.Set("node_0_output", "seed1")
			v.Set("node_1_output", "seedvia")
			v.Set("wire", "on")
		}, 422, "temporary admin password"},
	}
	for _, tc := range cases {
		v := base()
		tc.mod(v)
		rec := postDeploy(t, s, h, v)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: status %d body %q, want %d containing %q", tc.name, rec.Code, rec.Body.String(), tc.status, tc.want)
		}
	}
	if len(s.deps.DeployManager.List()) != 0 {
		t.Error("a refused request must not start a deployment")
	}
}

// A temporary SO or extra-user password must not trigger the D8 wiring refusal:
// only a temporary admin password does.
func TestDeployWiringIgnoresNonAdminTempPassword(t *testing.T) {
	s, h := newSeedServer(t)
	s.deps.DeployManager = deploy.NewManager(nil)
	seedOutput(t, s, "seedso", map[string]any{
		"VeeamAdminIsTempPassword": false, "VeeamSoIsTempPassword": true,
		"Users": []map[string]any{{"name": "u1", "password": "x", "role": "HostAdmin", "isTempPassword": true}},
	})
	v := url.Values{
		"kind": {"vsa"}, "provider": {"proxmox"}, "vsa_base_iso": {"a.iso"},
		"node_0_output": {"seedso"}, "wire": {"on"},
		"pve_url": {"https://127.0.0.1:1/api2/json"}, "pve_node": {"pve"}, "pve_storage": {"local-lvm"},
		"pve_token_id": {"u@pam!t"}, "pve_token_secret": {"x"},
	}
	rec := postDeploy(t, s, h, v)
	if strings.Contains(rec.Body.String(), "temporary admin password") {
		t.Errorf("wiring refused for a non-admin temporary password: %d %q", rec.Code, rec.Body.String())
	}
}

func TestDeployPageOffersSeedOutputs(t *testing.T) {
	s, h := newSeedServer(t)
	seedOutput(t, s, "seed1", nil)
	classicOutput(t, s, "classic1")
	for _, lang := range []string{"en", "fr"} {
		p := getPage(t, s, h, "/deploy", lang)
		if strings.Contains(p, "ZgotmplZ") {
			t.Errorf("%s: ZgotmplZ in the deploy page", lang)
		}
		// Every provider can deploy configuration disks (the JS twin of SupportsSeed).
		if !strings.Contains(p, `const DEPLOY_SEED_PROVIDERS = ["proxmox","vsphere","hyperv","nutanix","xcpng","workstation"];`) {
			t.Errorf("%s: seed provider list missing or wrong", lang)
		}
		// The seed output is a picker option flagged as a seed, the classic one is not.
		if !strings.Contains(p, `value="seed1" data-seed="1"`) || !strings.Contains(p, `value="classic1" data-seed=""`) {
			t.Errorf("%s: output options lack the data-seed flag", lang)
		}
		for _, want := range []string{"anySeed", "seedMixed", "seedUnsupported", "showBaseISO", "oldBuild(", `x-model="vsaISO"`} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: deploy page lacks %s", lang, want)
			}
		}
		if !strings.Contains(p, `"seed":true`) || !strings.Contains(p, `"seed_file":"seed1_seed.iso"`) {
			t.Errorf("%s: OUTPUTS JSON lacks the seed output", lang)
		}
	}
	// i18n keys of the new texts exist in both languages.
	for _, k := range []string{"deploy.seed_tag", "deploy.seed_note", "deploy.power_on_seed", "deploy.warn_seed_mixed", "deploy.warn_seed_unsupported",
		"deploy.warn_seed_old_iso", "deploy.err_seed_mixed", "deploy.err_wire_temp_pw", "deploy.seed_left_title", "deploy.seed_left_cleared"} {
		en, fr := translate("en", k), translate("fr", k)
		if en == k || fr == k || en == fr {
			t.Errorf("key %s missing or untranslated (en %q fr %q)", k, en, fr)
		}
	}
}

// TestSeedProvidersMatchSupportsSeed keeps the page's provider list and the
// Go predicate in agreement.
func TestSeedProvidersMatchSupportsSeed(t *testing.T) {
	var got []string
	if err := json.Unmarshal([]byte(seedProvidersJS()), &got); err != nil {
		t.Fatal(err)
	}
	set := map[string]bool{}
	for _, p := range got {
		set[p] = true
	}
	for _, p := range []hypervisor.Provider{hypervisor.ProviderProxmox, hypervisor.ProviderVSphere, hypervisor.ProviderHyperV,
		hypervisor.ProviderNutanix, hypervisor.ProviderXCPng, hypervisor.ProviderWorkstation} {
		if set[string(p)] != hypervisor.SupportsSeed(p) {
			t.Errorf("%s: page says %v, SupportsSeed says %v", p, set[string(p)], hypervisor.SupportsSeed(p))
		}
	}
}

func TestChipClassSeedSteps(t *testing.T) {
	fn := baseFuncMap["chipClass"].(func(any) string)
	for _, step := range []string{"installing", "configuring", "cleaning"} {
		if got := fn(step); got != "ad-chip-running" {
			t.Errorf("chipClass(%q) = %q", step, got)
		}
	}
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"'configuring'", "'cleaning'"} {
		if !strings.Contains(string(js), step) {
			t.Errorf("app.js chipClass lacks %s", step)
		}
	}
}

// TestDeployDetailSeedBanner: the leftover-seed banner and the remove note only
// show for a configuration-disk deployment, and the classic page is unchanged.
func TestDeployDetailSeedBanner(t *testing.T) {
	s, h := newSeedServer(t)
	mgr := deploy.NewManager(nil)
	s.deps.DeployManager = mgr

	// A failed seed deployment.
	hv := &seedStubHV{}
	spec := deploy.Spec{Label: "vsa", HV: hv, SkipIPCheck: true, Nodes: []deploy.NodeDeploy{{
		Name: "vsa-01", Role: "VSA", Disks: []int{256}, IP: "10.0.0.1", Seed: true, OutputID: "seed1",
		SeedPath: filepath.Join(t.TempDir(), "x_seed.iso"), BaseISOPath: "/data/iso/a.iso",
	}}}
	// The seed file does not exist, so the run fails at the copy and nothing was
	// ever uploaded: the page must show no leftover banner.
	d, err := mgr.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("deployment did not end")
	}
	p := getPage(t, s, h, "/deploy/"+d.ID, "en")
	if strings.Contains(p, "ZgotmplZ") {
		t.Error("ZgotmplZ in the deployment page")
	}
	if strings.Contains(p, `id="seed-left"`) {
		t.Error("banner shown although nothing is left on the hypervisor")
	}
	if !strings.Contains(p, "Removing a configuration-disk deployment") {
		t.Error("remove dialog lacks the seed note")
	}

	// The route marks leftovers as cleared; unknown ids are 404.
	req := httptest.NewRequest("POST", "/deploy/nope/seed-cleared", nil)
	req.AddCookie(sessionCookieFor(s))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown deployment: %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "/deploy/"+d.ID+"/seed-cleared", nil)
	req.AddCookie(sessionCookieFor(s))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("seed-cleared: %d", rec.Code)
	}
}

// TestDeployDetailRendersSeedLeftAndClassic executes the template directly with
// a view that has leftovers (cannot be produced through a live run without a
// hypervisor that fails deletions).
func TestDeployDetailRendersSeedLeftAndClassic(t *testing.T) {
	sets := parseTemplates()
	render := func(lang string, v deploy.View) string {
		var sb strings.Builder
		if err := sets[lang]["views/deploy_detail.html"].ExecuteTemplate(&sb, "layout.html", map[string]any{
			"Deployment": v, "Lines": []string{"x"},
		}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		return sb.String()
	}
	seedView := deploy.View{
		ID: "dep1", Kind: "vsa", State: deploy.StateDone, CreatedAt: time.Now(), Seed: true,
		Nodes: []deploy.NodeStatus{{Hostname: "vsa-01", Role: "VSA", Step: "ready", OutputID: "o", SeedRef: "local:iso/adw-x-0-seed.iso", SeedState: deploy.SeedDeleteFailed}},
	}
	for _, lang := range []string{"en", "fr"} {
		p := render(lang, seedView)
		if !strings.Contains(p, `id="seed-left"`) || !strings.Contains(p, "local:iso/adw-x-0-seed.iso") || !strings.Contains(p, `action="/deploy/dep1/seed-cleared"`) {
			t.Errorf("%s: banner missing", lang)
		}
		if !strings.Contains(p, "delete-failed") {
			t.Errorf("%s: state not shown", lang)
		}
		if strings.Contains(p, "ZgotmplZ") {
			t.Errorf("%s: ZgotmplZ", lang)
		}
	}
	// Running: pending is normal during the install, no banner yet.
	running := seedView
	running.State = deploy.StateRunning
	running.Nodes = []deploy.NodeStatus{{Hostname: "vsa-01", Step: "installing", OutputID: "o", SeedState: deploy.SeedPending}}
	if p := render("en", running); strings.Contains(p, `id="seed-left"`) {
		t.Error("banner shown while the deployment still runs")
	}
	// Reloaded after a restart: the remove dialog tells the user to delete the VM.
	if p := render("en", seedView); !strings.Contains(p, "cannot reach the hypervisor") {
		t.Error("reloaded seed deployment: manual-removal note missing")
	}
	live := seedView
	live.HasHV = true
	if p := render("en", live); strings.Contains(p, "cannot reach the hypervisor") {
		t.Error("manual-removal note shown for a deployment with a live hypervisor")
	}
	// Classic: nothing seed-related.
	classic := deploy.View{ID: "dep2", Kind: "vsa", State: deploy.StateDone, CreatedAt: time.Now(),
		Nodes: []deploy.NodeStatus{{Hostname: "vsa-01", Role: "VSA", Step: "ready"}}}
	if p := render("en", classic); strings.Contains(p, `id="seed-left"`) || strings.Contains(p, "Removing a configuration-disk") || strings.Contains(p, "cannot reach the hypervisor") {
		t.Error("classic deployment page shows seed elements")
	}
}

// seedStubHV is a SeedCapable hypervisor whose every call succeeds.
type seedStubHV struct{}

func (seedStubHV) UploadISO(context.Context, string, hypervisor.ProgressFunc) (string, error) {
	return "local:iso/x.iso", nil
}
func (seedStubHV) FindISO(context.Context, string) (string, error)            { return "", nil }
func (seedStubHV) SendKeys(context.Context, hypervisor.VMRef, []string) error { return nil }
func (seedStubHV) CreateVM(context.Context, hypervisor.VMSpec) (hypervisor.VMRef, error) {
	return hypervisor.VMRef{ID: "1"}, nil
}
func (seedStubHV) AttachISO(context.Context, hypervisor.VMRef, string) error { return nil }
func (seedStubHV) DetachISO(context.Context, hypervisor.VMRef) error         { return nil }
func (seedStubHV) SetBootFromCD(context.Context, hypervisor.VMRef) error     { return nil }
func (seedStubHV) SetBootFromDisk(context.Context, hypervisor.VMRef) error   { return nil }
func (seedStubHV) SetBootDiskThenCD(context.Context, hypervisor.VMRef) error { return nil }
func (seedStubHV) PowerOn(context.Context, hypervisor.VMRef) error           { return nil }
func (seedStubHV) PowerOff(context.Context, hypervisor.VMRef) error          { return nil }
func (seedStubHV) Destroy(context.Context, hypervisor.VMRef) error           { return nil }
func (seedStubHV) GetVMIP(context.Context, hypervisor.VMRef) (string, error) { return "", nil }
func (seedStubHV) Status(context.Context, hypervisor.VMRef) (hypervisor.PowerState, error) {
	return hypervisor.PowerOff, nil
}
func (seedStubHV) AttachISOToSlot(context.Context, hypervisor.VMRef, int, string) error { return nil }
func (seedStubHV) DetachISOFromSlot(context.Context, hypervisor.VMRef, int) error       { return nil }
func (seedStubHV) DeleteISO(context.Context, string) error                              { return nil }

// A configuration-disk build that carries a license hands the same file to the
// wiring, which installs it over REST when the appliance has not applied it yet.
func TestSeedLicensePath(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "license"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "license", "lab.lic"), []byte("<Licenses/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "license", "lab.lic")
	cases := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{"license in the seed", config.Config{LicenseVBRTune: true, LicenseFile: "lab.lic"}, want},
		{"path parts are dropped", config.Config{LicenseVBRTune: true, LicenseFile: "../license/lab.lic"}, want},
		{"license not enabled", config.Config{LicenseFile: "lab.lic"}, ""},
		{"no file name", config.Config{LicenseVBRTune: true}, ""},
		{"file gone", config.Config{LicenseVBRTune: true, LicenseFile: "gone.lic"}, ""},
	}
	for _, tc := range cases {
		if got := seedLicensePath(dir, tc.cfg); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
