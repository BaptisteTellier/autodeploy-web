package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

// automationOf returns the autodeploy-api user of a submitted job JSON.
func automationOf(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	users, _ := m["Users"].([]any)
	for _, u := range users {
		um := u.(map[string]any)
		if um["name"] == config.AutomationUserName {
			return um
		}
	}
	return nil
}

func automationKeyOf(t *testing.T, u map[string]any) map[string]any {
	t.Helper()
	keys, _ := u["apiKeys"].([]any)
	if len(keys) != 1 {
		t.Fatalf("apiKeys: %v", u["apiKeys"])
	}
	return keys[0].(map[string]any)
}

func hmcSeedForm() url.Values {
	v := seedForm()
	v.Set("UseDHCP", "on")
	v.Set("hmc_manage", "on")
	v.Set("hmc_power", "on")
	v.Set("hmc_key_days", "60")
	// A hand-written user with the reserved name is replaced, others kept.
	v.Set("Users", `[{"name":"autodeploy-api","password":"Hand!Written-Pw-1x","role":"User"},
	                 {"name":"ops","password":"Ch@ng3M3-0ps-Pw-9x","role":"User","isTempPassword":false}]`)
	return v
}

func TestBuildFormAddsAutomationUser(t *testing.T) {
	s, h := newSeedServer(t)
	m, _ := submittedConfig(t, s, postJob(h, s, hmcSeedForm()))
	u := automationOf(t, m)
	if u == nil {
		t.Fatalf("no automation user: %v", m["Users"])
	}
	if u["role"] != config.RoleHostAdmin || u["password"] == "Hand!Written-Pw-1x" || u["password"] == "" {
		t.Fatalf("automation user not rebuilt: %v", u)
	}
	if u["isMfaEnabled"] != false || u["isTempPassword"] != false {
		t.Errorf("MFA/temp flags: %v", u)
	}
	k := automationKeyOf(t, u)
	if !config.AutomationKeyRe.MatchString(k["value"].(string)) || k["validForDays"] != float64(60) {
		t.Errorf("key: %v", k)
	}
	if !strings.Contains(strings.Join(anyStrings(k["scopes"]), ","), "power") {
		t.Errorf("power scope missing: %v", k["scopes"])
	}
	if len(m["Users"].([]any)) != 2 {
		t.Errorf("other users lost: %v", m["Users"])
	}
}

func anyStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestTwoBuildsGetTwoKeys(t *testing.T) {
	s, h := newSeedServer(t)
	m1, _ := submittedConfig(t, s, postJob(h, s, hmcSeedForm()))
	m2, _ := submittedConfig(t, s, postJob(h, s, hmcSeedForm()))
	k1 := automationKeyOf(t, automationOf(t, m1))["value"]
	k2 := automationKeyOf(t, automationOf(t, m2))["value"]
	if k1 == k2 {
		t.Fatal("two builds share one key")
	}
}

func TestBuildFormOptionOffRemovesReservedUser(t *testing.T) {
	s, h := newSeedServer(t)
	v := hmcSeedForm()
	v.Del("hmc_manage")
	m, _ := submittedConfig(t, s, postJob(h, s, v))
	if automationOf(t, m) != nil {
		t.Fatal("reserved user kept with the option off")
	}
}

func TestWizardPathFillsAutomationUser(t *testing.T) {
	s, h := newSeedServer(t)
	cfg := map[string]any{
		"LegacyISOPatch": false, "ApplianceType": "VIA", "InstallMode": "install", "Hostname": "via-wiz01",
		"UseDHCP": true, "VeeamAdminPassword": "Adm1n!Passw0rd#xyz", "VeeamSoIsEnabled": "false", "NtpStrict": true,
		"Users": []any{map[string]any{
			"name": "autodeploy-api", "password": "", "role": "Host Administrator",
			"isTempPassword": false, "isMfaEnabled": false,
			"apiKeys": []any{map[string]any{"value": "", "name": "autodeploy-web", "scopes": []string{"time", "monitoring"}, "validForDays": 30}},
		}},
	}
	raw, _ := json.Marshal(cfg)
	body := url.Values{"from": {"wizard"}, "config_json": {string(raw)}}
	req := httptest.NewRequest("POST", "/jobs", strings.NewReader(body.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(sessionCookieFor(s))
	rec := doReqRaw(h, req)
	m, _ := submittedConfig(t, s, rec)
	u := automationOf(t, m)
	if u == nil || u["password"] == "" {
		t.Fatalf("automation user not filled: %v", m["Users"])
	}
	k := automationKeyOf(t, u)
	if !config.AutomationKeyRe.MatchString(k["value"].(string)) || !strings.Contains(k["description"].(string), "via-wiz01") {
		t.Errorf("key: %v", k)
	}
	if _, has := u["vbrRoles"]; has {
		t.Error("automation user got VBR roles")
	}
}

func TestImportNeverShowsAutomationSecrets(t *testing.T) {
	s, h := newSeedServer(t)
	m, id := submittedConfig(t, s, postJob(h, s, hmcSeedForm()))
	u := automationOf(t, m)
	key := automationKeyOf(t, u)["value"].(string)
	pw := u["password"].(string)
	for _, path := range []string{"/new?import=" + id, "/wizard?method=seed"} {
		p := getPage(t, s, h, path, "en")
		if strings.Contains(p, key) || strings.Contains(p, pw) {
			t.Errorf("%s: page holds the automation key or password", path)
		}
	}
	p := getPage(t, s, h, "/new?import="+id, "en")
	if !strings.Contains(p, `name="hmc_manage"`) || !strings.Contains(p, `data-hmc-on="1"`) {
		t.Error("imported build does not tick the host management option")
	}
	// The users editor's JSON (data-users) never lists the automation user.
	if i := strings.Index(p, `data-users="`); i < 0 {
		t.Error("users editor missing")
	} else if attr, _, _ := strings.Cut(p[i+len(`data-users="`):], `"`); strings.Contains(attr, "autodeploy-api") {
		t.Errorf("automation user shown in the users editor: %s", attr)
	}
}

func TestSavedTemplateHasNoAutomationSecrets(t *testing.T) {
	s, h := newSeedServer(t)
	v := hmcSeedForm()
	v.Set("preset_name", "hmc-tpl")
	req := httptest.NewRequest("POST", "/configs", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(sessionCookieFor(s))
	rec := doReqRaw(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body.String())
	}
	c, err := s.deps.Store.Load("hmc-tpl")
	if err != nil {
		t.Fatal(err)
	}
	a := config.AutomationOf(c)
	if !a.On || !a.HasScope("power") || a.ValidDays != 60 {
		t.Fatalf("intent not saved: %+v", a)
	}
	if _, ok := config.AutomationKey(c); ok {
		t.Fatal("template holds a key")
	}
	// Loading the template into the form shows the option, not secrets.
	p := getPage(t, s, h, "/new?preset=hmc-tpl", "en")
	if !strings.Contains(p, `data-hmc-on="1"`) || !strings.Contains(p, `value="60"`) {
		t.Error("template option not restored in the form")
	}
}

func TestHMCBuildI18nKeys(t *testing.T) {
	for _, lang := range []string{"en", "fr"} {
		for k := range hmcEN {
			if translate(lang, k) == k {
				t.Errorf("%s: missing %s", lang, k)
			}
		}
	}
}
