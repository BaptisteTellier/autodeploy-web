package server

import (
	"html/template"
	"io"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/job"
)

// TestParseTemplates ensures every embedded view parses for every supported
// language. parseTemplates panics on a malformed template, so a successful
// call is the assertion.
func TestParseTemplates(t *testing.T) {
	sets := parseTemplates()
	for _, lang := range supportedLangs {
		if sets[lang] == nil {
			t.Fatalf("no templates parsed for lang %q", lang)
		}
		for _, page := range []string{"views/deploy.html", "views/deploy_detail.html", "views/form.html", "views/wizard.html"} {
			if sets[lang][page] == nil {
				t.Errorf("lang %q: template %q not parsed", lang, page)
			}
		}
	}
}

// TestExecuteCraftAPI renders the Craft API page. html/template's contextual
// autoescaper runs at EXECUTE time, not parse time, so TestParseTemplates cannot
// catch escaping errors (e.g. a literal quote inside a quoted x-data attribute).
// Executing the template is the only way to surface them.
func TestExecuteCraftAPI(t *testing.T) {
	sets := parseTemplates()
	data := map[string]any{
		"Kinds":        catalogViews("en"),
		"KindsJSON":    template.JS("{}"), //nolint:gosec — test fixture
		"CraftPresets": []string{"sample"},
	}
	for _, lang := range supportedLangs {
		tmpl := sets[lang]["views/craft_api.html"]
		if tmpl == nil {
			t.Fatalf("lang %q: views/craft_api.html not parsed", lang)
		}
		if err := tmpl.ExecuteTemplate(io.Discard, "layout.html", data); err != nil {
			t.Errorf("lang %q: craft_api execute: %v", lang, err)
		}
	}
}

// TestExecuteDashboard executes dashboard.html (Launchpad + Console) to catch
// autoescaping errors and exercise the chipClass/short8/shortTime helpers.
func TestExecuteDashboard(t *testing.T) {
	sets := parseTemplates()
	data := map[string]any{
		"RecentJobs":     []job.JobView{{ID: "job00001abc", State: job.StateDone, Hostname: "VSADEMO", Appliance: "VSA", FinishedAt: time.Now()}},
		"RecentDeps":     []deploy.View{{ID: "dep00001abc", Kind: "vsa+proxy", State: deploy.StateRunning, Nodes: []deploy.NodeStatus{{Hostname: "vsa01"}}, CreatedAt: time.Now(), Form: deploy.FormSnapshot{Provider: "proxmox"}}},
		"SourceISOs":     []isoFile{{Name: "VeeamSoftwareAppliance.iso", Size: 16500000000}},
		"KPIIsos":        3,
		"KPIIsosMeta":    "2 succeeded",
		"KPIDeploys":     1,
		"KPIRunning":     1,
		"KPISuccess":     78,
		"KPISuccessMeta": "14 of 18 done",
		"KPISources":     1,
		"KPISourceSz":    int64(16500000000),
	}
	for _, lang := range supportedLangs {
		tmpl := sets[lang]["views/dashboard.html"]
		if tmpl == nil {
			t.Fatalf("lang %q: views/dashboard.html not parsed", lang)
		}
		if err := tmpl.ExecuteTemplate(io.Discard, "layout.html", data); err != nil {
			t.Errorf("lang %q: dashboard execute: %v", lang, err)
		}
	}
}

// TestExecuteDeployPage executes the deploy.html template to catch autoescaping
// errors introduced by Target VBR panel and DEPLOY_STANDALONE JS block.
func TestExecuteDeployPage(t *testing.T) {
	sets := parseTemplates()
	data := map[string]any{
		"Kinds":         catalogViews("en"),
		"Outputs":       []outputSummary{},
		"OutputsJSON":   template.JS("[]"), //nolint:gosec — test fixture
		"Deployments":   []deploy.View{},
		"WorkspaceISOs": []string{},
		"LicenseFiles":  []string{},
		"KSBaseURL":     "http://localhost:8080",
		"PrefillJSON":   template.JS("null"), //nolint:gosec — test fixture
		"DeployPresets": []deploy.PresetInfo{},
		"PresetName":    "",
		"Connections":   template.JS("[]"), //nolint:gosec — test fixture
		"ConnSpecs":     template.JS("{}"), //nolint:gosec — test fixture
		"ConnSelect":    "",
	}
	for _, lang := range supportedLangs {
		tmpl := sets[lang]["views/deploy.html"]
		if tmpl == nil {
			t.Fatalf("lang %q: views/deploy.html not parsed", lang)
		}
		if err := tmpl.ExecuteTemplate(io.Discard, "layout.html", data); err != nil {
			t.Errorf("lang %q: deploy execute: %v", lang, err)
		}
	}
}

// TestExecuteDeployDetail executes the deploy_detail.html template to catch any
// contextual autoescaping errors introduced by the console Alpine component.
func TestExecuteDeployDetail(t *testing.T) {
	sets := parseTemplates()
	data := map[string]any{
		"Deployment": deploy.View{
			ID:        "test-deploy-id",
			Kind:      "vsa+proxy",
			State:     deploy.StateDone,
			CreatedAt: time.Now(),
			Nodes: []deploy.NodeStatus{
				{Hostname: "vsa01", Role: "VSA", Step: "ready"},
			},
			Form: deploy.FormSnapshot{
				NodeOutputs: []string{"job-001"},
			},
		},
		"Lines": []string{"15:04:05 deploy started"},
	}
	for _, lang := range supportedLangs {
		tmpl := sets[lang]["views/deploy_detail.html"]
		if tmpl == nil {
			t.Fatalf("lang %q: views/deploy_detail.html not parsed", lang)
		}
		if err := tmpl.ExecuteTemplate(io.Discard, "layout.html", data); err != nil {
			t.Errorf("lang %q: deploy_detail execute: %v", lang, err)
		}
	}
}
