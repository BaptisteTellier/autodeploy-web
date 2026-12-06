package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/job"
)

// --- Index --------------------------------------------------------------

// handleNewJob renders the expert build form at /new. The redesigned shell puts
// the dashboard on "/", so the dense form lives on its own route (reachable via
// the sidebar "New ISO job" item and /mode/expert).
func (s *Server) handleNewJob(w http.ResponseWriter, r *http.Request) {
	// Preload form with defaults; the user can switch presets via the
	// dropdown without a full reload (HTMX swap).
	presetName := r.URL.Query().Get("preset")
	// Method precedence: the loaded preset or import, then ?method=seed|legacy,
	// then config.DefaultMethod.
	method := config.DefaultMethod
	switch r.URL.Query().Get("method") {
	case "seed":
		method = config.MethodSeed
	case "legacy":
		method = config.MethodLegacy
	}
	cfg := config.BaseFor(method)
	loaded := false
	var exampleReq []string
	if presetName != "" {
		if e, ok := exampleForForm(presetName); ok {
			cfg, loaded, exampleReq = e.Config, true, e.RequiredFields
		} else if c, err := s.deps.Store.Load(presetName); err == nil {
			cfg, loaded = c, true
		}
	}

	// ?import=jobID pre-fills the form from the job's stored config JSON. We try
	// the output snapshot first (output/<id>/job-config.json) and fall back to
	// the job's own persisted config — the snapshot only exists after a job
	// finishes and may have been deleted from the media page, which used to make
	// import silently load defaults.
	if importID := r.URL.Query().Get("import"); importID != "" {
		importID = filepath.Base(importID) // prevent path traversal via the query param
		if imported, ok := s.importJobConfig(importID); ok {
			cfg, loaded = imported, true
		}
	}
	// An imported build holds the live automation key: never send it to the page.
	config.BlankAutomationUser(&cfg)
	// A new form never shows the public example secrets of Defaults(): it gets
	// fresh random values instead (NV-11).
	if !loaded {
		if cfg.Method() == config.MethodSeed {
			config.FreshSeedSecrets().Apply(&cfg)
		} else {
			config.FreshSecrets().Apply(&cfg)
		}
	}

	presets, _ := s.deps.Store.List()

	data := map[string]any{
		"Config":          cfg,
		"Seed":            cfg.Method() == config.MethodSeed,
		"StaticAdapter":   "",
		"InterfaceHelp":   config.InterfaceNameHelp,
		"Presets":         presets,
		"PresetName":      presetName,
		"Examples":        examples,
		"ExampleRequired": exampleReq,
		"ApplianceTypes":  config.ApplianceTypes,
		"KeyboardLayouts": config.KeyboardLayouts,
		"Timezones":       config.Timezones,
		"SourceISOs":      listDir(filepath.Join(s.deps.DataDir, "iso"), []string{".iso"}),
		"LicenseFiles":    listDir(filepath.Join(s.deps.DataDir, "license"), []string{".lic"}),
		"Jobs":            s.deps.JobManager.List(),
	}
	addSeedEditorData(data, cfg)
	s.render(w, r, "views/form.html", data)
}

// importJobConfig loads a job's config for the "Import into new job" feature
// from its output snapshot (output/<id>/job-config.json). The per-job pwsh
// input under configs/.jobs is deleted once the build finishes, so it is no
// longer a fallback.
func (s *Server) importJobConfig(id string) (config.Config, bool) {
	raw, err := os.ReadFile(filepath.Join(s.deps.DataDir, "output", id, jobConfigName))
	if err != nil {
		return config.Config{}, false
	}
	c, err := config.DecodeDetected(raw)
	if err != nil {
		return config.Config{}, false
	}
	return c, true
}

// --- Jobs ---------------------------------------------------------------

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
		return
	}
	// The wizard posts the same JSON it saves as a template (config_json), so a
	// wizard build equals "save template, then build it". It reads errors as JSON.
	fromWizard := r.FormValue("from") == "wizard"
	var cfg config.Config
	var err error
	if raw := r.FormValue("config_json"); fromWizard && raw != "" {
		cfg, err = config.DecodeDetected([]byte(raw))
	} else {
		cfg, err = configFromForm(r)
	}
	if err != nil {
		http.Error(w, "form parsing: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Fresh password and API key for the automation user at every build, on
	// both the form and the wizard path, before validation.
	config.FillAutomationUser(&cfg)
	rerender := func(extra map[string]any) {
		if fromWizard {
			out := map[string]any{}
			if e, ok := extra["Errors"]; ok {
				out["errors"] = e
			}
			if p, ok := extra["PublicFields"]; ok {
				out["public_values"] = p
			}
			writeJSONStatus(w, http.StatusUnprocessableEntity, out)
			return
		}
		shown := cfg
		config.BlankAutomationUser(&shown)
		data := map[string]any{
			"Config":          shown,
			"Seed":            cfg.Method() == config.MethodSeed,
			"StaticAdapter":   r.FormValue("static_adapter"),
			"InterfaceHelp":   config.InterfaceNameHelp,
			"Presets":         presetListOrEmpty(s.deps.Store),
			"ApplianceTypes":  config.ApplianceTypes,
			"KeyboardLayouts": config.KeyboardLayouts,
			"Timezones":       config.Timezones,
			"SourceISOs":      listDir(filepath.Join(s.deps.DataDir, "iso"), []string{".iso"}),
			"LicenseFiles":    listDir(filepath.Join(s.deps.DataDir, "license"), []string{".lic"}),
			"Jobs":            s.deps.JobManager.List(),
		}
		addSeedEditorData(data, shown)
		for k, v := range extra {
			data[k] = v
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		s.render(w, r, "views/form.html", data)
	}
	// A seed build needs a script that has the seed method and the key lists this
	// app was built for (D14). Legacy builds are never refused.
	if cfg.Method() == config.MethodSeed {
		if g := s.seedGate(); g.Refused() {
			http.Error(w, g.Message(langFromRequest(r)), http.StatusConflict)
			return
		}
	}
	// "Generated MAC": a static-IP seed build with an empty MacAddress gets one
	// here, before validation, so the re-rendered form shows it and a typed MAC
	// is kept. With static_adapter=name nothing is generated: ValidateSeed then
	// rejects a missing InterfaceName.
	if cfg.Method() == config.MethodSeed && !cfg.UseDHCP && cfg.MacAddress == "" && r.FormValue("static_adapter") != "name" {
		cfg.MacAddress = config.GenerateMAC()
	}
	if errs := config.Validate(cfg); len(errs) > 0 {
		rerender(map[string]any{"Errors": errs})
		return
	}
	// Publicly known example secrets need an explicit confirmation (NV-11).
	if pub := config.PublicValues(cfg); len(pub) > 0 && r.FormValue("confirm_public") != "1" {
		rerender(map[string]any{"PublicFields": pub})
		return
	}

	j, err := s.deps.JobManager.Submit(cfg)
	if err != nil {
		http.Error(w, "submit: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/jobs/"+j.ID, http.StatusSeeOther)
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	if accept := r.Header.Get("Accept"); strings.Contains(accept, "application/json") {
		writeJSON(w, s.deps.JobManager.List())
		return
	}
	// The combined history page was split into /builds and /deployments.
	http.Redirect(w, r, "/deployments", http.StatusFound)
}

// handleListBuilds renders the build history (one row per ISO or
// configuration-disk build).
func (s *Server) handleListBuilds(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "views/builds.html", map[string]any{
		"Jobs": s.deps.JobManager.List(),
	})
}

// handleListDeployments renders the deployment history.
func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	var deployments []deploy.View
	if s.deps.DeployManager != nil {
		deployments = s.deps.DeployManager.List()
	}
	s.render(w, r, "views/deployments.html", map[string]any{
		"Deployments": deployments,
	})
}

// handleMedia keeps one entry point for both media tabs: ?tab=built opens
// the built media list, anything else the source ISOs.
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("tab") == "built" {
		http.Redirect(w, r, "/media/output", http.StatusFound)
		return
	}
	http.Redirect(w, r, "/media/workspace", http.StatusFound)
}

// templateRow is one saved setup on the Templates page.
type templateRow struct {
	Kind      string // "build", "deploy" or "wiring"
	Name      string
	UpdatedAt time.Time
	OpenURL   string
	DeleteURL string
	Example   bool // shipped example: read-only
}

// handleTemplatesPage lists every saved template of the three stores (build
// configs, deploy presets, wiring-script presets) on one page.
func (s *Server) handleTemplatesPage(w http.ResponseWriter, r *http.Request) {
	var rows []templateRow
	if s.deps.Store != nil {
		if items, err := s.deps.Store.List(); err == nil {
			for _, it := range items {
				rows = append(rows, templateRow{Kind: "build", Name: it.Name, UpdatedAt: it.UpdatedAt,
					OpenURL: "/new?preset=" + url.QueryEscape(it.Name), DeleteURL: "/configs/" + url.PathEscape(it.Name)})
			}
		}
	}
	if s.deps.DeployPresets != nil {
		if items, err := s.deps.DeployPresets.List(); err == nil {
			for _, it := range items {
				rows = append(rows, templateRow{Kind: "deploy", Name: it.Name, UpdatedAt: it.UpdatedAt,
					OpenURL: "/deploy?preset=" + url.QueryEscape(it.Name), DeleteURL: "/deploy/presets/" + url.PathEscape(it.Name)})
			}
		}
	}
	if s.deps.CraftPresets != nil {
		if names, err := s.deps.CraftPresets.List(); err == nil {
			for _, n := range names {
				rows = append(rows, templateRow{Kind: "wiring", Name: n,
					OpenURL: "/craft-api?tpl=" + url.QueryEscape(n), DeleteURL: "/craft-api/presets/" + url.PathEscape(n)})
			}
		}
	}
	for _, e := range examples {
		rows = append(rows, templateRow{Kind: "build", Name: e.Name, Example: true,
			OpenURL: "/wizard?preset=" + url.QueryEscape(e.Name)})
	}
	s.render(w, r, "views/templates_list.html", map[string]any{
		"Templates": rows,
	})
}

func (s *Server) handleJobDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	j, ok := s.deps.JobManager.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	v := j.View()
	s.render(w, r, "views/job.html", map[string]any{
		"Job":      v,
		"Seed":     v.Method == config.MethodSeed,
		"Lines":    j.Snapshot(),
		"TabState": fmt.Sprint(v.State),
		"TabTitle": v.Hostname,
	})
}

func (s *Server) handleJobDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	j, ok := s.deps.JobManager.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Output ISO is now in /data/output/{jobID}/{filename}.
	// Base the filename — OutputISO originates from user form input.
	out := filepath.Base(j.OutputISO)
	if !isServableOutput(out) {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(s.deps.DataDir, "output", j.ID, out)
	serveFileDownload(w, r, path, out)
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.deps.JobManager.Delete(id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.Header.Get("HX-Request") != "" {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("")) // HTMX swap empties the row
		return
	}
	http.Redirect(w, r, "/jobs", http.StatusSeeOther)
}

// --- Presets ------------------------------------------------------------

func (s *Server) handleListConfigs(w http.ResponseWriter, r *http.Request) {
	items, err := s.deps.Store.List()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, items)
}

type savePresetReq struct {
	Name   string
	Config config.Config
}

func (s *Server) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	req := savePresetReq{Config: config.Defaults()}
	if strings.HasPrefix(ct, "application/json") {
		// The method of the posted config is detected from its raw JSON, so a
		// seed preset is decoded onto SeedDefaults() and a legacy one onto
		// Defaults() (which keeps LegacyISOPatch=true).
		var in struct {
			Name   string          `json:"name"`
			Config json.RawMessage `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		req.Name = in.Name
		if len(in.Config) > 0 {
			cfg, err := config.DecodeDetected(in.Config)
			if err != nil {
				http.Error(w, "bad JSON: "+err.Error(), http.StatusBadRequest)
				return
			}
			req.Config = cfg
		}
	} else {
		// fetch() sends FormData as multipart/form-data. r.ParseForm() sets
		// r.Form to non-nil but empty for multipart bodies, so subsequent
		// r.FormValue() calls skip re-parsing. ParseMultipartForm internally
		// calls ParseForm first (populating r.Form from the URL query), then
		// parses the multipart body. For url-encoded bodies it returns
		// ErrNotMultipart but r.Form is still correctly populated.
		if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		cfg, err := configFromForm(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Name = strings.TrimSpace(r.FormValue("preset_name"))
		req.Config = cfg
	}
	if req.Name == "" {
		http.Error(w, "preset name required", http.StatusBadRequest)
		return
	}
	if isExampleName(req.Name) {
		http.Error(w, translate(langFromRequest(r), "tpl.example_locked"), http.StatusForbidden)
		return
	}
	if err := s.deps.Store.Save(req.Name, req.Config); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Trigger", "preset-saved")
		_, _ = fmt.Fprintf(w, `<span class="text-emerald-600">Saved preset "%s"</span>`, req.Name)
		return
	}
	writeJSON(w, map[string]string{"status": "ok", "name": req.Name})
}

func (s *Server) handleLoadConfig(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if e, ok := exampleForForm(name); ok {
		writeJSON(w, e.Config)
		return
	}
	cfg, err := s.deps.Store.Load(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	config.BlankAutomationUser(&cfg)
	// Used by JS "Import preset" feature to refill the form via fetch.
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(cfg)
}

func (s *Server) handleDeleteConfig(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if isExampleName(name) {
		http.Error(w, translate(langFromRequest(r), "tpl.example_locked"), http.StatusForbidden)
		return
	}
	if err := s.deps.Store.Delete(name); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Admin ------------------------------------------------------------------

// ps1RefPattern restricts the ref read from .pinned-version, so a corrupted
// file can never inject anything into the download URL.
var ps1RefPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,100}$`)

// ps1RawURL returns the GitHub raw URL of autodeploy.ps1 for the git ref the
// image was built from, read from <autodeployDir>/.pinned-version (written by
// the Dockerfile). A missing or invalid file (native installs) gives "main".
func ps1RawURL(autodeployDir string) (url, ref string) {
	ref = "main"
	if b, err := os.ReadFile(filepath.Join(autodeployDir, ".pinned-version")); err == nil {
		if v := strings.TrimSpace(string(b)); ps1RefPattern.MatchString(v) && !strings.Contains(v, "..") {
			ref = v
		}
	}
	return "https://raw.githubusercontent.com/BaptisteTellier/autodeploy/" + ref + "/autodeploy.ps1", ref
}

// handleAdmin renders the admin/settings page.
func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	bakedPS1 := filepath.Join(s.deps.AutodeployDir, "autodeploy.ps1")
	overridePS1 := filepath.Join(s.deps.DataDir, "autodeploy", "autodeploy.ps1")

	bakedVer := extractPS1Version(bakedPS1)
	_, ps1Ref := ps1RawURL(s.deps.AutodeployDir)

	overrideVer := ""
	overrideMod := ""
	overrideActive := false
	if info, err := os.Stat(overridePS1); err == nil {
		overrideActive = true
		overrideMod = info.ModTime().Format("2006-01-02 15:04:05")
		overrideVer = extractPS1Version(overridePS1)
	}

	settings := config.LoadSettings(s.deps.SettingsPath)

	s.render(w, r, "views/admin.html", map[string]any{
		"BakedPS1Version":    bakedVer,
		"OverridePS1Version": overrideVer,
		"OverrideModTime":    overrideMod,
		"OverrideActive":     overrideActive,
		"MaxHistory":         settings.MaxHistory,
		"PS1Ref":             ps1Ref,
	})
}

// handleAdminSettings saves the max_history setting and applies it live to both
// managers.
func (s *Server) handleAdminSettings(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
		return
	}

	current := config.LoadSettings(s.deps.SettingsPath)
	n := current.MaxHistory

	if raw := r.FormValue("max_history"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			if parsed < 1 {
				parsed = 1
			} else if parsed > 1000 {
				parsed = 1000
			}
			n = parsed
		}
	}

	updated := config.Settings{MaxHistory: n}
	if err := config.SaveSettings(s.deps.SettingsPath, updated); err != nil {
		http.Error(w, "save settings: "+err.Error(), http.StatusInternalServerError)
		return
	}

	s.deps.JobManager.SetKeepCompleted(n)
	if s.deps.DeployManager != nil {
		s.deps.DeployManager.SetKeepCompleted(n)
	}

	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

// handleAdminUpdatePS1 downloads the latest autodeploy.ps1 from GitHub and
// saves it to /data/autodeploy/autodeploy.ps1 (used by the runner as override).
func (s *Server) handleAdminUpdatePS1(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	client := &http.Client{Timeout: 30 * time.Second}
	rawURL, _ := ps1RawURL(s.deps.AutodeployDir)
	resp, err := client.Get(rawURL)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, translate(lang, "admin.err_download")+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeJSONError(w, http.StatusBadGateway, translate(lang, "admin.err_github")+resp.Status)
		return
	}

	dir := filepath.Join(s.deps.DataDir, "autodeploy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeJSONError(w, http.StatusInternalServerError, translate(lang, "admin.err_mkdir")+err.Error())
		return
	}
	dst := filepath.Join(dir, "autodeploy.ps1")
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, translate(lang, "admin.err_create")+err.Error())
		return
	}
	defer f.Close()
	n, err := io.Copy(f, resp.Body)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, translate(lang, "admin.err_write")+err.Error())
		return
	}
	_ = f.Close() // flush before reading version

	writePS1Result(w, lang, dst, n, "admin.msg_downloaded")
}

// handleAdminUploadPS1 accepts a user-supplied autodeploy.ps1 (e.g. from a fork)
// and saves it as the runtime override at /data/autodeploy/autodeploy.ps1.
// The destination filename is fixed, so the uploaded filename can't traverse.
func (s *Server) handleAdminUploadPS1(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20) // 5 MB — scripts are tiny
	if err := r.ParseMultipartForm(5 << 20); err != nil {
		writeJSONError(w, http.StatusBadRequest, translate(lang, "admin.err_multipart")+err.Error())
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, translate(lang, "admin.err_no_file")+err.Error())
		return
	}
	defer f.Close()

	if !strings.EqualFold(filepath.Ext(filepath.Base(hdr.Filename)), ".ps1") {
		writeJSONError(w, http.StatusBadRequest, translate(lang, "admin.err_ps1_only"))
		return
	}

	dir := filepath.Join(s.deps.DataDir, "autodeploy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeJSONError(w, http.StatusInternalServerError, translate(lang, "admin.err_mkdir")+err.Error())
		return
	}
	dst := filepath.Join(dir, "autodeploy.ps1")
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, translate(lang, "admin.err_create")+err.Error())
		return
	}
	n, err := io.Copy(out, f)
	if err != nil {
		_ = out.Close()
		writeJSONError(w, http.StatusInternalServerError, translate(lang, "admin.err_write")+err.Error())
		return
	}
	_ = out.Close() // flush before reading version

	writePS1Result(w, lang, dst, n, "admin.msg_imported")
}

// handleAdminResetPS1 deletes the runtime override so the baked-in script is used again.
func (s *Server) handleAdminResetPS1(w http.ResponseWriter, r *http.Request) {
	dst := filepath.Join(s.deps.DataDir, "autodeploy", "autodeploy.ps1")
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		http.Error(w, translate(langFromRequest(r), "admin.err_delete")+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Media managers (ISO source + output) --------------------------------

// MediaFile holds metadata about a file in a managed directory.
type MediaFile struct {
	Name    string
	Size    int64
	ModTime time.Time
}

func listDirInfo(dir string, exts []string) []MediaFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []MediaFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if len(exts) > 0 {
			match := false
			for _, ext := range exts {
				if strings.EqualFold(filepath.Ext(name), ext) {
					match = true
					break
				}
			}
			if !match {
				continue
			}
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		// Skip symlinks — they are runner staging artifacts, not real workspace files.
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		out = append(out, MediaFile{Name: name, Size: info.Size(), ModTime: info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// --- Workspace (all files in /data/iso) ---------------------------------

func (s *Server) handleMediaWorkspace(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "views/media_workspace.html", map[string]any{
		"Files": listDirInfo(filepath.Join(s.deps.DataDir, "iso"), nil), // all extensions
	})
}

func (s *Server) handleWorkspaceContent(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("name"))
	serveTextContent(w, filepath.Join(s.deps.DataDir, "iso", name))
}

func (s *Server) handleWorkspaceDownload(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("name"))
	serveFileDownload(w, r, filepath.Join(s.deps.DataDir, "iso", name), name)
}

// --- Output (per-job subfolders in /data/output) -----------------------

// jobConfigName is the config snapshot file stored in each job output folder.
// It is excluded from file counts, size totals, and file listings shown to users.
const jobConfigName = "job-config.json"

// OutputJobInfo holds metadata shown on the output index page.
type OutputJobInfo struct {
	JobID        string
	FriendlyName string // ApplianceType-Hostname[-OutputISO] or short UUID fallback
	ModTime      time.Time
	FileCount    int
	TotalSize    int64
	Seed         bool   // configuration disk (cloud-init seed) output
	SeedFile     string // <Hostname>_seed.iso
	Hostname     string // from the output's configuration ("" when unreadable)
	Appliance    string // ApplianceType (VSA, VIA, VIAHR, VIAiscsi)
}

// friendlyJobName builds a compact, human-readable label for a job output
// folder: "Hostname · Type · Net · MM-DD HH:MM" — the hostname segment is
// dropped when it merely repeats the appliance type (a common case), the
// network is DHCP or the static IP, and the build date (the folder's mtime)
// disambiguates repeated hostnames. Falls back to the short job id when the
// config can't be read. The raw OutputISO filename is deliberately NOT included
// (it was the main source of the old, redundant labels); the deploy summary
// card shows the ISO separately.
func friendlyJobName(jobDir, jobID string) string {
	short := jobID[:min(8, len(jobID))] + "…"
	raw, err := os.ReadFile(filepath.Join(jobDir, jobConfigName))
	if err != nil {
		return short
	}
	var meta struct {
		ApplianceType string `json:"ApplianceType"`
		Hostname      string `json:"Hostname"`
		UseDHCP       bool   `json:"UseDHCP"`
		StaticIP      string `json:"StaticIP"`
	}
	if json.Unmarshal(raw, &meta) != nil {
		return short
	}

	var parts []string
	if meta.Hostname != "" && !strings.EqualFold(meta.Hostname, meta.ApplianceType) {
		parts = append(parts, meta.Hostname)
	}
	if meta.ApplianceType != "" {
		parts = append(parts, meta.ApplianceType)
	}
	if meta.UseDHCP {
		parts = append(parts, "DHCP")
	} else if meta.StaticIP != "" {
		parts = append(parts, meta.StaticIP)
	}
	if fi, err := os.Stat(jobDir); err == nil && !fi.ModTime().IsZero() {
		parts = append(parts, fi.ModTime().Format("01-02 15:04"))
	}
	if len(parts) == 0 {
		return short
	}
	return strings.Join(parts, " · ")
}

func (s *Server) handleMediaOutput(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(s.deps.DataDir, "output")
	entries, _ := os.ReadDir(dir)
	var jobs []OutputJobInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, _ := e.Info()
		modTime := time.Time{}
		if info != nil {
			modTime = info.ModTime()
		}
		// Count files and total size, excluding the config snapshot.
		allFiles := listDirInfo(filepath.Join(dir, e.Name()), nil)
		var filtered []MediaFile
		for _, f := range allFiles {
			if isServableOutput(f.Name) {
				filtered = append(filtered, f)
			}
		}
		var total int64
		for _, f := range filtered {
			total += f.Size
		}
		jobDir := filepath.Join(dir, e.Name())
		ocfg, meth, _, _, seedFile, _ := loadOutputMeta(jobDir)
		jobs = append(jobs, OutputJobInfo{
			Hostname:     ocfg.Hostname,
			Appliance:    ocfg.ApplianceType,
			JobID:        e.Name(),
			FriendlyName: friendlyJobName(jobDir, e.Name()),
			ModTime:      modTime,
			FileCount:    len(filtered),
			TotalSize:    total,
			Seed:         meth == config.MethodSeed,
			SeedFile:     seedFile,
		})
	}
	// Sort newest first.
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ModTime.After(jobs[j].ModTime) })
	s.render(w, r, "views/media_output.html", map[string]any{
		"Jobs": jobs,
	})
}

// handleDeleteOutputJob removes an entire job output folder.
func (s *Server) handleDeleteOutputJob(w http.ResponseWriter, r *http.Request) {
	jobID := filepath.Base(r.PathValue("jobid"))
	dir := filepath.Join(s.deps.DataDir, "output", jobID)
	if err := os.RemoveAll(dir); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteOutputJobFile removes a single file from a job output folder.
func (s *Server) handleDeleteOutputJobFile(w http.ResponseWriter, r *http.Request) {
	jobID := filepath.Base(r.PathValue("jobid"))
	name := filepath.Base(r.PathValue("name"))
	path := filepath.Join(s.deps.DataDir, "output", jobID, name)
	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMediaOutputJob(w http.ResponseWriter, r *http.Request) {
	jobID := filepath.Base(r.PathValue("jobid"))
	dir := filepath.Join(s.deps.DataDir, "output", jobID)
	if _, err := os.Stat(dir); err != nil {
		http.NotFound(w, r)
		return
	}
	// Build file list excluding the config snapshot.
	allFiles := listDirInfo(dir, nil)
	var files []MediaFile
	for _, f := range allFiles {
		if isServableOutput(f.Name) {
			files = append(files, f)
		}
	}
	_, meth, _, _, seedFile, _ := loadOutputMeta(dir)
	s.render(w, r, "views/media_output_job.html", map[string]any{
		"Seed":         meth == config.MethodSeed,
		"SeedFile":     seedFile,
		"JobID":        jobID,
		"FriendlyName": friendlyJobName(dir, jobID),
		"Files":        files,
	})
}

func (s *Server) handleOutputJobContent(w http.ResponseWriter, r *http.Request) {
	jobID := filepath.Base(r.PathValue("jobid"))
	name := filepath.Base(r.PathValue("name"))
	// The config snapshot holds plaintext credentials; it is hidden from the
	// output listing and must not be retrievable by direct URL either.
	if !isServableOutput(name) {
		http.NotFound(w, r)
		return
	}
	serveTextContent(w, filepath.Join(s.deps.DataDir, "output", jobID, name))
}

func (s *Server) handleOutputJobDownload(w http.ResponseWriter, r *http.Request) {
	jobID := filepath.Base(r.PathValue("jobid"))
	name := filepath.Base(r.PathValue("name"))
	// The config snapshot holds plaintext credentials; hidden from the listing
	// and not downloadable by direct URL.
	if !isServableOutput(name) {
		http.NotFound(w, r)
		return
	}
	serveFileDownload(w, r, filepath.Join(s.deps.DataDir, "output", jobID, name), name)
}

// handleKickstart serves a deployment's kickstart .cfg over an UNAUTHENTICATED
// URL (GET /ks/{jobid}/{name}). A netbooting appliance (anaconda/GRUB
// inst.ks=...) cannot present a session cookie. The file holds clear-text
// secrets, so it is served only inside a window: while a remote-kickstart
// deployment that uses this job is pending or running, for ksGrace after it
// succeeds, or after an admin opened it by hand (see kswindow.go). Only *.cfg
// files are served, never the job-config snapshot.
func (s *Server) handleKickstart(w http.ResponseWriter, r *http.Request) {
	jobID := filepath.Base(r.PathValue("jobid"))
	name := filepath.Base(r.PathValue("name"))
	if name == jobConfigName || !strings.HasSuffix(strings.ToLower(name), ".cfg") {
		http.NotFound(w, r)
		return
	}
	if !s.ksAllowed(jobID, time.Now()) {
		log.Printf("ks refused %s/%s (no open window)", jobID, name)
		http.NotFound(w, r)
		return
	}
	log.Printf("ks served %s/%s", jobID, name)
	b, err := os.ReadFile(filepath.Join(s.deps.DataDir, "output", jobID, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}

// --- Shared helpers -----------------------------------------------------

// isServableOutput reports whether a build output file may be listed, viewed or
// downloaded: never the job-config.json snapshot (it holds clear-text secrets),
// and only the artefact types a build produces (.iso, .cfg, .log).
func isServableOutput(name string) bool {
	if name == jobConfigName {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".iso", ".cfg", ".log":
		return true
	}
	return false
}

// handleJobCancel cancels a pending or running build.
func (s *Server) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch err := s.deps.JobManager.Cancel(id); {
	case errors.Is(err, job.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, job.ErrFinished):
		http.Error(w, "job already finished", http.StatusConflict)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		http.Redirect(w, r, "/jobs/"+id, http.StatusSeeOther)
	}
}

// serveTextContent reads up to 1 MB of a text file and sends it as plain text.
func serveTextContent(w http.ResponseWriter, path string) {
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.Copy(w, io.LimitReader(f, 1<<20)) // 1 MB cap
}

// serveFileDownload sends a file as an attachment.
func serveFileDownload(w http.ResponseWriter, r *http.Request, path, name string) {
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "stat: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func (s *Server) handleMediaLicense(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "views/media_license.html", map[string]any{
		"Files": listDirInfo(filepath.Join(s.deps.DataDir, "license"), []string{".lic"}),
	})
}

func (s *Server) handleUploadLicense(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 10<<20) // 10 MB — licence files are tiny
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		http.Error(w, "bad multipart: "+err.Error(), http.StatusBadRequest)
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "no file field: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer f.Close()

	name := filepath.Base(hdr.Filename)
	if name == "" || name == "." {
		http.Error(w, "invalid filename", http.StatusBadRequest)
		return
	}
	if !strings.EqualFold(filepath.Ext(name), ".lic") {
		http.Error(w, "only .lic files are accepted", http.StatusBadRequest)
		return
	}
	dir := filepath.Join(s.deps.DataDir, "license")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		http.Error(w, "mkdir: "+err.Error(), http.StatusInternalServerError)
		return
	}
	dst := filepath.Join(dir, name)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		http.Error(w, "create: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer out.Close()
	if _, err := io.Copy(out, f); err != nil {
		http.Error(w, "write: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/media/license", http.StatusSeeOther)
}

func (s *Server) handleUploadWorkspace(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 25<<30) // 25 GB limit
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		http.Error(w, "bad multipart: "+err.Error(), http.StatusBadRequest)
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "no file field: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer f.Close()

	name := filepath.Base(hdr.Filename)
	if name == "" || name == "." {
		http.Error(w, "invalid filename", http.StatusBadRequest)
		return
	}
	if !strings.EqualFold(filepath.Ext(name), ".iso") {
		http.Error(w, "only .iso files are accepted", http.StatusBadRequest)
		return
	}
	dst := filepath.Join(s.deps.DataDir, "iso", name)
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		http.Error(w, "create: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer out.Close()
	if _, err := io.Copy(out, f); err != nil {
		http.Error(w, "write: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/media/workspace", http.StatusSeeOther)
}

func (s *Server) handleDeleteMediaFile(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	name := filepath.Base(r.PathValue("name"))

	var dir string
	switch kind {
	case "workspace":
		dir = filepath.Join(s.deps.DataDir, "iso")
	case "license":
		dir = filepath.Join(s.deps.DataDir, "license")
	default:
		http.Error(w, "unknown kind", http.StatusBadRequest)
		return
	}
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.Header.Get("HX-Request") != "" {
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/media/"+kind, http.StatusSeeOther)
}

func (s *Server) handleRenameMediaFile(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	oldName := filepath.Base(r.PathValue("name"))

	var dir string
	switch kind {
	case "workspace":
		dir = filepath.Join(s.deps.DataDir, "iso")
	case "license":
		dir = filepath.Join(s.deps.DataDir, "license")
	default:
		http.Error(w, "unknown kind", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(r.FormValue("new_name"))
	newName := filepath.Base(raw)
	if newName == "" || newName == "." || strings.Contains(raw, "..") {
		http.Error(w, "invalid new name", http.StatusBadRequest)
		return
	}
	// Renaming must not change the extension (the upload filters only accept
	// .iso and .lic), nor overwrite an existing file.
	if !strings.EqualFold(filepath.Ext(newName), filepath.Ext(oldName)) {
		http.Error(w, "the file extension cannot be changed", http.StatusBadRequest)
		return
	}
	if _, err := os.Stat(filepath.Join(dir, newName)); err == nil {
		http.Error(w, "a file with that name already exists", http.StatusConflict)
		return
	}
	if err := os.Rename(filepath.Join(dir, oldName), filepath.Join(dir, newName)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/media/"+kind, http.StatusSeeOther)
}

// --- Library (ISO/license/output inventory) ------------------------------

func (s *Server) handleListLibrary(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	var dir string
	var exts []string
	switch kind {
	case "iso":
		dir, exts = filepath.Join(s.deps.DataDir, "iso"), []string{".iso"}
	case "license":
		dir, exts = filepath.Join(s.deps.DataDir, "license"), []string{".lic"}
	case "output":
		dir, exts = filepath.Join(s.deps.DataDir, "output"), []string{".iso"}
	default:
		http.Error(w, "unknown library kind", http.StatusBadRequest)
		return
	}
	writeJSON(w, listDir(dir, exts))
}

// extractPS1Version reads the first 8 KB of a PowerShell script and returns
// the version string found on a ".VERSION x.y" line (PSScriptInfo block).
func extractPS1Version(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if len(data) > 8192 {
		data = data[:8192]
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(line), ".VERSION") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				return parts[1]
			}
		}
	}
	return ""
}

// --- Helpers ------------------------------------------------------------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// writeJSONError sends `{"ok":false,"error":msg}` with the given status.
func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg})
}

// writePS1Result reports a successful autodeploy.ps1 download/import: size,
// extracted version, timestamp and a translated message. verbKey is the i18n
// key of the past participle ("admin.msg_downloaded" / "admin.msg_imported").
func writePS1Result(w http.ResponseWriter, lang, dst string, n int64, verbKey string) {
	ver := extractPS1Version(dst)
	label := "autodeploy.ps1"
	if ver != "" {
		label = "autodeploy.ps1 v" + ver
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":         true,
		"bytes":      n,
		"version":    ver,
		"updated_at": time.Now().Format("2006-01-02 15:04:05"),
		"message":    fmt.Sprintf("%s %s (%.1f KB)", label, translate(lang, verbKey), float64(n)/1024),
	})
}

func listDir(dir string, exts []string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if len(exts) > 0 {
			match := false
			for _, ext := range exts {
				if strings.EqualFold(filepath.Ext(e.Name()), ext) {
					match = true
					break
				}
			}
			if !match {
				continue
			}
		}
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func presetListOrEmpty(s *config.Store) []config.PresetInfo {
	items, _ := s.List()
	if items == nil {
		return []config.PresetInfo{}
	}
	return items
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, name string, data any) {
	lang := langFromRequest(r)
	// Inject build identity + active language into every page so the layout
	// can show which image is running and highlight the flag, without each
	// handler having to set these.
	if m, ok := data.(map[string]any); ok {
		m["Version"] = s.deps.Version
		m["Commit"] = s.deps.Commit
		m["BuildDate"] = s.deps.BuildDate
		m["Lang"] = lang
		s.addSeedGate(m, lang)
		m["Path"] = r.URL.Path
		m["PathRoot"] = "/" + strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)[0]
		p := r.URL.Path
		var ns string
		switch {
		case p == "/" || p == "":
			ns = "dashboard"
		case p == "/new":
			ns = "newjob"
		case p == "/wizard":
			ns = "wizard"
		// Order matters: "/deployments" must be tested before the "/deploy"
		// prefix, and detail pages belong to their history section.
		case strings.HasPrefix(p, "/deployments"), strings.HasPrefix(p, "/deploy/"):
			ns = "deployments"
		case strings.HasPrefix(p, "/deploy"):
			ns = "deploy"
		case strings.HasPrefix(p, "/builds"), strings.HasPrefix(p, "/jobs"):
			ns = "builds"
		case strings.HasPrefix(p, "/media/workspace"):
			ns = "workspace"
		case strings.HasPrefix(p, "/media/output"):
			ns = "output"
		case strings.HasPrefix(p, "/media/license"):
			ns = "license"
		case strings.HasPrefix(p, "/library/templates"):
			ns = "templates"
		case strings.HasPrefix(p, "/library/connections"):
			ns = "connections"
		case strings.HasPrefix(p, "/admin"):
			ns = "admin"
		case strings.HasPrefix(p, "/account"):
			ns = "account"
		case strings.HasPrefix(p, "/craft-api"):
			ns = "craftapi"
		}
		m["NavSection"] = ns
		// Detail pages show "History > short id" in the breadcrumb.
		if id := r.PathValue("id"); id != "" {
			switch {
			case strings.HasPrefix(p, "/jobs/"):
				m["CrumbParent"], m["CrumbParentURL"] = "shell.nav.builds", "/builds"
			case strings.HasPrefix(p, "/deploy/"):
				m["CrumbParent"], m["CrumbParentURL"] = "shell.nav.deployments", "/deployments"
			}
			if _, set := m["CrumbParent"]; set {
				if len(id) > 8 {
					id = id[:8]
				}
				m["CrumbID"] = id
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	set, ok := s.templates[lang]
	if !ok {
		set = s.templates[defaultLang]
	}
	t, ok := set[name]
	if !ok {
		http.Error(w, "template not found: "+name, http.StatusInternalServerError)
		return
	}
	if err := t.ExecuteTemplate(w, "layout.html", data); err != nil {
		_, _ = io.WriteString(w, "<pre>template error: "+err.Error()+"</pre>")
	}
}

// handleSetLang persists the chosen language in a cookie and redirects the
// visitor back to the page they came from (same-origin only).
func (s *Server) handleSetLang(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !isSupportedLang(code) {
		code = defaultLang
	}
	http.SetCookie(w, &http.Cookie{
		Name:     langCookie,
		Value:    code,
		Path:     "/",
		MaxAge:   int((365 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	// Redirect back to the referring page, but only if it's a relative path or
	// points at our own host — never an attacker-controlled absolute URL.
	dest := "/"
	if ref := r.Referer(); ref != "" {
		if u, err := url.Parse(ref); err == nil && (u.Host == "" || u.Host == r.Host) {
			dest = u.RequestURI()
		}
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}
