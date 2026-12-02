package server

import (
	"net/http"
	"strings"
	"testing"
)

// TestJourneyNavRedirects: the old history and media entry points keep
// working after the navigation split.
func TestJourneyNavRedirects(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	ck := sessionCookieFor(s)
	cases := map[string]string{
		"/jobs":            "/deployments",
		"/media":           "/media/workspace",
		"/media?tab=built": "/media/output",
	}
	for path, want := range cases {
		rec := doReq(h, "GET", path, func(r *http.Request) { r.AddCookie(ck) })
		if rec.Code != http.StatusFound {
			t.Errorf("GET %s: status %d, want 302", path, rec.Code)
			continue
		}
		if got := rec.Header().Get("Location"); got != want {
			t.Errorf("GET %s: Location %q, want %q", path, got, want)
		}
	}
}

// TestJourneyNavSections: each new page renders and highlights its own
// sidebar entry; /deployments must not fall into the /deploy section.
func TestJourneyNavSections(t *testing.T) {
	s, h := newTestServer(t)
	if err := s.auth.setPassword("password123"); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "fr"} {
		for path, title := range map[string]string{
			"/builds":            "shell.title.builds",
			"/deployments":       "shell.title.deployments",
			"/library/templates": "shell.title.templates",
		} {
			body := getPage(t, s, h, path, lang)
			want := translations[lang][title]
			if want == "" {
				t.Fatalf("%s: key %s missing in %s", path, title, lang)
			}
			if !strings.Contains(body, want) {
				t.Errorf("%s (%s): title %q not rendered", path, lang, want)
			}
		}
	}
	body := getPage(t, s, h, "/deployments", "en")
	if !strings.Contains(body, `href="/deployments" class="ad-navrow active"`) {
		t.Error("/deployments: sidebar entry not highlighted")
	}
}

// TestJourneyNavKeys: every section key used by render() has crumb and title
// texts in both languages.
func TestJourneyNavKeys(t *testing.T) {
	sections := []string{"dashboard", "newjob", "wizard", "deploy", "deployments", "builds",
		"workspace", "output", "license", "templates", "admin", "account", "craftapi"}
	for _, lang := range []string{"en", "fr"} {
		for _, sec := range sections {
			for _, k := range []string{"shell.crumb." + sec, "shell.title." + sec} {
				if translations[lang][k] == "" {
					t.Errorf("%s: missing %s", lang, k)
				}
			}
		}
	}
}
