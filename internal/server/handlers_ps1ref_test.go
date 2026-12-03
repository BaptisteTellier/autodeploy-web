package server

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

func TestPS1RawURL(t *testing.T) {
	cases := []struct {
		name    string
		content *string
		wantRef string
	}{
		{"main with newline", ptr("main\n"), "main"},
		{"tag with newline", ptr("v2.10\n"), "v2.10"},
		{"missing file", nil, "main"},
		{"path traversal", ptr("../x"), "main"},
		{"spaces", ptr("a b"), "main"},
		{"empty", ptr("\n"), "main"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		if c.content != nil {
			if err := os.WriteFile(filepath.Join(dir, ".pinned-version"), []byte(*c.content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		u, ref := ps1RawURL(dir)
		if ref != c.wantRef {
			t.Errorf("%s: ref %q, want %q", c.name, ref, c.wantRef)
		}
		want := "https://raw.githubusercontent.com/BaptisteTellier/autodeploy/" + c.wantRef + "/autodeploy.ps1"
		if u != want {
			t.Errorf("%s: url %q, want %q", c.name, u, want)
		}
	}
}

func ptr(s string) *string { return &s }

// TestSaveConfigJSONKeepsLegacy: a preset posted as JSON without LegacyISOPatch
// (SourceISO present, as every legacy config has it) is decoded onto Defaults()
// and stored as legacy.
func TestSaveConfigJSONKeepsLegacy(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	ck := sessionCookieFor(s)
	body := `{"name":"p1","config":{"SourceISO":"a.iso","Hostname":"h1"}}`
	req, _ := http.NewRequest("POST", "/configs", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(ck)
	rec := doReqRaw(h, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	c, err := s.deps.Store.Load("p1")
	if err != nil {
		t.Fatal(err)
	}
	if !c.LegacyISOPatch || c.Hostname != "h1" {
		t.Fatalf("got LegacyISOPatch=%v Hostname=%q", c.LegacyISOPatch, c.Hostname)
	}
	raw, err := os.ReadFile(filepath.Join(s.deps.DataDir, "configs", "p1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"LegacyISOPatch": true`) {
		t.Fatalf("stored preset lacks LegacyISOPatch true:\n%s", raw)
	}
}

// TestFormDecodeIsLegacy: the expert form decoder yields a legacy config.
func TestFormDecodeIsLegacy(t *testing.T) {
	r, _ := http.NewRequest("POST", "/jobs", strings.NewReader(url.Values{"Hostname": {"h"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c, err := configFromForm(r)
	if err != nil {
		t.Fatal(err)
	}
	if !c.LegacyISOPatch {
		t.Fatal("configFromForm must produce LegacyISOPatch=true")
	}
}

// TestSaveConfigJSONSeedPreset: a posted config with neither SourceISO nor
// OutputISO is a seed config. It is decoded onto SeedDefaults(), so the preset
// keeps DHCP on and holds no legacy sample value.
func TestSaveConfigJSONSeedPreset(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"seedp","config":{"Hostname":"h1","NtpStrict":false}}`
	req, _ := http.NewRequest("POST", "/configs", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(sessionCookieFor(s))
	if rec := doReqRaw(h, req); rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	c, err := s.deps.Store.Load("seedp")
	if err != nil {
		t.Fatal(err)
	}
	if c.Method() != config.MethodSeed || !c.UseDHCP || c.StaticIP != "" || bool(c.NtpStrict) || c.Hostname != "h1" {
		t.Fatalf("seed preset stored wrongly: %+v", c)
	}
}
