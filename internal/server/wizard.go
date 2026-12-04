package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
)

// modeCookie persists the visitor's UI preference: the step-by-step wizard or
// the classic expert form. Absent cookie = newcomer (gets the wizard).
const modeCookie = "ui_mode"

const (
	modeExpert = "expert" // classic full form
	modeWizard = "wizard" // guided wizard
)

// isSupportedMode reports whether v is a known UI mode.
func isSupportedMode(v string) bool {
	return v == modeExpert || v == modeWizard
}

// modeFromRequest returns the persisted UI mode, or "" for a first-time visitor
// (mirrors langFromRequest).
func modeFromRequest(r *http.Request) string {
	if c, err := r.Cookie(modeCookie); err == nil && isSupportedMode(c.Value) {
		return c.Value
	}
	return ""
}

// handleWizard renders the full-page onboarding wizard. It feeds the same option
// data the classic form needs so the wizard's inputs (which reuse the exact
// form field names) can be pre-filled and validated identically.
func (s *Server) handleWizard(w http.ResponseWriter, r *http.Request) {
	// Method: ?method=seed|legacy first, then config.DefaultMethod. Each method
	// starts from its own defaults (and fresh random secrets: the wizard never
	// shows the public example values).
	method := config.DefaultMethod
	switch r.URL.Query().Get("method") {
	case "seed":
		method = config.MethodSeed
	case "legacy":
		method = config.MethodLegacy
	}
	cfg := config.BaseFor(method)
	if method == config.MethodSeed {
		config.FreshSeedSecrets().Apply(&cfg)
	} else {
		config.FreshSecrets().Apply(&cfg)
	}
	// ?preset= starts from an example or a saved template; its method wins.
	presetName := r.URL.Query().Get("preset")
	var exampleReq []string
	if presetName != "" {
		if e, ok := exampleForForm(presetName); ok {
			cfg, exampleReq = e.Config, e.RequiredFields
		} else if s.deps.Store != nil {
			if c, err := s.deps.Store.Load(presetName); err == nil {
				cfg = c
			}
		}
		method = cfg.Method()
	}
	config.BlankAutomationUser(&cfg)
	var presets []config.PresetInfo
	if s.deps.Store != nil {
		presets, _ = s.deps.Store.List()
	}
	data := map[string]any{
		"Config":          cfg,
		"Presets":         presets,
		"PresetName":      presetName,
		"Examples":        examples,
		"ExampleRequired": exampleReq,
		"Seed":            method == config.MethodSeed,
		"Method":          map[bool]string{true: "seed", false: "legacy"}[method == config.MethodSeed],
		"InstallModes":    config.InstallModesBuild,
		"StaticAdapter":   "",
		"InterfaceHelp":   config.InterfaceNameHelp,
		"ApplianceTypes":  config.ApplianceTypes,
		"KeyboardLayouts": config.KeyboardLayouts,
		"Timezones":       config.Timezones,
		"SourceISOs":      listDir(filepath.Join(s.deps.DataDir, "iso"), []string{".iso"}),
		"LicenseFiles":    listDir(filepath.Join(s.deps.DataDir, "license"), []string{".lic"}),
	}
	addSeedEditorData(data, cfg)
	s.render(w, r, "views/wizard.html", data)
}

// addSeedEditorData adds what the users editor partial needs: the value lists
// and the current users as JSON. html/template only escapes a string, so the
// array is encoded here and read back by the component through a data
// attribute.
func addSeedEditorData(data map[string]any, cfg config.Config) {
	// The automation user has its own block ("manage these appliances"), so
	// the users editor never shows it.
	users := config.WithoutAutomationUser(cfg.Users)
	if users == nil {
		users = []config.SeedUser{}
	}
	usersJSON, _ := json.Marshal(users)
	lists, _ := json.Marshal(map[string][]string{
		"vbr":    config.VBRRolesUser,
		"scopes": config.APIScopes,
	})
	data["UserRoles"] = config.UserRoles
	data["APIScopes"] = config.APIScopes
	data["VBRRolesUser"] = config.VBRRolesUser
	data["VBRRoleHostAdmin"] = config.VBRRoleHostAdmin
	data["UsersJSON"] = string(usersJSON)
	data["EditorLists"] = string(lists)
	a := config.AutomationOf(cfg)
	data["HMCManage"] = a.On
	data["HMCPower"] = a.HasScope("power")
	data["HMCKeyDays"] = a.ValidDays
	data["HMCMaxKeyDays"] = config.MaxAutomationKD
	scopes, _ := json.Marshal(map[string]any{
		"user": config.AutomationUserName, "key": config.AutomationKeyName,
		"default": hmc.DefaultScopes, "power": hmc.PowerScopes,
	})
	data["HMCScopesJSON"] = string(scopes)
}

// handleSetMode persists the chosen UI mode in a cookie and redirects. Expert
// mode always lands on the classic form ("/"); wizard mode returns to the
// referring page (same-origin only) or falls back to "/wizard". Same cookie
// shape as handleSetLang.
func (s *Server) handleSetMode(w http.ResponseWriter, r *http.Request) {
	mode := r.PathValue("mode")
	if !isSupportedMode(mode) {
		mode = modeExpert
	}
	http.SetCookie(w, &http.Cookie{
		Name:     modeCookie,
		Value:    mode,
		Path:     "/",
		MaxAge:   int((365 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})

	dest := "/new"
	if mode == modeWizard {
		dest = "/wizard"
		if ref := r.Referer(); ref != "" {
			if u, err := url.Parse(ref); err == nil && (u.Host == "" || u.Host == r.Host) {
				dest = u.RequestURI()
			}
		}
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}
