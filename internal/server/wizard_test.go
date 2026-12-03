package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

// hasName reports whether the page has a form control with this name.
func hasName(page, name string) bool {
	return strings.Contains(page, `name="`+name+`"`)
}

// rawKey matches an untranslated users-editor key (ue.name, ue.api_keys...).
var rawKey = regexp.MustCompile(`(^|[^A-Za-z])ue\.[a-z_]+`)

func TestWizardSeedPage(t *testing.T) {
	s, h := newSeedServer(t)
	for _, lang := range []string{"en", "fr"} {
		p := getPage(t, s, h, "/wizard?method=seed", lang)
		if !strings.Contains(p, `name="install_method" value="seed"`) {
			t.Fatalf("%s: seed wizard lacks install_method=seed", lang)
		}
		for _, want := range []string{"InstallMode", "ApplianceType", "Hostname", "DomainAddress", "DomainOneTimePassword",
			"DomainKerberosTicketBase64", "DomainComputerOU", "domain_cred", "UseDHCP", "static_adapter", "MacAddress",
			"InterfaceName", "VeeamAdminPassword", "VeeamAdminIsTempPassword", "VeeamSoIsTempPassword", "NtpServer",
			"NtpStrict", "Users", "LicenseFile"} {
			if !hasName(p, want) {
				t.Errorf("%s: seed wizard lacks the field %s", lang, want)
			}
		}
		for _, bad := range []string{"SourceISO", "OutputISO", "KeyboardLayout", "Timezone", "HostsEntries", "GrubTimeout", "CFGOnly",
			"NodeExporter", "SyslogServer", "VCSPUrl", "Debug"} {
			if hasName(p, bad) {
				t.Errorf("%s: seed wizard shows the legacy field %s", lang, bad)
			}
		}
		if !strings.Contains(p, "enp6s18") || !strings.Contains(p, `x-data="usersEditor()"`) {
			t.Errorf("%s: seed wizard lacks the interface-name table or the users editor", lang)
		}
		for _, raw := range []string{"ZgotmplZ", "wiz.step0", "wiz.seed.", "form.domain_", "form.temp_password", "wiz.steplabel"} {
			if strings.Contains(p, raw) {
				t.Errorf("%s: seed wizard shows %q", lang, raw)
			}
		}
		if rawKey.MatchString(p) {
			t.Errorf("%s: seed wizard shows a raw users-editor key %q", lang, rawKey.FindString(p))
		}
		// Fresh seed secrets: 16-character MFA keys.
		m := regexp.MustCompile(`name="VeeamAdminMfaSecretKey"[^>]*value="([^"]*)"`).FindStringSubmatch(p)
		if m == nil || len(m[1]) != 16 {
			t.Errorf("%s: admin MFA key %q is not 16 characters", lang, m)
		}
		for _, v := range config.KnownPublicValues() {
			if v != "" && strings.Contains(p, v) {
				t.Errorf("%s: seed wizard contains the public value %q", lang, v)
			}
		}
	}
}

func TestWizardLegacyPageUnchanged(t *testing.T) {
	s, h := newSeedServer(t)
	// The default is the configuration disk since S3 (D9): the customised-ISO
	// wizard is reached with ?method=legacy.
	for _, url := range []string{"/wizard?method=legacy"} {
		for _, lang := range []string{"en", "fr"} {
			p := getPage(t, s, h, url, lang)
			if !strings.Contains(p, `name="install_method" value="legacy"`) {
				t.Errorf("%s %s: lacks install_method=legacy", url, lang)
			}
			for _, want := range []string{"SourceISO", "KeyboardLayout", "Timezone", "Hostname", "HostsEntries", "GrubTimeout",
				"CFGOnly", "NodeExporter", "SyslogServer", "VCSPUrl", "OutputISO"} {
				if !hasName(p, want) {
					t.Errorf("%s %s: legacy wizard lacks %s", url, lang, want)
				}
			}
			for _, bad := range []string{"InstallMode", "static_adapter", "MacAddress", "InterfaceName", "DomainAddress",
				"NtpStrict", "VeeamAdminIsTempPassword", "VeeamSoIsTempPassword", "Users"} {
				if hasName(p, bad) {
					t.Errorf("%s %s: seed field %s leaked into the legacy wizard", url, lang, bad)
				}
			}
			if strings.Contains(p, "usersEditor") || strings.Contains(p, "ZgotmplZ") {
				t.Errorf("%s %s: seed editor or ZgotmplZ in the legacy wizard", url, lang)
			}
			// Both method cards are on step 0.
			if !strings.Contains(p, `href="/wizard?method=seed"`) || !strings.Contains(p, `href="/wizard?method=legacy"`) {
				t.Errorf("%s %s: step 0 lacks a method card", url, lang)
			}
		}
	}
}

func TestWizardMethodFollowsDefault(t *testing.T) {
	if config.DefaultMethod != config.MethodSeed {
		t.Fatal("D9: stage S3 flips the default to the configuration disk")
	}
	s, h := newSeedServer(t)
	p := getPage(t, s, h, "/wizard?method=nonsense", "en")
	if !strings.Contains(p, `name="install_method" value="seed"`) {
		t.Error("unknown method must fall back to the default (seed)")
	}
	// ?method=legacy still selects the customised ISO.
	if l := getPage(t, s, h, "/wizard?method=legacy", "en"); !strings.Contains(l, `name="install_method" value="legacy"`) {
		t.Error("?method=legacy must override the default")
	}
}

func TestPartialsAreNotPages(t *testing.T) {
	sets := parseTemplates()
	for _, lang := range supportedLangs {
		for _, name := range []string{"views/users_editor.html", "views/interface_names.html"} {
			if sets[lang][name] != nil {
				t.Errorf("%s: %s is registered as a page", lang, name)
			}
		}
		for _, page := range []string{"views/wizard.html", "views/form.html"} {
			tmpl := sets[lang][page]
			if tmpl == nil {
				t.Fatalf("%s: %s missing", lang, page)
			}
			for _, def := range []string{"users_editor", "interface_names"} {
				if tmpl.Lookup(def) == nil {
					t.Errorf("%s: %s does not resolve the partial %s", lang, page, def)
				}
			}
		}
	}
}

// Both pages execute in both methods and languages with the seed partials
// (html/template checks the escaping at execute time, so rendering is the test).
func TestSeedPagesExecute(t *testing.T) {
	s, h := newSeedServer(t)
	for _, path := range []string{"/wizard", "/wizard?method=seed", "/new", "/new?method=seed"} {
		for _, lang := range []string{"en", "fr"} {
			p := getPage(t, s, h, path, lang)
			if strings.Contains(p, "ZgotmplZ") {
				t.Errorf("%s %s: ZgotmplZ in the page", path, lang)
			}
		}
	}
}

func TestSeedFormShowsUsersEditorAndDomain(t *testing.T) {
	s, h := newSeedServer(t)
	for _, lang := range []string{"en", "fr"} {
		p := getPage(t, s, h, "/new?method=seed", lang)
		for _, want := range []string{"Users", "DomainAddress", "DomainOneTimePassword", "DomainKerberosTicketBase64", "DomainComputerOU",
			"domain_cred", "VeeamAdminIsTempPassword", "VeeamSoIsTempPassword", "NtpStrict"} {
			if !hasName(p, want) {
				t.Errorf("%s: seed form lacks %s", lang, want)
			}
		}
		if !strings.Contains(p, `x-data="usersEditor()"`) {
			t.Errorf("%s: seed form lacks the users editor", lang)
		}
	}
	legacy := getPage(t, s, h, "/new?method=legacy", "en")
	for _, bad := range []string{"Users", "DomainAddress", "VeeamAdminIsTempPassword", "domain_cred"} {
		if hasName(legacy, bad) {
			t.Errorf("legacy form shows %s", bad)
		}
	}
}

// A preset with users reloads them into the editor through data-users.
func TestSeedFormPrefillsUsers(t *testing.T) {
	s, h := newSeedServer(t)
	raw, err := os.ReadFile("../config/testdata/seed-vsa-static.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.DecodeDetected(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.deps.Store.Save("seedusers", cfg); err != nil {
		t.Fatal(err)
	}
	p := getPage(t, s, h, "/new?preset=seedusers", "en")
	if !strings.Contains(p, "monitoringadmin") || !strings.Contains(p, "backupops") {
		t.Error("users of the preset are not in the editor data")
	}
}

// --- decode ---------------------------------------------------------------

func TestSeedFormNewFieldsRoundTrip(t *testing.T) {
	v := seedForm()
	v.Set("UseDHCP", "on")
	v.Set("VeeamAdminIsTempPassword", "on")
	v.Set("VeeamSoIsTempPassword", "on")
	v.Set("DomainAddress", "corp.example.com")
	v.Set("DomainOneTimePassword", "otp-secret")
	v.Set("DomainKerberosTicketBase64", "a2VyYmVyb3M=")
	v.Set("DomainComputerOU", "OU=Servers,DC=corp,DC=example,DC=com")
	c, err := configFromForm(seedFormRequest(v))
	if err != nil {
		t.Fatal(err)
	}
	if !bool(c.NtpStrict) || !bool(c.VeeamAdminIsTempPassword) || !bool(c.VeeamSoIsTempPassword) {
		t.Errorf("flags lost: %+v", c)
	}
	// Both credentials pass through as typed: the script checks "exactly one".
	if c.DomainAddress != "corp.example.com" || c.DomainOneTimePassword != "otp-secret" ||
		c.DomainKerberosTicketBase64 != "a2VyYmVyb3M=" || c.DomainComputerOU == "" {
		t.Errorf("domain fields not read: %+v", c)
	}

	// Unticked boxes are off, and a VIA never carries a domain.
	v.Del("NtpStrict")
	v.Del("VeeamAdminIsTempPassword")
	v.Del("VeeamSoIsTempPassword")
	v.Set("ApplianceType", "VIA")
	c, _ = configFromForm(seedFormRequest(v))
	if bool(c.NtpStrict) || bool(c.VeeamAdminIsTempPassword) || bool(c.VeeamSoIsTempPassword) {
		t.Errorf("unticked boxes still on: %+v", c)
	}
	if c.DomainAddress != "" || c.DomainOneTimePassword != "" {
		t.Errorf("a VIA kept the domain: %+v", c)
	}
}

func TestSeedUsersRulesRefused(t *testing.T) {
	base := func() config.Config {
		c := config.SeedDefaults()
		c.Hostname, c.VeeamAdminPassword = "vsa01", "Adm1n!Passw0rd#xyz"
		return c
	}
	// A User with API keys.
	c := base()
	c.Users = []config.SeedUser{{Name: "u", Password: "p", Role: config.RoleUser, APIKeys: []config.APIKey{{Value: "vhmk_x", Name: "k"}}}}
	if errs := config.ValidateSeed(c); len(errs) == 0 || !strings.Contains(errs.Error(), "apiKeys") {
		t.Errorf("User with apiKeys accepted: %v", errs)
	}
	// A Service Account on a VIA.
	c = base()
	c.ApplianceType = "VIA"
	c.Users = []config.SeedUser{{Name: "sa", Password: "p", Role: config.RoleServiceAccount}}
	if errs := config.ValidateSeed(c); len(errs) == 0 || !strings.Contains(errs.Error(), "Service Account") {
		t.Errorf("Service Account on a VIA accepted: %v", errs)
	}
}

// editorUsersJSON is what the users editor writes for the scenario of the
// browser walkthrough: a Host Administrator with an API key and MFA, and a
// Service Account.
const editorUsersJSON = `[
 {"name":"monitoringadmin","password":"Ch@ng3M3-Us3r-Pw","role":"Host Administrator","description":"Monitoring","isTempPassword":false,
  "isMfaEnabled":true,"mfaSecretKey":"MFRGGZDFMZTWQ2LK","vbrRoles":["Backup Administrator"],
  "apiKeys":[{"value":"vhmk_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","name":"monitoring-key","scopes":["monitoring","events"],"validForDays":90}]},
 {"name":"svc-backup","password":"Ch@ng3M3-Svc-Pw-9","role":"Service Account","isTempPassword":false}]`

func TestSeedUsersJobJSONShape(t *testing.T) {
	s, h := newSeedServer(t)
	v := seedForm()
	v.Set("UseDHCP", "on")
	v.Set("Users", editorUsersJSON)
	m, _ := submittedConfig(t, s, postJob(h, s, v))

	users, _ := m["Users"].([]any)
	if len(users) != 2 {
		t.Fatalf("Users: %v", m["Users"])
	}
	admin := users[0].(map[string]any)
	if admin["isMfaEnabled"] != true || admin["isTempPassword"] != false || admin["mfaSecretKey"] != "MFRGGZDFMZTWQ2LK" {
		t.Errorf("admin booleans: %v", admin)
	}
	keys, _ := admin["apiKeys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("apiKeys: %v", admin["apiKeys"])
	}
	key := keys[0].(map[string]any)
	if key["validForDays"] != float64(90) || len(key["scopes"].([]any)) != 2 {
		t.Errorf("api key: %v", key)
	}
	svc := users[1].(map[string]any)
	if svc["isTempPassword"] != false {
		t.Errorf("service account isTempPassword: %v", svc)
	}
	for _, bad := range []string{"isMfaEnabled", "mfaSecretKey", "apiKeys", "isPasswordCrypted"} {
		if _, has := svc[bad]; has {
			t.Errorf("service account carries %s", bad)
		}
	}
	for _, u := range users {
		if _, has := u.(map[string]any)["isPasswordCrypted"]; has {
			t.Error("isPasswordCrypted written")
		}
	}
	// A user without the explicit flag keeps it absent.
	v.Set("Users", `[{"name":"ops","password":"Ch@ng3M3-0ps-Pw-4","role":"User"}]`)
	m, _ = submittedConfig(t, s, postJob(h, s, v))
	u0 := m["Users"].([]any)[0].(map[string]any)
	if _, has := u0["isTempPassword"]; has {
		t.Errorf("isTempPassword written for a user that did not set it: %v", u0)
	}
}

// The wizard saves a preset as JSON: it goes through DecodeDetected, then the
// preset loads into the expert form and builds.
func TestWizardSeedPresetJSON(t *testing.T) {
	s, h := newSeedServer(t)
	body := map[string]any{
		"name": "wizseed",
		"config": map[string]any{
			"LegacyISOPatch": false, "ApplianceType": "VSA", "InstallMode": "install", "Hostname": "vsa-wiz01",
			"UseDHCP": true, "MacAddress": "", "InterfaceName": "",
			"VeeamAdminPassword": "Adm1n!Passw0rd#xyz", "VeeamAdminIsMfaEnabled": "false", "VeeamAdminIsTempPassword": true,
			"VeeamSoIsEnabled": "false", "NtpStrict": true, "Users": json.RawMessage(editorUsersJSON),
		},
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/configs", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(sessionCookieFor(s))
	rec := doReqRaw(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save preset: %d %s", rec.Code, rec.Body.String())
	}
	c, err := s.deps.Store.Load("wizseed")
	if err != nil {
		t.Fatal(err)
	}
	if c.Method() != config.MethodSeed || len(c.Users) != 2 || !bool(c.VeeamAdminIsTempPassword) {
		t.Fatalf("preset: %+v", c)
	}
	p := getPage(t, s, h, "/new?preset=wizseed", "en")
	if !strings.Contains(p, `name="install_method" value="seed"`) || !strings.Contains(p, "monitoringadmin") {
		t.Error("the expert form does not show the wizard preset as a seed with its users")
	}
}

// --- sample round trip ----------------------------------------------------

func TestSeedSampleRoundTripThroughForm(t *testing.T) {
	raw, err := os.ReadFile("../config/testdata/seed-vsa-static.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample map[string]any
	if err := json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	want, err := config.DecodeDetected(raw)
	if err != nil {
		t.Fatal(err)
	}

	// Build the form post the page would send.
	v := url.Values{"install_method": {"seed"}, "static_adapter": {"mac"}}
	for k, val := range sample {
		switch x := val.(type) {
		case string:
			v.Set(k, x)
		case bool:
			if x {
				v.Set(k, "on")
			}
		case float64:
			v.Set(k, strings.TrimSuffix(strings.TrimSuffix(jsonNum(x), ".0"), ".00"))
		case []any:
			if k == "Users" {
				b, _ := json.Marshal(x)
				v.Set(k, string(b))
				continue
			}
			var parts []string
			for _, e := range x {
				parts = append(parts, e.(string))
			}
			v.Set(k, strings.Join(parts, "\n"))
		}
	}
	got, err := configFromForm(seedFormRequest(v))
	if err != nil {
		t.Fatal(err)
	}
	if errs := config.ValidateSeed(got); len(errs) > 0 {
		t.Fatalf("ValidateSeed: %v", errs)
	}
	if !reflect.DeepEqual(got.Users, want.Users) {
		t.Errorf("Users differ:\n got %+v\nwant %+v", got.Users, want.Users)
	}
	out, err := config.MarshalForScript(got)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	wantUsers, _ := sample["Users"].([]any)
	gotUsers, _ := m["Users"].([]any)
	if !reflect.DeepEqual(gotUsers, wantUsers) {
		t.Errorf("MarshalForScript Users differ:\n got %v\nwant %v", gotUsers, wantUsers)
	}
}

func jsonNum(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}

// --- S5.9 ---------------------------------------------------------------

// TestSeedFieldsHaveFormKeys: every seed field of the S5 table has a form name
// that decodes, and that the expert form and the wizard render.
func TestSeedFieldsHaveFormKeys(t *testing.T) {
	s, h := newSeedServer(t)
	form := getPage(t, s, h, "/new?method=seed", "en")
	wiz := getPage(t, s, h, "/wizard?method=seed", "en")

	// decode: a form value per field must reach the Config.
	v := seedForm()
	v.Set("UseDHCP", "")
	v.Set("StaticIP", "10.0.0.5")
	v.Set("Subnet", "255.255.255.0")
	v.Set("Gateway", "10.0.0.1")
	v.Set("static_adapter", "name")
	v.Set("InterfaceName", "ens192")
	v.Set("VeeamAdminIsTempPassword", "on")
	v.Set("VeeamSoIsTempPassword", "on")
	v.Set("DomainAddress", "corp.example.com")
	v.Set("DomainOneTimePassword", "x")
	v.Set("DomainKerberosTicketBase64", "eQ==")
	v.Set("DomainComputerOU", "OU=a")
	v.Set("Users", `[{"name":"a","password":"b","role":"User"}]`)
	c, err := configFromForm(seedFormRequest(v))
	if err != nil {
		t.Fatal(err)
	}
	decoded := map[string]bool{
		"NtpStrict":                  bool(c.NtpStrict),
		"VeeamAdminIsTempPassword":   bool(c.VeeamAdminIsTempPassword),
		"VeeamSoIsTempPassword":      bool(c.VeeamSoIsTempPassword),
		"DomainAddress":              c.DomainAddress != "",
		"DomainOneTimePassword":      c.DomainOneTimePassword != "",
		"DomainKerberosTicketBase64": c.DomainKerberosTicketBase64 != "",
		"DomainComputerOU":           c.DomainComputerOU != "",
		"Users":                      len(c.Users) == 1,
		"InstallMode":                c.InstallMode == "reinstall",
		"InterfaceName":              c.InterfaceName == "ens192",
	}
	for name, ok := range decoded {
		if !ok {
			t.Errorf("form field %s does not decode", name)
		}
		if !hasName(form, name) {
			t.Errorf("form.html does not render %s", name)
		}
		if !hasName(wiz, name) {
			t.Errorf("wizard.html does not render %s", name)
		}
	}
	// MacAddress decodes with static_adapter=mac; static_adapter itself is a form name.
	v.Set("static_adapter", "mac")
	v.Set("MacAddress", "00:50:56:01:02:03")
	if c, _ = configFromForm(seedFormRequest(v)); c.MacAddress == "" {
		t.Error("MacAddress does not decode")
	}
	for _, name := range []string{"MacAddress", "static_adapter"} {
		if !hasName(form, name) || !hasName(wiz, name) {
			t.Errorf("%s missing from a page", name)
		}
	}
}

func TestSeedWizardI18nKeys(t *testing.T) {
	var keys []string
	for k := range seedWizardEN {
		keys = append(keys, k)
	}
	if len(seedWizardEN) != len(seedWizardFR) {
		t.Errorf("EN has %d keys, FR has %d", len(seedWizardEN), len(seedWizardFR))
	}
	for _, k := range keys {
		if _, ok := seedWizardFR[k]; !ok {
			t.Errorf("key %s has no FR text", k)
		}
		if k == "form.generate" {
			continue // an older key owns this one
		}
		en, fr := translate("en", k), translate("fr", k)
		if en == k || fr == k {
			t.Errorf("key %s is not translated (en %q fr %q)", k, en, fr)
		}
		if en == fr && k != "wiz.steplabel.seed.1" && k != "wiz.steplabel.seed.5" {
			t.Errorf("key %s has the same text in EN and FR: %q", k, en)
		}
	}
	// The six seed step labels.
	for i := 1; i <= 6; i++ {
		if _, ok := seedWizardEN["wiz.steplabel.seed."+string(rune('0'+i))]; !ok {
			t.Errorf("seed step label %d missing", i)
		}
	}
}
