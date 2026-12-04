package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

//go:embed views/*.html
var viewsFS embed.FS

//go:embed all:static
var staticFS embed.FS

// noMarkdownNoDirFS hides Markdown files (such as the local EGM.md contract)
// and directory listings from the public /static/ file server.
type noMarkdownNoDirFS struct{ fsys fs.FS }

func (f noMarkdownNoDirFS) Open(name string) (fs.File, error) {
	if strings.HasSuffix(strings.ToLower(name), ".md") {
		return nil, fs.ErrNotExist
	}
	file, err := f.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	if st, serr := file.Stat(); serr == nil && st.IsDir() {
		_ = file.Close()
		return nil, fs.ErrNotExist
	}
	return file, nil
}

// baseFuncMap holds the language-independent template helpers. Per-language
// translation funcs (t, tjs) are layered on top by funcMapForLang.
var baseFuncMap = template.FuncMap{
	"add":         func(a, b int) int { return a + b },
	"sub":         func(a, b int) int { return a - b },
	"hmcEligible": hmcEligible,
	// dict builds a map from key/value pairs, to pass several values to a
	// named template.
	"dict": func(kv ...any) map[string]any {
		m := make(map[string]any, len(kv)/2)
		for i := 0; i+1 < len(kv); i += 2 {
			if k, ok := kv[i].(string); ok {
				m[k] = kv[i+1]
			}
		}
		return m
	},
	// chipClass maps a job/deploy/node state token to the status-chip CSS class
	// (see layout.html). The JS twin window.chipClass in app.js must stay in sync
	// so SSE live updates pick the same colour. State tokens are NOT translated.
	"chipClass": func(state any) string {
		switch fmt.Sprintf("%v", state) {
		case "done", "ready", "success":
			return "ad-chip-done"
		case "running", "installing", "configuring", "cleaning", "uploading", "wiring", "booting", "creating":
			return "ad-chip-running"
		case "failed", "error", "vm-kept":
			return "ad-chip-failed"
		default:
			return "ad-chip-pending"
		}
	},
	"deflt": func(def, v string) string {
		if v == "" {
			return def
		}
		return v
	},
	// journey builds the argument of the journey_strip partial: the current
	// step (configure, build, deploy, wire) and the URL of the next one ("" when
	// it is not known yet).
	"journey": func(current, nextURL string) map[string]string {
		return map[string]string{"Current": current, "NextURL": nextURL}
	},
	// journeyURL is where a step of the journey strip leads.
	"journeyURL": func(step string) string {
		return map[string]string{"configure": "/wizard", "build": "/builds", "deploy": "/deploy"}[step]
	},
	"split": func(s string) []string { return strings.Fields(s) },
	"list":  func(items ...string) []string { return items },
	// split3 splits "a:b:c" in three (a URL path holds no colon here).
	"split3": func(s string) []string { return strings.SplitN(s, ":", 3) },
	"join": func(sep string, items []string) string {
		out := ""
		for i, s := range items {
			if i > 0 {
				out += sep
			}
			out += s
		}
		return out
	},
	// humanSize converts bytes to a human-readable string (KB/MB/GB).
	"humanSize": func(n int64) string {
		const unit = 1024
		if n < unit {
			return fmt.Sprintf("%d B", n)
		}
		div, exp := int64(unit), 0
		for v := n / unit; v >= unit; v /= unit {
			div *= unit
			exp++
		}
		return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
	},
	// NOTE: fmtTime and shortTime are intentionally NOT defined here — they are
	// language-dependent (fr → DD-MM/24h, en → MM-DD/12h) and defined per-language
	// in funcMapForLang so date display follows the UI language.
	// short8 truncates an id-like string to its first 8 characters (dashboard/table display).
	"short8": func(v any) string {
		s := fmt.Sprintf("%v", v)
		if len(s) > 8 {
			return s[:8]
		}
		return s
	},
	// hint maps a deployment error text to {key, action} (deploy.Hint);
	// key is "" when no rule matches.
	"hint": func(errText string) map[string]string {
		k, a := deploy.Hint(errText)
		return map[string]string{"key": k, "action": a}
	},
	// durSecs is the number of seconds between two instants, 0 if either is
	// zero (sort key of the duration columns).
	"durSecs": func(from, to time.Time) int64 {
		if from.IsZero() || to.IsZero() {
			return 0
		}
		return int64(to.Sub(from).Seconds())
	},
	// fmtDur formats the elapsed time between two instants (e.g. "5m30s"); returns "" if either is zero.
	"fmtDur": func(from, to time.Time) string {
		if from.IsZero() || to.IsZero() {
			return ""
		}
		d := to.Sub(from).Round(time.Second)
		if d < 0 {
			d = 0
		}
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		s := int(d.Seconds()) % 60
		if h > 0 {
			return fmt.Sprintf("%dh%02dm%02ds", h, m, s)
		}
		if m > 0 {
			return fmt.Sprintf("%dm%02ds", m, s)
		}
		return fmt.Sprintf("%ds", s)
	},
	// jsonStr JSON-encodes a string for safe inline use in Alpine x-data attributes.
	"jsonStr": func(s string) template.JS {
		b, _ := json.Marshal(s)
		return template.JS(b) //nolint:gosec
	},
	// isTextFile returns true for extensions that can be displayed in the viewer popup.
	"isTextFile": func(name string) bool {
		ext := strings.ToLower(filepath.Ext(name))
		switch ext {
		case ".cfg", ".log", ".xml", ".sh", ".json", ".txt",
			".ks", ".yaml", ".yml", ".ps1", ".conf", ".md", ".ini", ".env":
			return true
		}
		return false
	},
}

// funcMapForLang returns baseFuncMap plus the translation helpers bound to a
// specific language:
//   - t   "key"     → translated plain text (HTML-escaped by the template).
//   - tjs "key"     → translated text JSON-encoded as a JS string literal, safe
//     inside Alpine x-data / @click attributes and <script> blocks.
//   - helpTip "key" → the standard "?" help-bubble block (Alpine toggle) with
//     the translated text. One definition for the ~40 tooltips in the forms.
func funcMapForLang(lang string) template.FuncMap {
	fm := make(template.FuncMap, len(baseFuncMap)+3)
	for k, v := range baseFuncMap {
		fm[k] = v
	}

	// Date/time display follows the UI language: fr → DD-MM (24-hour),
	// en (US) → MM-DD (12-hour AM/PM). Every template formats dates through
	// shortTime/fmtTime, so overriding them per-language switches date display
	// across the whole UI at once. (Sorting is unaffected: tables sort on the
	// numeric data-sort-value, not the displayed string. fmtDur is a duration,
	// so it stays locale-independent.)
	shortLayout, fullLayout := "01-02 03:04 PM", "01-02-2006 03:04:05 PM" // en / US
	if lang == "fr" {
		shortLayout, fullLayout = "02-01 15:04", "02-01-2006 15:04:05"
	}
	fm["shortTime"] = func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		return t.Format(shortLayout)
	}
	fm["fmtTime"] = func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Format(fullLayout)
	}

	fm["t"] = func(key string) string { return translate(lang, key) }
	// tf "key" args... → translated format string filled with args (fmt verbs).
	fm["tf"] = func(key string, args ...any) string { return fmt.Sprintf(translate(lang, key), args...) }
	fm["tjs"] = func(key string) template.JS {
		b, _ := json.Marshal(translate(lang, key))
		return template.JS(b) //nolint:gosec
	}
	fm["helpTip"] = func(key string) template.HTML {
		txt := template.HTMLEscapeString(translate(lang, key))
		// The bubble is position:fixed with coordinates read from the "?" button
		// on open, so it escapes any overflow:hidden ancestor (e.g. .ad-card) that
		// would otherwise clip it. z-index sits above cards/modals.
		return template.HTML(`<span style="position:relative;display:inline-flex;margin-left:4px;vertical-align:middle;" x-data="{h:false,hx:0,hy:0}">` +
			`<button type="button" @click="h=!h; if(h){const r=$el.getBoundingClientRect(); hx=r.left; hy=r.bottom+6;}" ` +
			`style="width:18px;height:18px;border-radius:999px;background:#E6E9EB;color:var(--muted);font-size:11px;font-weight:700;line-height:1;border:none;cursor:pointer;">?</button>` +
			`<span x-show="h" x-cloak @click.outside="h=false" @keydown.escape.window="h=false" ` +
			// Object syntax: Alpine merges it into the static style below. A string
			// would replace the whole style attribute and drop position:fixed, so
			// the bubble rendered inline instead of as a popup.
			`:style="{left: hx+'px', top: hy+'px'}" ` +
			`style="position:fixed;z-index:200;width:18rem;background:var(--ink);color:#fff;font-size:12px;line-height:1.5;border-radius:8px;padding:10px 12px;box-shadow:0 10px 28px rgba(0,0,0,.28);">` +
			txt + `</span></span>`) //nolint:gosec — txt is HTML-escaped above; the rest is a fixed literal
	}
	return fm
}

// partialViews are template fragments shared by several pages (the users editor
// and the interface-name table). They define named templates and are never
// rendered as pages: parseTemplates parses them into every page set instead.
var partialViews = map[string]bool{
	"views/users_editor.html":    true,
	"views/interface_names.html": true,
	"views/media_tabs.html":      true,
	"views/journey_strip.html":   true,
	"views/log_tools.html":       true,
	"views/method_diff.html":     true,
	"views/hmc_build.html":       true,
	"views/hmc_node.html":        true,
}

// parseTemplates returns lang → (page-name → parsed template). Each page is
// parsed together with layout.html in its own template set (which avoids
// collisions on the shared `{{define "content"}}` block) and once per
// supported language so the `t`/`tjs` helpers resolve at parse time.
func parseTemplates() map[string]map[string]*template.Template {
	layout, err := viewsFS.ReadFile("views/layout.html")
	if err != nil {
		panic(err)
	}
	matches, err := fs.Glob(viewsFS, "views/*.html")
	if err != nil {
		panic(err)
	}
	out := make(map[string]map[string]*template.Template, len(supportedLangs))
	for _, lang := range supportedLangs {
		fm := funcMapForLang(lang)
		set := make(map[string]*template.Template)
		var partials []string
		for _, m := range matches {
			if partialViews[m] {
				body, err := viewsFS.ReadFile(m)
				if err != nil {
					panic(err)
				}
				partials = append(partials, string(body))
			}
		}
		for _, m := range matches {
			if m == "views/layout.html" || partialViews[m] {
				continue
			}
			body, err := viewsFS.ReadFile(m)
			if err != nil {
				panic(err)
			}
			t := template.New(m).Funcs(fm)
			t, err = t.Parse(string(layout))
			if err != nil {
				panic(err)
			}
			for _, p := range partials {
				if t, err = t.Parse(p); err != nil {
					panic(err)
				}
			}
			t, err = t.Parse(string(body))
			if err != nil {
				panic(err)
			}
			set[m] = t
		}
		out[lang] = set
	}
	return out
}
