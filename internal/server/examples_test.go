package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

// TestExamples: every shipped example decodes, carries no secret, and passes
// validation once its required fields are filled with generated test values.
func TestExamples(t *testing.T) {
	list, err := loadExamples()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 {
		t.Fatalf("want 4 examples, got %d", len(list))
	}
	for _, e := range list {
		c := e.Config
		if c.Method() != config.MethodSeed {
			t.Errorf("%s: not a configuration-disk example", e.Name)
		}
		if e.ScriptVersion == "" || len(e.RequiredFields) == 0 {
			t.Errorf("%s: _example metadata missing", e.Name)
		}
		for name, v := range map[string]string{"VeeamAdminPassword": c.VeeamAdminPassword, "VeeamSoPassword": c.VeeamSoPassword,
			"VeeamAdminMfaSecretKey": c.VeeamAdminMfaSecretKey, "VeeamSoMfaSecretKey": c.VeeamSoMfaSecretKey,
			"VeeamSoRecoveryToken": c.VeeamSoRecoveryToken, "DomainOneTimePassword": c.DomainOneTimePassword} {
			if v != "" {
				t.Errorf("%s: %s is set in a shipped example", e.Name, name)
			}
		}
		if len(c.Users) != 0 {
			t.Errorf("%s: example ships users", e.Name)
		}
		f, ok := exampleForForm(e.Name)
		if !ok {
			t.Fatalf("%s: not found by name", e.Name)
		}
		for _, k := range f.RequiredFields {
			if k == "MacAddress" {
				f.Config.MacAddress = "00:50:56:aa:bb:cc"
			}
		}
		if errs := config.Validate(f.Config); len(errs) > 0 {
			t.Errorf("%s: invalid after filling the required fields: %v", e.Name, errs)
		}
	}
	if _, ok := exampleByName("example-nope"); ok {
		t.Error("unknown example found")
	}
}

// TestExampleRoutes: examples load in the form and the wizard with their
// required fields outlined, are listed on the Templates page without a delete
// button, and cannot be overwritten or deleted.
func TestExampleRoutes(t *testing.T) {
	s, h := newSeedServer(t)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(sessionCookieFor(s))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, path := range []string{"/new?preset=example-seed-via", "/wizard?preset=example-seed-via"} {
		p := getPage(t, s, h, path, "en")
		if !strings.Contains(p, `value="via01"`) || !strings.Contains(p, "ADW_EXAMPLE_REQUIRED") || !strings.Contains(p, `id="example-banner"`) {
			t.Errorf("%s: example not loaded", path)
		}
	}
	if p := getPage(t, s, h, "/wizard?preset=example-seed-via", "en"); !strings.Contains(p, `ApplianceType: &#34;VIA&#34;`) {
		t.Error("wizard does not start on the example's appliance type")
	}
	if w := do("GET", "/configs/example-seed-vsa-dhcp", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"vsa01"`) {
		t.Errorf("load example: %d %s", w.Code, w.Body)
	}
	if w := do("DELETE", "/configs/example-seed-via", ""); w.Code != http.StatusForbidden {
		t.Errorf("delete example: %d", w.Code)
	}
	if w := do("POST", "/configs", `{"name":"example-seed-via","config":{"LegacyISOPatch":false}}`); w.Code != http.StatusForbidden {
		t.Errorf("overwrite example: %d", w.Code)
	}
	p := getPage(t, s, h, "/library/templates", "en")
	if strings.Count(p, "example-seed-") < 4 || strings.Contains(p, "deleteTemplate('', 'example-") {
		t.Error("examples missing from the Templates page or deletable")
	}
}
