package server

import (
	"html/template"
	"strings"
	"testing"
)

// TestMethodQuestion: the wizard and the expert form ask for the Veeam version,
// carry the collapsed "What is different?" block and the switch confirmation
// text, in both languages.
func TestMethodQuestion(t *testing.T) {
	s, h := newSeedServer(t)
	for _, lang := range []string{"en", "fr"} {
		for _, path := range []string{"/wizard", "/new"} {
			body := getPage(t, s, h, path, lang)
			for _, k := range []string{"form.method_seed", "form.method_legacy", "form.method_diff_title"} {
				if !strings.Contains(body, template.HTMLEscapeString(translate(lang, k))) {
					t.Errorf("%s %s: %s missing", lang, path, k)
				}
			}
			if !strings.Contains(body, "methodSwitch") {
				t.Errorf("%s %s: method switch text not exposed to the page", lang, path)
			}
		}
	}
	for _, k := range []string{"form.method_diff_title", "form.method_diff_body", "form.method_switch_confirm", "common.ok", "common.cancel", "common.confirm"} {
		if translate("en", k) == k || translate("fr", k) == k {
			t.Errorf("key %s missing", k)
		}
	}
	if !strings.Contains(translate("en", "form.method_legacy"), "Legacy Pre-13.2") ||
		!strings.Contains(translate("fr", "form.method_legacy"), "Legacy pré-13.2") {
		t.Error("legacy method label not renamed")
	}
}

// TestOneNamePerConcept: user-facing texts no longer use the code names
// (job, preset, workspace, output) for the renamed concepts.
func TestOneNamePerConcept(t *testing.T) {
	keys := []string{"shell.nav.output", "shell.nav.workspace", "form.load_preset", "form.save_as_preset",
		"jobs.none", "job.view_outputs", "out.title", "ws.title", "deploy.select_output", "deploy.subtitle"}
	banned := []string{"job", "preset", "workspace", "output", "Output", "Workspace", "Job", "Preset"}
	for _, k := range keys {
		v := translate("en", k)
		for _, b := range banned {
			if strings.Contains(v, b) {
				t.Errorf("%s = %q still says %q", k, v, b)
			}
		}
	}
}
