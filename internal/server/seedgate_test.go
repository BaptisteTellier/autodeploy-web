package server

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		v, min string
		want   bool
	}{
		{"2.9", "2.10", false},
		{"2.10", "2.10", true},
		{"2.10.1", "2.10", true},
		{"2.11", "2.10", true},
		{"3.0", "2.10", true},
		{"2", "2.10", false},
		{"", "2.10", false},
		{"abc", "2.10", false},
		{"2.x", "2.10", false},
		{" 2.10 ", "2.10", true},
	}
	for _, c := range cases {
		if got := versionAtLeast(c.v, c.min); got != c.want {
			t.Errorf("versionAtLeast(%q, %q) = %v, want %v", c.v, c.min, got, c.want)
		}
	}
}

// scriptWith builds a minimal autodeploy.ps1: a .VERSION line and a KeyClass
// block holding the compiled key lists, adjusted by mod.
func scriptWith(version string, mod func(map[string]string)) string {
	classes := config.ExpectedKeyClasses()
	if mod != nil {
		mod(classes)
	}
	keys := make([]string, 0, len(classes))
	for k := range classes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("<#\n.VERSION " + version + "\n#>\n$script:KeyClass = [ordered]@{\n")
	for _, k := range keys {
		b.WriteString("    " + k + " = '" + classes[k] + "'\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func writeScript(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckSeedScript(t *testing.T) {
	dir := t.TempDir()
	check := func(content string) seedGate {
		p := filepath.Join(dir, "autodeploy.ps1")
		writeScript(t, p, content)
		return checkSeedScript(p)
	}

	if g := check(scriptWith("2.11", nil)); g.Refused() || g.Note != "" {
		t.Errorf("matching script refused: %+v", g)
	}
	if g := check(scriptWith("2.10", nil)); !g.TooOld || !g.Refused() {
		t.Errorf("v2.10 must be too old: %+v", g)
	}
	if g := check("no version, no block"); !g.TooOld {
		t.Errorf("missing version must count as too old: %+v", g)
	}
	if g := checkSeedScript(filepath.Join(dir, "absent.ps1")); !g.TooOld {
		t.Errorf("missing file must count as too old: %+v", g)
	}
	if g := check("<#\n.VERSION 2.11\n#>\nno block here\n"); !g.Unverified || !g.Refused() || g.TooOld {
		t.Errorf("unparsable block must be unverified: %+v", g)
	}
	g := check(scriptWith("2.11", func(m map[string]string) { delete(m, "InterfaceName") }))
	if !g.Mismatch || !strings.Contains(g.Detail, "InterfaceName (missing)") || !g.Refused() {
		t.Errorf("missing key not reported: %+v", g)
	}
	g = check(scriptWith("2.11", func(m map[string]string) { m["Users"] = "Common" }))
	if !g.Mismatch || !strings.Contains(g.Detail, "Users (other class)") {
		t.Errorf("other class not reported: %+v", g)
	}
	g = check(scriptWith("2.11", func(m map[string]string) { m["BrandNewKey"] = "Seed" }))
	if g.Refused() || g.Note != "BrandNewKey" {
		t.Errorf("extra script key must be a note only: %+v", g)
	}
}

func TestSeedGateMessages(t *testing.T) {
	old := seedGate{TooOld: true, Version: "2.9"}
	if m := old.Message("en"); !strings.Contains(m, "2.9") || !strings.Contains(m, MinSeedScriptVersion) {
		t.Errorf("EN too-old message: %q", m)
	}
	if m := (seedGate{TooOld: true}).Message("en"); !strings.Contains(m, "unknown") {
		t.Errorf("unknown version not shown: %q", m)
	}
	mm := seedGate{Mismatch: true, Detail: "Foo (missing)"}
	if !strings.Contains(mm.Message("fr"), "Foo (missing)") || mm.Message("fr") == mm.Message("en") {
		t.Errorf("FR mismatch message: %q", mm.Message("fr"))
	}
	if (seedGate{}).Message("en") != "" || (seedGate{Note: "X"}).Refused() {
		t.Error("an allowed gate must have no refusal text")
	}
	for _, k := range []string{"seed.banner_title", "seed.banner_old", "seed.banner_unverified", "seed.banner_mismatch", "seed.banner_note", "seed.banner_settings", "seed.version_unknown"} {
		if translate("en", k) == k || translate("fr", k) == k || translate("en", k) == translate("fr", k) {
			t.Errorf("key %s missing or untranslated", k)
		}
	}
}

func getPage(t *testing.T, s *Server, h http.Handler, path, lang string) string {
	t.Helper()
	ck := sessionCookieFor(s)
	rec := doReq(h, "GET", path, func(r *http.Request) {
		r.AddCookie(ck)
		if lang != "" {
			r.AddCookie(&http.Cookie{Name: langCookie, Value: lang})
		}
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d", path, rec.Code)
	}
	return rec.Body.String()
}

// TestSeedBannerOnPages: the layout shows the banner on every page for a script
// that is too old or whose key lists differ, and no banner for a good script.
func TestSeedBannerOnPages(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	s.deps.AutodeployDir = t.TempDir()
	baked := filepath.Join(s.deps.AutodeployDir, "autodeploy.ps1")
	override := filepath.Join(s.deps.DataDir, "autodeploy", "autodeploy.ps1")

	pages := []string{"/", "/new", "/admin", "/media/output", "/builds", "/deployments"}
	has := func(body string) bool { return strings.Contains(body, `id="seed-gate-banner"`) }

	// No script at all: version unknown.
	body := getPage(t, s, h, "/new", "")
	if !has(body) || !strings.Contains(body, "unknown") {
		t.Fatal("no banner without a script")
	}

	// Good baked script: no banner on any page.
	writeScript(t, baked, scriptWith("2.11", nil))
	for _, p := range pages {
		if has(getPage(t, s, h, p, "")) {
			t.Errorf("%s: banner shown for a good script", p)
		}
	}

	// Override too old wins over the good baked script (Upload).
	writeScript(t, override, scriptWith("2.9", nil))
	for _, p := range pages {
		b := getPage(t, s, h, p, "")
		if !has(b) || !strings.Contains(b, "version 2.9") {
			t.Errorf("%s: too-old banner missing", p)
		}
	}
	if b := getPage(t, s, h, "/new", "fr"); !strings.Contains(b, "version 2.9") || !strings.Contains(b, "désactivés") {
		t.Error("French banner missing")
	}

	// Key mismatch in the override (cache keyed on size and mtime must refresh).
	writeScript(t, override, scriptWith("2.11", func(m map[string]string) { delete(m, "MacAddress") }))
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(override, future, future)
	b := getPage(t, s, h, "/new", "")
	if !has(b) || !strings.Contains(b, "MacAddress (missing)") {
		t.Error("key-mismatch banner missing")
	}

	// Extra script key: note only.
	writeScript(t, override, scriptWith("2.11", func(m map[string]string) { m["BrandNewKey"] = "Seed" }))
	future = future.Add(2 * time.Second)
	_ = os.Chtimes(override, future, future)
	b = getPage(t, s, h, "/new", "")
	if has(b) || !strings.Contains(b, `id="seed-gate-note"`) || !strings.Contains(b, "BrandNewKey") {
		t.Error("extra-key note wrong")
	}

	// Reset (override removed): back to the good baked script.
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	b = getPage(t, s, h, "/new", "")
	if has(b) || strings.Contains(b, "seed-gate-note") {
		t.Error("banner still shown after reset")
	}
}
