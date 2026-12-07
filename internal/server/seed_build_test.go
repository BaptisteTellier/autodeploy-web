package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

func seedFormRequest(v url.Values) *http.Request {
	r := httptest.NewRequest("POST", "/jobs", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func seedForm() url.Values {
	return url.Values{
		"install_method":     {"seed"},
		"ApplianceType":      {"VSA"},
		"InstallMode":        {"reinstall"},
		"Hostname":           {"vsa-seed01"},
		"VeeamAdminPassword": {"Adm1n!Passw0rd#xyz"},
		"NtpStrict":          {"on"},
	}
}

func TestConfigFromFormSeed(t *testing.T) {
	v := seedForm()
	v.Set("UseDHCP", "on")
	// A leftover legacy field must not leak into a seed config.
	v.Set("SourceISO", "legacy.iso")
	v.Set("GrubTimeout", "99")
	c, err := configFromForm(seedFormRequest(v))
	if err != nil {
		t.Fatal(err)
	}
	if c.Method() != config.MethodSeed || c.LegacyISOPatch {
		t.Fatalf("method %v, want seed", c.Method())
	}
	if c.InstallMode != "reinstall" || c.Hostname != "vsa-seed01" || !c.UseDHCP || !bool(c.NtpStrict) {
		t.Errorf("seed fields not read: %+v", c)
	}
	if c.SourceISO != "" || c.GrubTimeout != 0 {
		t.Errorf("legacy fields touched: SourceISO %q GrubTimeout %d", c.SourceISO, c.GrubTimeout)
	}
	// SeedDefaults, not the legacy ones.
	if c.HighAvailabilityTimeout != 28800 {
		t.Errorf("HighAvailabilityTimeout %d, want the seed default 28800", c.HighAvailabilityTimeout)
	}
}

func TestConfigFromFormMissingMethodIsLegacy(t *testing.T) {
	v := url.Values{"Hostname": {"vsa01"}, "SourceISO": {"src.iso"}}
	c, err := configFromForm(seedFormRequest(v))
	if err != nil {
		t.Fatal(err)
	}
	if c.Method() != config.MethodLegacy || !bool(c.LegacyISOPatch) || c.SourceISO != "src.iso" {
		t.Fatalf("missing install_method must give legacy: %+v", c)
	}
	v.Set("install_method", "nonsense")
	c, _ = configFromForm(seedFormRequest(v))
	if c.Method() != config.MethodLegacy {
		t.Fatal("unknown install_method must give legacy")
	}
}

func TestConfigFromFormSeedStaticAdapter(t *testing.T) {
	base := seedForm()
	base.Set("StaticIP", "10.0.0.5")
	base.Set("Subnet", "255.255.255.0")
	base.Set("Gateway", "10.0.0.1")
	base.Set("MacAddress", "00:50:56:01:02:03")
	base.Set("InterfaceName", "ens192")

	mac := url.Values{}
	for k, vs := range base {
		mac[k] = vs
	}
	mac.Set("static_adapter", "mac")
	c, _ := configFromForm(seedFormRequest(mac))
	if c.MacAddress != "00:50:56:01:02:03" || c.InterfaceName != "" {
		t.Errorf("mac choice: MacAddress %q InterfaceName %q", c.MacAddress, c.InterfaceName)
	}

	missing := url.Values{}
	for k, vs := range base {
		missing[k] = vs
	}
	c, _ = configFromForm(seedFormRequest(missing))
	if c.MacAddress == "" || c.InterfaceName != "" {
		t.Errorf("missing static_adapter must mean mac: %q / %q", c.MacAddress, c.InterfaceName)
	}

	name := url.Values{}
	for k, vs := range base {
		name[k] = vs
	}
	name.Set("static_adapter", "name")
	c, _ = configFromForm(seedFormRequest(name))
	if c.InterfaceName != "ens192" || c.MacAddress != "" {
		t.Errorf("name choice: MacAddress %q InterfaceName %q", c.MacAddress, c.InterfaceName)
	}

	// DHCP: neither is kept.
	dhcp := url.Values{}
	for k, vs := range name {
		dhcp[k] = vs
	}
	dhcp.Set("UseDHCP", "on")
	c, _ = configFromForm(seedFormRequest(dhcp))
	if c.MacAddress != "" || c.InterfaceName != "" {
		t.Errorf("DHCP keeps %q / %q", c.MacAddress, c.InterfaceName)
	}
}

func TestConfigFromFormSeedUsers(t *testing.T) {
	v := seedForm()
	v.Set("UseDHCP", "on")
	v.Set("Users", `[
	 {"name":"ops","password":"Ch@ng3M3-0ps-Pw-4","role":"User","isMfaEnabled":true,"mfaSecretKey":"MFRGGZDFMZTWQ2LK"},
	 {"name":"adm2","password":"Ch@ng3M3-Us3r-Pw","role":"Host Administrator","isMfaEnabled":true,"isTempPassword":false}]`)
	c, err := configFromForm(seedFormRequest(v))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Users) != 2 {
		t.Fatalf("users: %+v", c.Users)
	}
	if c.Users[0].IsMfaEnabled != nil || c.Users[0].MfaSecretKey != "" {
		t.Errorf("MFA kept for the User role: %+v", c.Users[0])
	}
	if c.Users[1].IsMfaEnabled == nil || !*c.Users[1].IsMfaEnabled {
		t.Errorf("MFA lost for Host Administrator: %+v", c.Users[1])
	}
	if c.Users[0].IsTempPass != nil || c.Users[1].IsTempPass == nil || *c.Users[1].IsTempPass {
		t.Errorf("isTempPassword must stay nil unless present: %+v", c.Users)
	}

	v.Set("Users", `{not json`)
	if _, err := configFromForm(seedFormRequest(v)); err == nil {
		t.Error("bad Users JSON must be an error")
	}
}

func TestSeedFormBadUsersJSONIs400(t *testing.T) {
	s, h := newSeedServer(t)
	v := seedForm()
	v.Set("UseDHCP", "on")
	v.Set("Users", "{broken")
	rec := postJob(h, s, v)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", rec.Code)
	}
}

// newSeedServer is a test server whose autodeploy.ps1 passes the seed gate.
func newSeedServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	s.deps.AutodeployDir = t.TempDir()
	writeScript(t, filepath.Join(s.deps.AutodeployDir, "autodeploy.ps1"), scriptWith("2.11", nil))
	return s, h
}

func postJob(h http.Handler, s *Server, v url.Values) *httptest.ResponseRecorder {
	ck := sessionCookieFor(s)
	req := seedFormRequest(v)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// submittedConfig follows the redirect of a created job, waits for the job to
// end (the test server has no real script, so it fails fast) and returns the
// job-config.json snapshot the manager wrote.
func submittedConfig(t *testing.T, s *Server, rec *httptest.ResponseRecorder) (map[string]any, string) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status %d, body:\n%s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/jobs/")
	j, ok := s.deps.JobManager.Get(id)
	if !ok {
		t.Fatalf("job %q not found", id)
	}
	select {
	case <-j.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("job did not end")
	}
	raw, err := os.ReadFile(filepath.Join(s.deps.DataDir, "output", id, jobConfigName))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m, id
}

func TestCreateSeedJobGeneratesMAC(t *testing.T) {
	s, h := newSeedServer(t)
	v := seedForm()
	v.Set("StaticIP", "10.0.0.5")
	v.Set("Subnet", "255.255.255.0")
	v.Set("Gateway", "10.0.0.1")
	v.Set("static_adapter", "mac")
	m, _ := submittedConfig(t, s, postJob(h, s, v))

	mac, _ := m["MacAddress"].(string)
	if !strings.HasPrefix(mac, "00:50:56:") || len(mac) != 17 {
		t.Errorf("MacAddress %q was not generated", mac)
	}
	if _, has := m["InterfaceName"]; has {
		t.Error("the writer emitted both MacAddress and InterfaceName")
	}
	if m["LegacyISOPatch"] != false || m["SeedISO"] != "vsa-seed01_seed.iso" {
		t.Errorf("LegacyISOPatch %v SeedISO %v", m["LegacyISOPatch"], m["SeedISO"])
	}
	for _, k := range []string{"SourceISO", "OutputISO", "InPlace", "GrubTimeout", "Timezone", "NodeExporter", "SyslogServer"} {
		if _, has := m[k]; has {
			t.Errorf("legacy key %s in the seed job JSON", k)
		}
	}
}

func TestCreateSeedJobKeepsTypedMAC(t *testing.T) {
	s, h := newSeedServer(t)
	v := seedForm()
	v.Set("StaticIP", "10.0.0.5")
	v.Set("Subnet", "255.255.255.0")
	v.Set("Gateway", "10.0.0.1")
	v.Set("MacAddress", "AA:BB:CC:00:11:22")
	m, _ := submittedConfig(t, s, postJob(h, s, v))
	if m["MacAddress"] != "AA:BB:CC:00:11:22" {
		t.Errorf("typed MAC replaced: %v", m["MacAddress"])
	}
}

func TestCreateSeedJobInterfaceNameNoMAC(t *testing.T) {
	s, h := newSeedServer(t)
	v := seedForm()
	v.Set("StaticIP", "10.0.0.5")
	v.Set("Subnet", "255.255.255.0")
	v.Set("Gateway", "10.0.0.1")
	v.Set("static_adapter", "name")
	v.Set("InterfaceName", "enp6s18")
	m, _ := submittedConfig(t, s, postJob(h, s, v))
	if m["InterfaceName"] != "enp6s18" {
		t.Errorf("InterfaceName %v", m["InterfaceName"])
	}
	if _, has := m["MacAddress"]; has {
		t.Error("a MAC was generated with the interface-name choice")
	}
}

func TestCreateSeedJobInterfaceNameMissingIsRefused(t *testing.T) {
	s, h := newSeedServer(t)
	v := seedForm()
	v.Set("StaticIP", "10.0.0.5")
	v.Set("Subnet", "255.255.255.0")
	v.Set("Gateway", "10.0.0.1")
	v.Set("static_adapter", "name")
	rec := postJob(h, s, v)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "MacAddress") || strings.Contains(body, `name="MacAddress" value="00:50:56`) {
		t.Errorf("expected the validation error and no generated MAC")
	}
	// The re-rendered form keeps the interface-name choice.
	if !strings.Contains(body, "adapter: 'name'") {
		t.Error("re-rendered form lost the interface-name choice")
	}
}

func TestSeedBuildRefusedWhenScriptCheckFails(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	s.deps.AutodeployDir = t.TempDir()
	writeScript(t, filepath.Join(s.deps.AutodeployDir, "autodeploy.ps1"), scriptWith("2.9", nil))
	v := seedForm()
	v.Set("UseDHCP", "on")
	if rec := postJob(h, s, v); rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409", rec.Code)
	}
}

func TestNewFormMethodCard(t *testing.T) {
	s, h := newSeedServer(t)
	if def := getPage(t, s, h, "/new", ""); !strings.Contains(def, `name="install_method" value="seed"`) || strings.Contains(def, `name="SourceISO"`) {
		t.Error("D9: the default form is the configuration-disk form since S3")
	}
	legacy := getPage(t, s, h, "/new?method=legacy", "")
	if !strings.Contains(legacy, `name="install_method" value="legacy"`) || !strings.Contains(legacy, `name="SourceISO"`) {
		t.Error("?method=legacy must give the legacy form")
	}
	if strings.Contains(legacy, `name="InstallMode"`) || strings.Contains(legacy, `name="static_adapter"`) {
		t.Error("seed fields leaked into the legacy form")
	}

	for _, lang := range []string{"en", "fr"} {
		seed := getPage(t, s, h, "/new?method=seed", lang)
		if !strings.Contains(seed, `name="install_method" value="seed"`) {
			t.Fatalf("%s: seed form lacks install_method=seed", lang)
		}
		for _, want := range []string{`name="InstallMode"`, `name="NtpStrict"`, `name="static_adapter" value="mac"`,
			`name="static_adapter" value="name"`, `name="MacAddress"`, `name="InterfaceName"`, "enp6s18"} {
			if !strings.Contains(seed, want) {
				t.Errorf("%s: seed form lacks %s", lang, want)
			}
		}
		for _, bad := range []string{`name="SourceISO"`, `name="OutputISO"`, `name="CFGOnly"`, `name="NodeExporter"`, `name="SyslogServer"`, `name="VCSPUrl"`, `name="Debug"`} {
			if strings.Contains(seed, bad) {
				t.Errorf("%s: seed form shows the legacy field %s", lang, bad)
			}
		}
	}
	// No i18n key may be shown raw.
	if seed := getPage(t, s, h, "/new?method=seed", "en"); strings.Contains(seed, "form.seed_") || strings.Contains(seed, "form.method_") {
		t.Error("raw i18n key in the seed form")
	}
	// Fresh seed secrets: 16-character MFA keys, and no public value.
	seed := getPage(t, s, h, "/new?method=seed", "en")
	for _, v := range config.KnownPublicValues() {
		if v != "" && strings.Contains(seed, v) {
			t.Errorf("seed form contains the public value %q", v)
		}
	}
}

func TestSeedOutputListedAndDeployable(t *testing.T) {
	s, h := newSeedServer(t)
	dir := filepath.Join(s.deps.DataDir, "output", "job-seed-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgJSON := `{"LegacyISOPatch": false, "ApplianceType": "VSA", "Hostname": "vsa-seed01", "UseDHCP": true, "InstallMode": "none",
		"SeedISO": "vsa-seed01_seed.iso", "VeeamAdminPassword": "Adm1n!Passw0rd#xyz"}`
	for name, body := range map[string]string{jobConfigName: cfgJSON, "vsa-seed01_seed.iso": "iso"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// loadOutputMeta: seed file reported, no classic ISO.
	_, m, iso, cfgFile, seedFile, ok := loadOutputMeta(dir)
	if !ok || m != config.MethodSeed || iso != "" || cfgFile != "" || seedFile != "vsa-seed01_seed.iso" {
		t.Fatalf("loadOutputMeta: ok %v m %v iso %q cfg %q seed %q", ok, m, iso, cfgFile, seedFile)
	}
	if _, iso, _, _ := loadOutputConfig(dir); iso != "" {
		t.Errorf("loadOutputConfig handed the seed ISO to the classic path: %q", iso)
	}

	outs := s.listOutputs()
	if len(outs) != 1 || !outs[0].Seed || outs[0].SeedFile != "vsa-seed01_seed.iso" || outs[0].ISOFile != "" {
		t.Fatalf("listOutputs: %+v", outs)
	}

	// S3: a seed output resolves to a seed node. D7: only the install mode deploys.
	if _, _, err := s.resolveOutputNode("job-seed-1", "VSA", nil, ksParams{vsaISO: "VeeamSoftwareAppliance_13.2.0.193.iso"}, ""); err == nil || !strings.Contains(err.Error(), "install mode") {
		t.Fatalf("a seed output without InstallMode=install must be refused, got %v", err)
	}
	instDir := filepath.Join(s.deps.DataDir, "output", "job-seed-2")
	if err := os.MkdirAll(instDir, 0o700); err != nil {
		t.Fatal(err)
	}
	instCfg := `{"LegacyISOPatch": false, "ApplianceType": "VSA", "Hostname": "vsa-seed02", "UseDHCP": false,
		"StaticIP": "10.1.1.5", "Subnet": "255.255.255.0", "Gateway": "10.1.1.1", "MacAddress": "02:aa:bb:cc:dd:01",
		"InstallMode": "install", "SeedISO": "vsa-seed02_seed.iso", "VeeamAdminPassword": "Adm1n!Passw0rd#xyz"}`
	for name, body := range map[string]string{jobConfigName: instCfg, "vsa-seed02_seed.iso": "iso"} {
		if err := os.WriteFile(filepath.Join(instDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Base ISO is required even without remote kickstart (ks.enabled is false here).
	if _, _, err := s.resolveOutputNode("job-seed-2", "VSA", nil, ksParams{}, ""); err == nil || !strings.Contains(err.Error(), "base ISO") {
		t.Fatalf("no base ISO selected: %v", err)
	}
	n, c, err := s.resolveOutputNode("job-seed-2", "VSA", nil, ksParams{vsaISO: "../evil/VeeamSoftwareAppliance_13.2.0.193.iso"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !n.Seed || n.OutputID != "job-seed-2" || n.MAC != "02:aa:bb:cc:dd:01" || n.IfName != "" || n.IP != "10.1.1.5" || n.DHCP ||
		n.SeedPath != filepath.Join(instDir, "vsa-seed02_seed.iso") || n.ISOPath != "" || n.KSUrl != "" ||
		n.BaseISOPath != filepath.Join(s.deps.DataDir, "iso", "VeeamSoftwareAppliance_13.2.0.193.iso") {
		t.Fatalf("seed node = %+v", n)
	}
	if c.VeeamAdminPassword == "" {
		t.Error("the readiness hook needs the admin password from the returned config")
	}

	list := getPage(t, s, h, "/media/output", "en")
	if !strings.Contains(list, "Configuration disk") {
		t.Error("output list lacks the Configuration disk badge")
	}
	page := getPage(t, s, h, "/media/output/job-seed-1", "en")
	if !strings.Contains(page, "Configuration disk") || !strings.Contains(page, "clear text") {
		t.Error("output page lacks the badge or the secrets warning")
	}
	if fr := getPage(t, s, h, "/media/output/job-seed-1", "fr"); !strings.Contains(fr, "Disque de configuration") {
		t.Error("French badge missing")
	}

	// A legacy output has no badge.
	ldir := filepath.Join(s.deps.DataDir, "output", "job-legacy-1")
	_ = os.MkdirAll(ldir, 0o700)
	_ = os.WriteFile(filepath.Join(ldir, jobConfigName), []byte(`{"LegacyISOPatch": true, "ApplianceType": "VSA", "Hostname": "old"}`), 0o600)
	_ = os.WriteFile(filepath.Join(ldir, "old.iso"), []byte("iso"), 0o600)
	if lp := getPage(t, s, h, "/media/output/job-legacy-1", "en"); strings.Contains(lp, "Configuration disk") {
		t.Error("legacy output shows the seed badge")
	}
}

func TestSeedI18nKeys(t *testing.T) {
	for _, k := range []string{"form.method_title", "form.method_seed", "form.method_legacy", "form.static_adapter_mac",
		"form.static_adapter_name", "form.interface_note", "form.seed_no_monitoring", "form.ntp_strict", "out.seed_badge", "out.seed_secrets_warning"} {
		en, fr := translate("en", k), translate("fr", k)
		if en == k || fr == k || en == fr {
			t.Errorf("key %s missing or untranslated (en %q fr %q)", k, en, fr)
		}
	}
	for _, bad := range []string{"Instant Archive", "High-Redundancy", "Packer/CloudInit"} {
		for _, lang := range []string{"en", "fr"} {
			for k, v := range translations[lang] {
				if strings.Contains(v, bad) {
					t.Errorf("%s %s still says %q", lang, k, bad)
				}
			}
		}
	}
}
