package server

import (
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

// TestRunFeedbackPage: a finished deployment page marks the tab (title and
// favicon), carries the log toolbar and the per-node elapsed span, and the
// history list shows the duration column. The node record has no StepSince
// value when it never changed step: the page must still render.
func TestRunFeedbackPage(t *testing.T) {
	s, h := newSeedServer(t)
	mgr := deploy.NewManager(nil)
	s.deps.DeployManager = mgr

	spec := deploy.Spec{Label: "vsa", HV: &seedStubHV{}, SkipIPCheck: true, Nodes: []deploy.NodeDeploy{{
		Name: "vsa-01", Role: "VSA", Disks: []int{256}, IP: "10.0.0.1", Seed: true, OutputID: "seed1",
		SeedPath: filepath.Join(t.TempDir(), "x_seed.iso"), BaseISOPath: "/data/iso/a.iso",
	}}}
	d, err := mgr.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("deployment did not end")
	}
	for _, lang := range []string{"en", "fr"} {
		p := getPage(t, s, h, "/deploy/"+d.ID, lang)
		for _, want := range []string{"favicon-failed.svg", "<title>✗ ", `data-logtools-for="log"`,
			`class="step-since mono"`, `id="last-line"`, `data-logname="deployment-`} {
			if !strings.Contains(p, want) {
				t.Errorf("%s: %q missing", lang, want)
			}
		}
		if strings.Contains(p, "ZgotmplZ") {
			t.Errorf("%s: ZgotmplZ in the page", lang)
		}
		list := getPage(t, s, h, "/deployments", lang)
		if !strings.Contains(list, translate(lang, "th.duration")) {
			t.Errorf("%s: duration column missing", lang)
		}
	}
	for _, k := range []string{"feedback.last_line", "feedback.ago", "feedback.wire_stages", "stage.connect",
		"stage.appliances", "stage.ha", "stage.s3", "log.filter", "log.copy", "log.download", "th.duration"} {
		if translate("en", k) == k || translate("fr", k) == k {
			t.Errorf("key %s missing", k)
		}
	}
	if labels := stageLabels("fr"); labels["ha"] != "Cluster HA" || len(labels) != 7 {
		t.Errorf("stage labels: %v", labels)
	}
}

// TestViewKeysTranslated: every literal key a view passes to t, tjs or
// helpTip exists in both languages (a removed key shows up raw on the page).
func TestViewKeysTranslated(t *testing.T) {
	re := regexp.MustCompile(`\{\{-?\s*(?:t|tjs|helpTip) "([a-z0-9_.]+)"`)
	entries, err := fs.Glob(viewsFS, "views/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range entries {
		b, err := viewsFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			for _, lang := range []string{"en", "fr"} {
				if translate(lang, m[1]) == m[1] {
					t.Errorf("%s: key %s missing in %s", name, m[1], lang)
				}
			}
		}
	}
}
