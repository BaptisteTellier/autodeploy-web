package server

import (
	"html"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
	"github.com/BaptisteTellier/autodeploy-web/internal/secretbox"
)

type formValues url.Values

func (f formValues) FormValue(k string) string { return url.Values(f).Get(k) }

func TestHostSetupFromForm(t *testing.T) {
	s, _ := newTestServer(t)
	cases := []struct {
		tz, age string
		step    bool
		err     string
	}{
		{"", "", false, ""},
		{"Europe/Paris", "", true, ""},
		{"", "-1", true, ""},
		{"", "365", true, ""},
		{"Mars/Olympus", "", false, "hmc.err.timezone"},
		{"custom", "", false, "hmc.err.timezone"},
		{"", "0", false, "hmc.err.max_age"},
		{"", "366", false, "hmc.err.max_age"},
		{"", "abc", false, "hmc.err.max_age"},
	}
	for _, c := range cases {
		step, msg := s.hostSetupFromForm(formValues{"hmc_timezone": {c.tz}, "hmc_max_age": {c.age}}, nil, "en")
		if (step != nil) != c.step {
			t.Errorf("tz %q age %q: step %v, want %v", c.tz, c.age, step != nil, c.step)
		}
		want := ""
		if c.err != "" {
			want = translate("en", c.err)
		}
		if msg != want {
			t.Errorf("tz %q age %q: message %q, want %q", c.tz, c.age, msg, want)
		}
	}
	// Rule G1: an empty form still gives a step when a node's build sets a
	// timezone; the build value is not checked against the form list (the
	// appliance checks it).
	if step, msg := s.hostSetupFromForm(formValues{}, map[int]string{0: "Asia/Kathmandu"}, "en"); step == nil || msg != "" {
		t.Errorf("build timezone default: step %v, message %q", step != nil, msg)
	}
	if step, _ := s.hostSetupFromForm(formValues{}, map[int]string{}, "en"); step != nil {
		t.Error("no form value and no build timezone must give no step")
	}
}

// hmcOutput writes a seed output whose config has the automation user with key.
func hmcOutput(t *testing.T, s *Server, id, key string) {
	t.Helper()
	u := config.AutomationUser(hmc.GeneratedScopes(false), 30)
	u.Password = "Xx-Password-123456!"
	u.APIKeys[0].Value = key
	seedOutput(t, s, id, map[string]any{"Users": []config.SeedUser{u}})
}

func withKeyStore(t *testing.T, s *Server) *hmc.KeyStore {
	t.Helper()
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ks, err := hmc.NewKeyStore(filepath.Join(t.TempDir(), "hmc-keys"), box)
	if err != nil {
		t.Fatal(err)
	}
	s.deps.HMCKeys = ks
	return ks
}

func TestOutputSummaryHMCFlag(t *testing.T) {
	s, _ := newSeedServer(t)
	hmcOutput(t, s, "withkey", "vhmk_"+strings.Repeat("a", 64))
	seedOutput(t, s, "plain", nil)
	got := map[string]bool{}
	for _, o := range s.listOutputs() {
		got[o.JobID] = o.HMC
	}
	if !got["withkey"] || got["plain"] {
		t.Errorf("HMC flags: %v", got)
	}
}

func TestDeployPageHasHostSettings(t *testing.T) {
	s, h := newSeedServer(t)
	hmcOutput(t, s, "seed1", "vhmk_"+strings.Repeat("b", 64))
	for _, lang := range []string{"en", "fr"} {
		p := getPage(t, s, h, "/deploy", lang)
		for _, want := range []string{`name="hmc_timezone"`, `name="hmc_max_age"`, "anyHMC", `value="Europe/Paris"`, `"hmc":true`} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: deploy page lacks %s", lang, want)
			}
		}
		if strings.Contains(p, "ZgotmplZ") {
			t.Errorf("%s: ZgotmplZ", lang)
		}
	}
}

// TestHMCKeyLazyCopy: the key comes from the build output the first time and
// is copied to the store, so it survives the output's deletion.
func TestHMCKeyLazyCopy(t *testing.T) {
	s, _ := newSeedServer(t)
	ks := withKeyStore(t, s)
	mgr := deploy.NewManager(nil)
	s.deps.DeployManager = mgr
	key := "vhmk_" + strings.Repeat("c", 64)
	hmcOutput(t, s, "seed1", key)

	d, err := mgr.Start(deploy.Spec{Label: "vsa", HV: &seedStubHV{}, SkipIPCheck: true, Nodes: []deploy.NodeDeploy{{
		Name: "vsa-01", Role: "VSA", Disks: []int{256}, IP: "10.0.0.1", Seed: true, OutputID: "seed1",
		SeedPath: filepath.Join(t.TempDir(), "x_seed.iso"), BaseISOPath: "/data/iso/a.iso",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("deployment did not end")
	}

	if got, ok := s.hmcKey(d.ID, 0); !ok || got != key {
		t.Fatalf("hmcKey from output: ok %v", ok)
	}
	rec, err := ks.Info(d.ID, 0)
	if err != nil || rec.Source != hmc.SourceBuild || rec.Last4 != hmc.Last4(key) {
		t.Fatalf("copied record %+v, err %v", rec, err)
	}
	if err := removeAllOutput(s, "seed1"); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.hmcKey(d.ID, 0); !ok || got != key {
		t.Error("key lost after the output was deleted")
	}
	if _, ok := s.hmcKey(d.ID, 1); ok {
		t.Error("key found for a node that does not exist")
	}
	if _, ok := s.hmcKey("nope", 0); ok {
		t.Error("key found for an unknown deployment")
	}

	// Sweep keeps the folder of a known deployment.
	s.sweepHMCKeys()
	if _, err := ks.Info(d.ID, 0); err != nil {
		t.Errorf("sweep removed a live deployment's key: %v", err)
	}
}

func removeAllOutput(s *Server, id string) error {
	return os.RemoveAll(filepath.Join(s.deps.DataDir, "output", id))
}

// TestDeployDetailHostSetup renders the per-node host setting results.
func TestDeployDetailHostSetup(t *testing.T) {
	sets := parseTemplates()
	v := deploy.View{ID: "dep1", Kind: "vsa", State: deploy.StateDone, CreatedAt: time.Now(), Seed: true,
		Nodes: []deploy.NodeStatus{{Hostname: "vsa-01", Role: "VSA", Step: "ready", OutputID: "o",
			HostSetup: map[string]deploy.HostResult{
				"Timezone":       {Action: "Timezone", OK: true, Message: "Europe/Paris"},
				"PasswordMaxAge": {Action: "PasswordMaxAge", OK: false, Message: "the key lacks scope x"},
			}}}}
	for _, lang := range []string{"en", "fr"} {
		var sb strings.Builder
		if err := sets[lang]["views/deploy_detail.html"].ExecuteTemplate(&sb, "layout.html", map[string]any{"Deployment": v, "Lines": []string{"x"}}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		p := sb.String()
		for _, want := range []string{"Europe/Paris", "the key lacks scope x", translate(lang, "hmc.action.Timezone"), html.EscapeString(translate(lang, "hmc.detail.retry_hint"))} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: detail lacks %q", lang, want)
			}
		}
		if strings.Contains(p, "ZgotmplZ") {
			t.Errorf("%s: ZgotmplZ", lang)
		}
	}
}
