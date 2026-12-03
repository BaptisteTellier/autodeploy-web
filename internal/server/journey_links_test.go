package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOutputPrefill: "Deploy this" picks the smallest topology that holds the
// appliance and puts the output on that role's first slot.
func TestOutputPrefill(t *testing.T) {
	outs := []outputSummary{
		{JobID: "vsa1", Appliance: "VSA"},
		{JobID: "via1", Appliance: "VIA"},
		{JobID: "hr1", Appliance: "VIAHR"},
	}
	cases := []struct {
		id, kind string
		slot     int
	}{
		{"vsa1", "vsa", 0},
		{"via1", "vsa+proxy", 1},
		{"hr1", "vsa+hr", 1},
	}
	for _, c := range cases {
		snap, ok := outputPrefill(outs, c.id)
		if !ok || snap.Kind != c.kind {
			t.Fatalf("%s: kind %q ok %v, want %q", c.id, snap.Kind, ok, c.kind)
		}
		if len(snap.NodeOutputs) <= c.slot || snap.NodeOutputs[c.slot] != c.id {
			t.Errorf("%s: node outputs %v, want %s at slot %d", c.id, snap.NodeOutputs, c.id, c.slot)
		}
		for i, v := range snap.NodeOutputs {
			if i != c.slot && v != "" {
				t.Errorf("%s: slot %d also set to %q", c.id, i, v)
			}
		}
		if snap.Text == nil || snap.Checks == nil {
			t.Errorf("%s: nil maps would break the form prefill", c.id)
		}
	}
	if _, ok := outputPrefill(outs, "nope"); ok {
		t.Error("unknown build id must not prefill")
	}
}

// TestDeployPageOutputParam: a known finished output is prefilled; an unknown
// id shows the banner and no prefill.
func TestDeployPageOutputParam(t *testing.T) {
	s, h := newSeedServer(t)
	dir := filepath.Join(s.deps.DataDir, "output", "job-hr")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"LegacyISOPatch":false,"ApplianceType":"VIAHR","Hostname":"hr01","UseDHCP":true,"SeedISO":"hr01_seed.iso"}`
	for name, body := range map[string]string{jobConfigName: cfg, "hr01_seed.iso": "iso"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	body := getPage(t, s, h, "/deploy?output=job-hr", "")
	if !strings.Contains(body, `"kind":"vsa+hr"`) || !strings.Contains(body, `"node_outputs":["","job-hr"]`) {
		t.Error("known output not prefilled")
	}
	if strings.Contains(body, "unknown or not finished") {
		t.Error("banner shown for a known output")
	}
	if !strings.Contains(body, "/deploy?output=job-hr") {
		t.Error("Start from list does not offer the output")
	}

	body = getPage(t, s, h, "/deploy?output=missing", "")
	if !strings.Contains(body, "unknown or not finished") {
		t.Error("banner missing for an unknown output")
	}
	if !strings.Contains(body, "const DEPLOY_PREFILL = null") {
		t.Error("unknown output must not prefill")
	}
}

// TestWizardBuildPost: the wizard posts its JSON config to /jobs. Public
// example values answer 422 JSON; with confirm_public=1 the build starts (303).
func TestWizardBuildPost(t *testing.T) {
	s, h := newSeedServer(t)
	cfg := map[string]any{
		"LegacyISOPatch":     false,
		"ApplianceType":      "VSA",
		"InstallMode":        "reinstall",
		"Hostname":           "vsa-wiz01",
		"UseDHCP":            true,
		"VeeamAdminPassword": "Aa1!Bb2!Cc3!Dd4!", // a known public value
	}
	raw, _ := json.Marshal(cfg)
	post := func(extra url.Values) *http.Response {
		v := url.Values{"from": {"wizard"}, "config_json": {string(raw)}}
		for k, vs := range extra {
			v[k] = vs
		}
		return postJob(h, s, v).Result()
	}

	res := post(nil)
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422", res.StatusCode)
	}
	var out struct {
		PublicValues []string `json:"public_values"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || len(out.PublicValues) == 0 {
		t.Fatalf("public values not reported as JSON: %v %+v", err, out)
	}

	res = post(url.Values{"confirm_public": {"1"}})
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/jobs/") {
		t.Fatalf("status %d location %q, want 303 to /jobs/<id>", res.StatusCode, res.Header.Get("Location"))
	}
	id := strings.TrimPrefix(res.Header.Get("Location"), "/jobs/")
	if j, ok := s.deps.JobManager.Get(id); ok {
		<-j.Done()
	}

	// Validation errors come back as JSON too.
	bad, _ := json.Marshal(map[string]any{"LegacyISOPatch": false, "ApplianceType": "VSA", "Hostname": ""})
	rec := postJob(h, s, url.Values{"from": {"wizard"}, "config_json": {string(bad)}})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"errors"`) {
		t.Errorf("validation errors: status %d body %s", rec.Code, rec.Body.String())
	}
}

// TestJourneyStripRendered: the strip appears on the wizard, the expert form
// and the deploy page with the current step marked.
func TestJourneyStripRendered(t *testing.T) {
	s, h := newSeedServer(t)
	for path, cur := range map[string]string{"/wizard": "Configure", "/new": "Configure", "/deploy": "Deploy"} {
		body := getPage(t, s, h, path, "")
		i := strings.Index(body, `aria-current="step"`)
		if i < 0 || !strings.Contains(body[i:i+200], cur) {
			t.Errorf("%s: journey strip missing or wrong current step", path)
		}
	}
}

// TestDeployReviewPanel: the deploy page carries the review panel and no
// longer the permanent banner; Launch depends on the blocking warnings.
func TestDeployReviewPanel(t *testing.T) {
	s, h := newSeedServer(t)
	body := getPage(t, s, h, "/deploy", "")
	for _, want := range []string{`id="review-warnings"`, `:disabled="blocking || submitting"`, "REVIEW_MSG", `id="rest-preview"`, `id="deploy-provider"`} {
		if !strings.Contains(body, want) {
			t.Errorf("deploy page: %s missing", want)
		}
	}
	if strings.Contains(body, "This provisions real VMs") {
		t.Error("the permanent banner is still shown")
	}
}
