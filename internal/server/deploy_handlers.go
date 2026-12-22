package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
	"github.com/BaptisteTellier/autodeploy-web/internal/topology"
	"github.com/BaptisteTellier/autodeploy-web/internal/veeam"
	"github.com/BaptisteTellier/autodeploy-web/internal/wiring"
)

// kindView feeds the topology picker: a catalog Kind plus its ordered role labels.
type kindView struct {
	Kind       string   `json:"kind"`
	Roles      []string `json:"roles"`
	Label      string   `json:"label"`      // human-readable display name for the <option>
	Standalone bool     `json:"standalone"` // true → no VSA, needs Target VBR
}

func roleLabel(s topology.NodeSpec) string {
	label := string(s.Role)
	if s.HA {
		label += " (HA)"
	}
	return label
}

// kindDisplayLabel returns a human-readable label for the topology kind using the
// i18n key "deploy.kind_<kind>" when present, falling back to the raw kind string.
func kindDisplayLabel(lang string, k topology.Kind) string {
	key := "deploy.kind_" + string(k)
	v := translate(lang, key)
	if v == key {
		// No i18n entry — fall back to the kind string itself.
		return string(k)
	}
	return v
}

// catalogViews builds the kind→roles catalog for the deploy form.
func catalogViews(lang string) []kindView {
	out := make([]kindView, 0, len(topology.AllKinds()))
	for _, k := range topology.AllKinds() {
		var roles []string
		for _, s := range topology.Catalog(k) {
			roles = append(roles, roleLabel(s))
		}
		out = append(out, kindView{
			Kind:       string(k),
			Roles:      roles,
			Label:      kindDisplayLabel(lang, k),
			Standalone: k.IsStandalone(),
		})
	}
	return out
}

// outputSummary describes a built output folder for the picker + summary card.
type outputSummary struct {
	JobID    string `json:"job_id"`
	Name     string `json:"name"`
	ISOFile  string `json:"iso_file"`
	CfgFile  string `json:"cfg_file"`
	Seed     bool   `json:"seed"`      // configuration disk output (cloud-init seed)
	SeedFile string `json:"seed_file"` // <Hostname>_seed.iso
	// HMC is true when the output carries the autodeploy-api user (a Host
	// Management API key), so the deploy form offers the host settings.
	HMC bool `json:"hmc,omitempty"`
	// TZ is the build Timezone of a seed output: the default of the deploy
	// form's host settings timezone.
	TZ string `json:"tz,omitempty"`
	// LiveIn is the short id of a deployment where this seed output is still live
	// ("" = none). The form warns about it; it does not block the launch.
	LiveIn      string `json:"live_in,omitempty"`
	Appliance   string `json:"appliance"`
	Hostname    string `json:"hostname"`
	Network     string `json:"network"`
	MFAAdmin    bool   `json:"mfa_admin"`
	SOEnabled   bool   `json:"so_enabled"`
	HA          bool   `json:"ha"`
	Disks       string `json:"disks"`
	SingleDisk  bool   `json:"single_disk"`
	GrubTimeout int    `json:"grub_timeout"` // GRUB menu timeout (s) baked into the ISO/cfg at build time
	Gateway     string `json:"gateway"`
	Netmask     string `json:"netmask"`
	// LicenseBaked is true when the output was built with a license baked into
	// its config (LicenseVBRTune + LicenseFile). In remote-kickstart deploys the
	// .lic cannot ride inside the ISO, so a baked-in license reference can break
	// the unattended install — surfaced as a warning in the deploy form.
	LicenseBaked bool `json:"license_baked"`
}

// Minimum per-role disk sizes (GiB). The user may request larger, never smaller.
const (
	minVSADiskGiB = 256
	minVIADiskGiB = 128
)

// buildNodeDisks assembles the per-node disk list. Disk COUNT is fixed by role
// (VSA 2, VIA 2, VIA single-disk 1); SIZE comes from the caller's per-disk
// values, floored at the role minimum.
func buildNodeDisks(c config.Config, sizes []int) []int {
	minSize := minVIADiskGiB
	count := 2
	if c.ApplianceType == "VSA" {
		minSize = minVSADiskGiB
	} else if c.VIASingleDisk {
		count = 1
	}
	result := make([]int, count)
	for i := range result {
		s := minSize
		if i < len(sizes) && sizes[i] > s {
			s = sizes[i]
		}
		result[i] = s
	}
	return result
}

func disksLabel(d []int) string {
	if len(d) == 0 {
		return "—"
	}
	return fmt.Sprintf("%d × %d GB", len(d), d[0])
}

// loadOutputConfig reads an output folder's job-config.json and locates its
// ISO and kickstart .cfg files (either may be absent depending on the job mode).
// For a seed output isoFile is empty: its only ISO is the configuration disk,
// see loadOutputMeta.
func loadOutputConfig(dir string) (cfg config.Config, isoFile, cfgFile string, ok bool) {
	cfg, _, isoFile, cfgFile, _, ok = loadOutputMeta(dir)
	return cfg, isoFile, cfgFile, ok
}

// loadOutputMeta is loadOutputConfig plus the install method and the seed file.
// A seed output returns isoFile = "" and seedFile = cfg.SeedISO (reduced to a
// bare name), and is never given to the classic or kickstart deploy path.
func loadOutputMeta(dir string) (cfg config.Config, m config.Method, isoFile, cfgFile, seedFile string, ok bool) {
	raw, err := os.ReadFile(filepath.Join(dir, jobConfigName))
	if err != nil {
		return config.Config{}, 0, "", "", "", false
	}
	cfg, err = config.DecodeDetected(raw)
	if err != nil {
		return config.Config{}, 0, "", "", "", false
	}
	m = cfg.Method()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return config.Config{}, 0, "", "", "", false
	}
	if m == config.MethodSeed {
		seedFile = filepath.Base(cfg.SeedISO)
		if seedFile == "." || strings.ToLower(filepath.Ext(seedFile)) != ".iso" {
			seedFile = ""
		} else if _, err := os.Stat(filepath.Join(dir, seedFile)); err != nil {
			seedFile = "" // the file was deleted from the output page
		}
		return cfg, m, "", "", seedFile, true
	}
	// VSA kickstart is always vbr-ks.cfg; all VIA variants (VIA/VIAHR/VIAiscsi) use proxy-ks.cfg.
	wantCfg := map[string]string{
		"VSA":      "vbr-ks.cfg",
		"VIA":      "proxy-ks.cfg",
		"VIAHR":    "proxy-ks.cfg",
		"VIAiscsi": "proxy-ks.cfg",
	}[cfg.ApplianceType]
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".iso":
			if isoFile == "" {
				isoFile = e.Name()
			}
		case ".cfg":
			name := e.Name()
			if wantCfg != "" {
				if strings.EqualFold(name, wantCfg) {
					cfgFile = name // exact match — stop looking
				}
			} else if cfgFile == "" && !strings.HasPrefix(strings.ToLower(name), "grub") {
				cfgFile = name // fallback for unknown appliance types
			}
		}
	}
	return cfg, m, isoFile, cfgFile, "", true
}

// listOutputs returns every output folder that has a config and an ISO, a
// kickstart .cfg or a seed file.
func (s *Server) listOutputs() []outputSummary {
	base := filepath.Join(s.deps.DataDir, "output")
	entries, _ := os.ReadDir(base)
	var out []outputSummary
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(base, e.Name())
		c, m, iso, cfgFile, seedFile, ok := loadOutputMeta(dir)
		if !ok || (iso == "" && cfgFile == "" && seedFile == "") {
			continue // needs an ISO (classic), a .cfg (kickstart) or a seed disk
		}
		net := "DHCP"
		var gw, mask string
		if !c.UseDHCP {
			net = c.StaticIP
			gw = c.Gateway
			mask = c.Subnet
		}
		out = append(out, outputSummary{
			JobID:        e.Name(),
			Name:         friendlyJobName(dir, e.Name()),
			ISOFile:      iso,
			CfgFile:      cfgFile,
			Seed:         m == config.MethodSeed,
			SeedFile:     seedFile,
			HMC:          m == config.MethodSeed && config.AutomationOf(c).On,
			TZ:           seedTZ(m, c),
			Appliance:    c.ApplianceType,
			Hostname:     c.Hostname,
			Network:      net,
			MFAAdmin:     bool(c.VeeamAdminIsMfaEnabled),
			SOEnabled:    bool(c.VeeamSoIsEnabled),
			HA:           c.HighAvailabilityEnabled,
			Disks:        disksLabel(buildNodeDisks(c, nil)),
			SingleDisk:   c.VIASingleDisk,
			GrubTimeout:  c.GrubTimeout,
			LicenseBaked: c.LicenseVBRTune && c.LicenseFile != "",
			Gateway:      gw,
			Netmask:      mask,
		})
	}
	return out
}

// handleDeployPage renders the launch form + recent deployments. When the
// ?copy=<id> query parameter is present and resolves to a known deployment,
// the form's prefill JSON is injected so the JS can restore all non-secret
// field values.
func (s *Server) handleDeployPage(w http.ResponseWriter, r *http.Request) {
	var deployments []deploy.View
	if s.deps.DeployManager != nil {
		deployments = s.deps.DeployManager.List()
	}
	outputs := s.listOutputs()
	if s.deps.DeployManager != nil {
		users := s.deps.DeployManager.SeedOutputUsers()
		for i := range outputs {
			if id := users[outputs[i].JobID]; id != "" {
				outputs[i].LiveIn = id[:min(8, len(id))]
			}
		}
	}
	// A nil slice marshals to `null`, and the form does OUTPUTS.map(...) without a
	// guard — so on a fresh install with no ISO built yet, the whole Alpine
	// component threw on load and the Deploy page rendered dead: no dropdowns, no
	// plan, no pre-flight. Marshal an empty array instead.
	if outputs == nil {
		outputs = []outputSummary{}
	}
	outputsJSON, _ := json.Marshal(outputs)

	// Build the prefill payload from either ?copy=<deployment-id> (a past run)
	// or ?preset=<name> (a saved deploy template). Both feed the same
	// DEPLOY_PREFILL mechanism in the form.
	prefillJSON := template.JS("null") //nolint:gosec
	presetName := ""
	if copyID := r.URL.Query().Get("copy"); copyID != "" && s.deps.DeployManager != nil {
		if d, ok := s.deps.DeployManager.Get(copyID); ok {
			if b, err := json.Marshal(d.View().Form); err == nil {
				prefillJSON = template.JS(b) //nolint:gosec — JSON of our own struct, rendered in a <script> JSON context
			}
		}
	} else if pn := strings.TrimSpace(r.URL.Query().Get("preset")); pn != "" && s.deps.DeployPresets != nil {
		if snap, err := s.deps.DeployPresets.Load(pn); err == nil {
			if b, err := json.Marshal(snap); err == nil {
				prefillJSON = template.JS(b) //nolint:gosec — JSON of our own struct, rendered in a <script> JSON context
				presetName = pn
			}
		}
	}

	// ?output=<build id> ("Deploy this"): preselect the smallest topology that
	// holds this appliance and put the output on that role's first slot.
	outputID := strings.TrimSpace(r.URL.Query().Get("output"))
	outputBanner := ""
	outputLabel := outputDisplayLabel(outputs, outputID)
	if outputID != "" && prefillJSON == "null" {
		if snap, ok := outputPrefill(outputs, outputID); ok {
			if b, err := json.Marshal(snap); err == nil {
				prefillJSON = template.JS(b) //nolint:gosec — JSON of our own struct, rendered in a <script> JSON context
			}
		} else {
			outputBanner = "unknown"
		}
	}

	var presets []deploy.PresetInfo
	if s.deps.DeployPresets != nil {
		presets, _ = s.deps.DeployPresets.List()
	}

	// "Start from": the five most recent deployments and built media.
	recentDeps := deployments
	if len(recentDeps) > 5 {
		recentDeps = recentDeps[:5]
	}

	connsB, _ := json.Marshal(s.listConnections())
	connsJSON := template.JS(connsB) //nolint:gosec — JSON of our own structs (no passwords), rendered in a <script> JSON context
	specsJSON, _ := json.Marshal(connSpecsJS())

	lang := langFromRequest(r)
	s.render(w, r, "views/deploy.html", map[string]any{
		"OutputID":         outputID,
		"OutputBanner":     outputBanner,
		"OutputLabel":      outputLabel,
		"RecentDeps":       recentDeps,
		"RecentOutputs":    s.recentOutputs(outputs, 5),
		"Kinds":            catalogViews(lang),
		"Outputs":          outputs,
		"HMCTimezones":     hmcTimezones(),
		"OutputsJSON":      template.JS(outputsJSON), //nolint:gosec — JSON of our own structs, rendered in a <script> JSON context
		"Deployments":      deployments,
		"WorkspaceISOs":    originalISOs(filepath.Join(s.deps.DataDir, "iso")),
		"LicenseFiles":     listDir(filepath.Join(s.deps.DataDir, "license"), []string{".lic"}),
		"KSBaseURL":        "http://" + r.Host,
		"PrefillJSON":      prefillJSON,
		"DeployPresets":    presets,
		"PresetName":       presetName,
		"SeedProviders":    seedProvidersJS(),
		"Connections":      connsJSON,
		"ConnSpecs":        template.JS(specsJSON), //nolint:gosec — JSON of our own structs, rendered in a <script> JSON context
		"ConnSelect":       strings.TrimSpace(r.URL.Query().Get("connection")),
		"CanSavePasswords": s.deps.Connections.CanSavePasswords(),
	})
}

// outputPrefill builds the deploy-form prefill for "Deploy this": the kind is
// vsa, vsa+proxy or vsa+hr from the output's appliance type (never a standalone
// kind, which needs a target VBR), and the output goes on the first slot of its
// role. ok is false for an unknown or unfinished build (listOutputs only lists
// finished ones).
func outputPrefill(outputs []outputSummary, id string) (deploy.FormSnapshot, bool) {
	for _, o := range outputs {
		if o.JobID != id {
			continue
		}
		kind, role := topology.KindVSA, topology.RoleVSA
		switch o.Appliance {
		case "VIA", "VIAiscsi":
			kind, role = topology.KindVSAProxy, topology.RoleVIAProxy
		case "VIAHR":
			kind, role = topology.KindVSAHR, topology.RoleVIAHR
		}
		specs := topology.Catalog(kind)
		nodes := make([]string, len(specs))
		for i, sp := range specs {
			if sp.Role == role {
				nodes[i] = id
				break
			}
		}
		return deploy.FormSnapshot{
			Kind:        string(kind),
			NodeOutputs: nodes,
			Text:        map[string]string{},
			Checks:      map[string]bool{},
		}, true
	}
	return deploy.FormSnapshot{}, false
}

// outputDisplayLabel names a build the way users recognise it:
// "<appliance> - <hostname> - <ip or DHCP>", skipping empty parts.
// Falls back to the short build id when the output is unknown.
func outputDisplayLabel(outputs []outputSummary, id string) string {
	for _, o := range outputs {
		if o.JobID != id {
			continue
		}
		var parts []string
		for _, p := range []string{o.Appliance, o.Hostname, o.Network} {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " - ")
		}
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// recentOutputs returns up to n built media, most recent first (by the
// modification time of the build folder).
func (s *Server) recentOutputs(outputs []outputSummary, n int) []outputSummary {
	type dated struct {
		o outputSummary
		t time.Time
	}
	list := make([]dated, 0, len(outputs))
	for _, o := range outputs {
		var t time.Time
		if fi, err := os.Stat(filepath.Join(s.deps.DataDir, "output", o.JobID)); err == nil {
			t = fi.ModTime()
		}
		list = append(list, dated{o, t})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].t.After(list[j].t) })
	out := make([]outputSummary, 0, n)
	for i := 0; i < len(list) && i < n; i++ {
		out = append(out, list[i].o)
	}
	return out
}

// seedProvidersJS lists the providers that can deploy configuration disks, as a
// JS array literal for the deploy form (the JS twin of hypervisor.SupportsSeed).
func seedProvidersJS() template.JS {
	list := []string{}
	for _, p := range []hypervisor.Provider{
		hypervisor.ProviderProxmox, hypervisor.ProviderVSphere, hypervisor.ProviderHyperV,
		hypervisor.ProviderNutanix, hypervisor.ProviderXCPng, hypervisor.ProviderWorkstation,
	} {
		if hypervisor.SupportsSeed(p) {
			list = append(list, string(p))
		}
	}
	b, _ := json.Marshal(list)
	return template.JS(b) //nolint:gosec — JSON of constant provider names
}

// handleListDeployPresets returns the saved deploy templates as JSON.
func (s *Server) handleListDeployPresets(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployPresets == nil {
		http.NotFound(w, r)
		return
	}
	items, err := s.deps.DeployPresets.List()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, items)
}

// handleSaveDeployPreset saves the submitted deploy form as a named template.
// It builds the same non-secret FormSnapshot a launch would (deployFormSnapshot),
// so secrets (passwords / keys) are never persisted.
func (s *Server) handleSaveDeployPreset(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.deps.DeployPresets == nil {
		http.Error(w, translate(lang, "deploy.err_unavailable"), http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.FormValue("preset_name"))
	if name == "" {
		http.Error(w, translate(lang, "deploy.tpl_name_required"), http.StatusBadRequest)
		return
	}
	specs := topology.Catalog(topology.Kind(r.FormValue("kind")))
	nodeCount := atoiDefault(r.FormValue("node_count"), len(specs))
	if nodeCount < len(specs) {
		nodeCount = len(specs)
	}
	if err := s.deps.DeployPresets.Save(name, deployFormSnapshot(r, nodeCount)); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"status": "ok", "name": name})
}

// handleDeleteDeployPreset removes a saved deploy template.
func (s *Server) handleDeleteDeployPreset(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployPresets == nil {
		http.NotFound(w, r)
		return
	}
	if err := s.deps.DeployPresets.Delete(r.PathValue("name")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeployDetail renders one deployment's progress + live log.
func (s *Server) handleDeployDetail(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	d, ok := s.deps.DeployManager.Get(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	view := d.View()
	s.render(w, r, "views/deploy_detail.html", map[string]any{
		"Deployment":   view,
		"TabState":     fmt.Sprint(view.State),
		"TabTitle":     view.Kind,
		"StageLabels":  stageLabels(langFromRequest(r)),
		"Lines":        d.Snapshot(),
		"SwaggerURL":   deploySwaggerURL(view),
		"ApplianceURL": deployApplianceURL(view),
		"Wiring":       view.HasWirer && view.HasHV, // stage chips: live runs only
		"Reconnect":    s.reconnectFor(r, view),
	})
}

// handleDeployViewJSON returns a deployment as JSON for API clients (for example
// the autodeploy-vspc plugin, which drives this server without its pages): the
// view, the computed flags the page uses, the wiring stages reached and the
// buffered log. Node status events are live-only on the SSE stream, so this is
// the way to read node steps, VM ids and IPs after the fact. Nothing secret:
// the log is scrubbed and the form snapshot holds no password.
func (s *Server) handleDeployViewJSON(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	d, ok := s.deps.DeployManager.Get(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	view := d.View()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, struct {
		Deployment deploy.View `json:"deployment"`
		Seed       bool        `json:"seed"`
		HasHV      bool        `json:"has_hv"`
		WireStages []string    `json:"wire_stages"`
		LastLineAt time.Time   `json:"last_line_at,omitempty"`
		Lines      []string    `json:"lines"`
	}{view, view.Seed, view.HasHV, view.WireStages, view.LastLineAt, d.Snapshot()})
}

// deployApplianceURL returns the web console URL of the deployment's first VSA
// node, or "" when no VSA node IP is known.
func deployApplianceURL(v deploy.View) string {
	for _, n := range v.Nodes {
		if strings.HasPrefix(n.Role, "VSA") && n.IP != "" {
			return "https://" + n.IP + "/"
		}
	}
	return ""
}

// deploySwaggerURL returns the VBR REST Swagger-UI URL for a deployment's VSA
// node, or "" when no VSA node IP is known (e.g. add-to-existing-VBR mode). The
// browser opens it directly, so the VSA must be LAN-reachable from the client.
func deploySwaggerURL(v deploy.View) string {
	for _, n := range v.Nodes {
		if strings.HasPrefix(n.Role, "VSA") && n.IP != "" {
			return "https://" + n.IP + ":9419/swagger/index.html"
		}
	}
	return ""
}

// handleDeployStream streams a deployment's log over SSE (mirrors handleJobStream).
func (s *Server) handleDeployStream(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	d, ok := s.deps.DeployManager.Get(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	hist, ch, cancel := d.Subscribe(256)
	defer cancel()
	for _, line := range hist {
		writeDeployLine(w, line)
	}
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case line, ok := <-ch:
			if !ok {
				writeSSE(w, "state", string(d.View().State))
				flusher.Flush()
				return
			}
			writeDeployLine(w, line)
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": keep-alive\n\n")
			flusher.Flush()
		case <-d.Done():
			writeSSE(w, "state", string(d.View().State))
			flusher.Flush()
			return
		}
	}
}

// writeDeployLine routes a deployment log line to the right SSE event: a
// structured upload-progress event ("progress", data "<node>:<pct>") or a plain
// "log" line. Progress events drive the per-node upload bar without cluttering
// the text log.
func writeDeployLine(w http.ResponseWriter, line string) {
	if payload, ok := deploy.ParseNodeStatusLine(line); ok {
		writeSSE(w, "node", payload)
		return
	}
	if node, pct, ok := deploy.ParseProgressLine(line); ok {
		writeSSE(w, "progress", fmt.Sprintf("%d:%d", node, pct))
		return
	}
	if name, ok := deploy.ParseStageLine(line); ok {
		b, _ := json.Marshal(map[string]string{"name": name})
		writeSSE(w, "stage", string(b))
		return
	}
	writeSSE(w, "log", line)
}

// ksParams carries the remote-kickstart settings of one deployment request.
type ksParams struct {
	enabled bool
	baseURL string // autodeploy-web base URL reachable from the appliances
	vsaISO  string // original VSA ISO filename (in /data/iso and/or the library)
	viaISO  string // original VIA ISO filename
}

// resolveOutputNode turns a chosen output folder (jobid) + slot role into a
// deploy node. Classic mode points at the prebuilt customised ISO; kickstart
// mode points at the output's .cfg (served over /content) plus the original
// role ISO. diskSizes holds per-disk GiB values requested by the user; count
// and minimums are enforced by buildNodeDisks. The loaded config is also
// returned (the wiring step reads the VSA admin password from it).
func (s *Server) resolveOutputNode(jobid, role string, diskSizes []int, ks ksParams, bootCmd string) (deploy.NodeDeploy, config.Config, error) {
	jobid = filepath.Base(jobid)
	dir := filepath.Join(s.deps.DataDir, "output", jobid)
	c, m, iso, cfgFile, seedFile, ok := loadOutputMeta(dir)
	if !ok {
		return deploy.NodeDeploy{}, config.Config{}, fmt.Errorf("output %q: missing config", jobid)
	}
	if m == config.MethodSeed {
		return s.resolveSeedNode(jobid, dir, role, diskSizes, ks, c, seedFile)
	}
	name := c.Hostname
	if name == "" {
		name = jobid[:min(8, len(jobid))]
	}
	// IP is left empty for DHCP outputs so the deploy step resolves the real
	// address from the hypervisor guest agent (GetVMIP) before wiring. Using the
	// config's leftover StaticIP here would make DHCP nodes collide on a stale IP.
	ip := ""
	var gw, netmask string
	if !c.UseDHCP {
		ip = c.StaticIP
		gw = c.Gateway
		netmask = c.Subnet
	}
	node := deploy.NodeDeploy{
		Name:        name,
		Role:        role,
		Disks:       buildNodeDisks(c, diskSizes),
		IP:          ip,
		Gateway:     gw,
		Netmask:     netmask,
		PairingCode: wiring.DefaultPairingCode,
		DHCP:        c.UseDHCP,
	}

	if ks.enabled {
		if cfgFile == "" {
			return deploy.NodeDeploy{}, config.Config{}, fmt.Errorf("output %q: no .cfg kickstart file (build with CleanupCFGFiles off or CFG-only)", jobid)
		}
		baseISO := ks.viaISO
		if strings.HasPrefix(role, "VSA") {
			baseISO = ks.vsaISO
		}
		if baseISO == "" {
			return deploy.NodeDeploy{}, config.Config{}, fmt.Errorf("no base ISO selected for role %s", role)
		}
		node.KSUrl = strings.TrimRight(ks.baseURL, "/") + "/ks/" + jobid + "/" + cfgFile
		node.BaseISOPath = filepath.Join(s.deps.DataDir, "iso", filepath.Base(baseISO))
		node.SingleDisk = c.VIASingleDisk
		node.BootCommand = strings.TrimSpace(bootCmd) // "" => role default typed at GRUB
		return node, c, nil
	}

	if iso == "" {
		return deploy.NodeDeploy{}, config.Config{}, fmt.Errorf("output %q: no ISO file found", jobid)
	}
	node.ISOPath = filepath.Join(dir, iso)
	return node, c, nil
}

// resolveSeedNode builds the deploy node of a configuration-disk (seed) output.
// The installer is the original Veeam ISO picked in the form (vsa_base_iso /
// via_base_iso, used whether or not remote kickstart is ticked) and the seed is
// the output's <Hostname>_seed.iso. Deploying offers "install" only (D7).
func (s *Server) resolveSeedNode(jobid, dir, role string, diskSizes []int, ks ksParams, c config.Config, seedFile string) (deploy.NodeDeploy, config.Config, error) {
	if c.InstallMode != "install" {
		return deploy.NodeDeploy{}, config.Config{}, fmt.Errorf("output %q: only configuration disks built with the install mode can be deployed (this one is %q)", jobid, c.InstallMode)
	}
	if seedFile == "" {
		return deploy.NodeDeploy{}, config.Config{}, fmt.Errorf("output %q: the configuration disk file is missing", jobid)
	}
	baseISO := ks.viaISO
	if strings.HasPrefix(role, "VSA") {
		baseISO = ks.vsaISO
	}
	if baseISO == "" {
		return deploy.NodeDeploy{}, config.Config{}, fmt.Errorf("no base ISO selected for role %s", role)
	}
	name := c.Hostname
	if name == "" {
		name = jobid[:min(8, len(jobid))]
	}
	// As for the other methods: DHCP nodes get their address from the hypervisor.
	ip := ""
	var gw, netmask string
	if !c.UseDHCP {
		ip = c.StaticIP
		gw = c.Gateway
		netmask = c.Subnet
	}
	return deploy.NodeDeploy{
		Name:        name,
		Role:        role,
		Disks:       buildNodeDisks(c, diskSizes),
		IP:          ip,
		Gateway:     gw,
		Netmask:     netmask,
		PairingCode: wiring.DefaultPairingCode,
		DHCP:        c.UseDHCP,
		Seed:        true,
		SeedPath:    filepath.Join(dir, seedFile),
		BaseISOPath: filepath.Join(s.deps.DataDir, "iso", filepath.Base(baseISO)),
		MAC:         c.MacAddress,
		IfName:      c.InterfaceName,
		OutputID:    jobid,
		SingleDisk:  c.VIASingleDisk,
	}, c, nil
}

// originalISOs lists the ORIGINAL Veeam ISOs in dir, excluding customised builds
// (those carry "_customized" in the name). Remote kickstart must always boot an
// unmodified appliance ISO and inject the kickstart over HTTP — never a
// pre-customised ISO.
func originalISOs(dir string) []string {
	all := listDir(dir, []string{".iso"})
	out := make([]string, 0, len(all))
	for _, name := range all {
		if strings.Contains(strings.ToLower(name), "_customized") {
			continue
		}
		out = append(out, name)
	}
	return out
}

// buildHypervisor constructs the Hypervisor implementation for the selected
// provider, reading that provider's connection fields from the form. Each
// provider namespaces its inputs (pve_*, vs_*, hv_*, nx_*, xen_*) so the form
// can carry all field sets and submit only the active one.
func buildHypervisor(provider hypervisor.Provider, r *http.Request) (hypervisor.Hypervisor, error) {
	get := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	switch provider {
	case hypervisor.ProviderVSphere:
		return hypervisor.NewVSphere(hypervisor.VSphereConfig{
			URL:          get("vs_url"),
			Username:     get("vs_user"),
			Password:     r.FormValue("vs_password"),
			Insecure:     r.FormValue("vs_insecure") != "",
			Datacenter:   get("vs_datacenter"),
			Cluster:      get("vs_cluster"),
			ResourcePool: get("vs_resource_pool"),
			Datastore:    get("vs_datastore"),
			ISODatastore: get("vs_iso_datastore"),
			Network:      get("vs_network"),
			Folder:       get("vs_folder"),
		})
	case hypervisor.ProviderHyperV:
		return hypervisor.NewHyperV(hypervisor.HyperVConfig{
			Host:       get("hv_host"),
			Port:       atoiDefault(r.FormValue("hv_port"), 0),
			Username:   get("hv_user"),
			Password:   r.FormValue("hv_password"),
			HTTPS:      r.FormValue("hv_https") != "",
			Insecure:   r.FormValue("hv_insecure") != "",
			SwitchName: get("hv_switch"),
			VMPath:     get("hv_vm_path"),
			ISOPath:    get("hv_iso_path"),
		})
	case hypervisor.ProviderWorkstation:
		return hypervisor.NewWorkstation(hypervisor.WorkstationConfig{
			Host:        get("ws_host"),
			Port:        atoiDefault(r.FormValue("ws_port"), 0),
			Username:    get("ws_user"),
			Password:    r.FormValue("ws_password"),
			HTTPS:       r.FormValue("ws_https") != "",
			Insecure:    r.FormValue("ws_insecure") != "",
			InstallDir:  get("ws_install_dir"),
			VMBaseDir:   get("ws_vm_dir"),
			ISODir:      get("ws_iso_dir"),
			VNet:        get("ws_vnet"),
			VNCHost:     get("ws_vnc_host"),
			VNCPortBase: atoiDefault(r.FormValue("ws_vnc_port_base"), 0),
		})
	case hypervisor.ProviderNutanix:
		return hypervisor.NewNutanix(hypervisor.NutanixConfig{
			Endpoint:         get("nx_endpoint"),
			Port:             atoiDefault(r.FormValue("nx_port"), 9440),
			Username:         get("nx_user"),
			Password:         r.FormValue("nx_password"),
			Insecure:         r.FormValue("nx_insecure") != "",
			Cluster:          get("nx_cluster"),
			StorageContainer: get("nx_storage"),
			Subnet:           get("nx_subnet"),
		})
	case hypervisor.ProviderXCPng:
		return hypervisor.NewXCPng(hypervisor.XCPngConfig{
			Host:     get("xen_host"),
			Username: get("xen_user"),
			Password: r.FormValue("xen_password"),
			Insecure: r.FormValue("xen_insecure") != "",
			SR:       get("xen_sr"),
			ISOSR:    get("xen_iso_sr"),
			Network:  get("xen_network"),
		})
	default: // Proxmox
		return hypervisor.NewProxmox(hypervisor.ProxmoxConfig{
			BaseURL:     get("pve_url"),
			Node:        get("pve_node"),
			Storage:     get("pve_storage"),
			ISOStorage:  get("pve_iso_storage"),
			Username:    get("pve_user"),
			Password:    r.FormValue("pve_password"),
			TokenID:     get("pve_token_id"),
			TokenSecret: get("pve_token_secret"),
			Insecure:    r.FormValue("pve_insecure") != "",
		})
	}
}

// handleDeployStop cancels a running deployment (leaves the VMs in place).
func (s *Server) handleDeployStop(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	if !s.deps.DeployManager.Cancel(id) {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/deploy/"+id, http.StatusSeeOther)
}

// handleDeployRemove stops the deployment and destroys all the VMs it created,
// then drops it from the registry and returns to the deploy index.
func (s *Server) handleDeployRemove(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	// Reloaded after a restart: reconnect with the typed or saved password so
	// the VMs are destroyed. Without one, the record is only marked removed.
	if d, ok := s.deps.DeployManager.Get(id); ok {
		if v := d.View(); !v.HasHV && v.State != deploy.StateRemoved {
			if handled, _ := s.reconnectHV(w, r, v); handled {
				return
			}
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if _, err := s.deps.DeployManager.Remove(ctx, id); err != nil {
		http.Error(w, translate(lang, "deploy.err_remove")+err.Error(), http.StatusInternalServerError)
		return
	}
	s.console.close(id) // drop any open REST console session for the destroyed VSA
	// The record is kept (state "removed") so the user can retry it.
	http.Redirect(w, r, "/deploy/"+id, http.StatusSeeOther)
}

// handleDeploySeedCleared records that the user deleted a leftover seed by hand
// ("I deleted it" on the deployment page).
func (s *Server) handleDeploySeedCleared(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	if _, ok := s.deps.DeployManager.Get(id); !ok {
		http.NotFound(w, r)
		return
	}
	if err := s.deps.DeployManager.MarkSeedCleared(id); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, "/deploy/"+id, http.StatusSeeOther)
}

// handleDeployRetry re-launches a finished/removed deployment with the same spec.
func (s *Server) handleDeployRetry(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	// A deployment reloaded after a restart has no hypervisor connection and no
	// stored secrets: rebuild its spec from the snapshot and the typed or saved
	// passwords. With no password at all, send the user to the deploy form,
	// prefilled from the record, as before.
	if dd, ok := s.deps.DeployManager.Get(id); ok && !dd.View().HasHV {
		v := dd.View()
		if sub, err := s.reconnectRequest(r, v); err != nil || !hasHVSecret(sub, v) {
			http.Redirect(w, r, "/deploy?copy="+url.QueryEscape(id), http.StatusSeeOther)
			return
		}
		if !s.reconnectSpec(w, r, v, false) {
			return
		}
	}
	d, err := s.deps.DeployManager.Retry(id)
	if err != nil {
		http.Error(w, translate(lang, "deploy.err_retry")+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, "/deploy/"+d.ID, http.StatusSeeOther)
}

// handleDeployRewire re-runs only the wiring step of a finished/failed deployment.
func (s *Server) handleDeployRewire(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
		return
	}
	wireTimeout := time.Duration(atoiMin(r.FormValue("wire_timeout"), 45, 5)) * time.Minute
	// Reloaded after a restart: rebuild the spec, keeping the recorded VM ids.
	if dd, ok := s.deps.DeployManager.Get(r.PathValue("id")); ok {
		if v := dd.View(); !v.HasHV && v.State != deploy.StateRemoved && !s.reconnectSpec(w, r, v, true) {
			return
		}
	}
	d, err := s.deps.DeployManager.RetryWire(r.PathValue("id"), wireTimeout)
	if errors.Is(err, deploy.ErrRemoved) {
		http.Error(w, translate(lang, "deploy.err_removed"), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, translate(lang, "deploy.err_rewire")+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, "/deploy/"+d.ID, http.StatusSeeOther)
}

// deployFormSnapshot builds a FormSnapshot from the submitted form values so
// the deployment can later be copied back into the deploy form. Passwords and
// token secrets are deliberately excluded.
func deployFormSnapshot(r *http.Request, n int) deploy.FormSnapshot {
	text := map[string]string{}
	setIfNonEmpty := func(keys ...string) {
		for _, k := range keys {
			if v := strings.TrimSpace(r.FormValue(k)); v != "" {
				text[k] = v
			}
		}
	}
	setIfNonEmpty(
		// kickstart / boot
		"ks_base_url", "boot_wait", "vsa_base_iso", "via_base_iso",
		// global network
		"vm_bridge", "vm_vlan",
		// wiring
		"wire_timeout", "cluster_dns", "cluster_endpoint", "wire_license",
		// host settings applied after boot (HMC API)
		"hmc_timezone", "hmc_max_age",
		// saved connections (names only; their passwords stay on the server)
		"connection", "target_connection",
		// target VBR (standalone kinds) — target_password deliberately excluded
		"target_deploy_id", "target_address", "target_port", "target_user", "target_name",
		// advanced wiring (secrets — keys/passwords — deliberately excluded)
		"wire_node_exporter_user", "wire_syslog_server", "wire_syslog_port", "wire_syslog_protocol",
		"wire_s3_name", "wire_s3_endpoint", "wire_s3_region", "wire_s3_bucket", "wire_s3_folder", "wire_s3_immutable_days", "wire_s3_mount_node",
		// Proxmox
		"pve_url", "pve_node", "pve_storage", "pve_iso_storage", "pve_user", "pve_token_id",
		// vSphere
		"vs_url", "vs_user", "vs_datacenter", "vs_cluster", "vs_resource_pool", "vs_datastore", "vs_iso_datastore", "vs_network", "vs_folder",
		// Hyper-V
		"hv_host", "hv_port", "hv_user", "hv_switch", "hv_vm_path", "hv_iso_path",
		// Nutanix
		"nx_endpoint", "nx_port", "nx_user", "nx_cluster", "nx_storage", "nx_subnet",
		// XCP-ng
		"xen_host", "xen_user", "xen_sr", "xen_iso_sr", "xen_network",
		// VMware Workstation (ws_password is a secret — deliberately excluded)
		"ws_host", "ws_port", "ws_user", "ws_install_dir", "ws_vm_dir", "ws_iso_dir", "ws_vnet", "ws_vnc_host", "ws_vnc_port_base",
	)

	checks := map[string]bool{
		"pve_insecure":           r.FormValue("pve_insecure") != "",
		"vs_insecure":            r.FormValue("vs_insecure") != "",
		"hv_insecure":            r.FormValue("hv_insecure") != "",
		"hv_https":               r.FormValue("hv_https") != "",
		"nx_insecure":            r.FormValue("nx_insecure") != "",
		"xen_insecure":           r.FormValue("xen_insecure") != "",
		"ws_https":               r.FormValue("ws_https") != "",
		"ws_insecure":            r.FormValue("ws_insecure") != "",
		"wire_advanced":          r.FormValue("wire_advanced") != "",
		"wire_node_exporter":     r.FormValue("wire_node_exporter") != "",
		"wire_node_exporter_tls": r.FormValue("wire_node_exporter_tls") != "",
		"wire_s3":                r.FormValue("wire_s3") != "",
		"wire_s3_compatible":     r.FormValue("wire_s3_compatible") != "",
		"wire_s3_overwrite":      r.FormValue("wire_s3_overwrite") != "",
		"target_insecure":        r.FormValue("target_insecure") != "",
		"target_indirect":        r.FormValue("target_indirect") != "",
		"skip_ip_check":          r.FormValue("skip_ip_check") != "",
	}

	nodeOutputs := make([]string, n)
	nodeBoots := make([]string, n)
	for i := 0; i < n; i++ {
		nodeOutputs[i] = strings.TrimSpace(r.FormValue(fmt.Sprintf("node_%d_output", i)))
		nodeBoots[i] = r.FormValue(fmt.Sprintf("node_%d_bootcmd", i))
		// Per-node sizing + role (role lets "Copy to deploy" restore added VIAs)
		for _, k := range []string{
			fmt.Sprintf("node_%d_role", i),
			fmt.Sprintf("node_%d_cpus", i),
			fmt.Sprintf("node_%d_memory", i),
			fmt.Sprintf("node_%d_disk_0", i),
			fmt.Sprintf("node_%d_disk_1", i),
		} {
			if v := strings.TrimSpace(r.FormValue(k)); v != "" {
				text[k] = v
			}
		}
	}

	return deploy.FormSnapshot{
		Kind:        r.FormValue("kind"),
		Provider:    strings.TrimSpace(r.FormValue("provider")),
		RemoteKS:    r.FormValue("remote_ks") != "",
		Wire:        r.FormValue("wire") != "",
		PowerOn:     r.FormValue("power_on") != "",
		NodeOutputs: nodeOutputs,
		NodeBoots:   nodeBoots,
		Text:        text,
		Checks:      checks,
	}
}

// handleDeployDelete removes a deployment record from the registry and the
// database without touching any VMs. Returns 204 on success, 422 on error
// (e.g. the deployment is still running).
func (s *Server) handleDeployDelete(w http.ResponseWriter, r *http.Request) {
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	if err := s.deps.DeployManager.Delete(id); err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	s.console.close(id) // drop any open REST console session
	s.sweepHMCKeys()    // the deleted deployment's HMC key files
	w.WriteHeader(http.StatusNoContent)
}

// handleDeployStart maps the chosen output folders onto the topology slots and
// launches the deployment.
func (s *Server) handleDeployStart(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.deps.DeployManager == nil {
		http.Error(w, translate(lang, "deploy.err_unavailable"), http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
		return
	}
	s.fillSavedSecrets(r)

	spec, code, msg := s.buildDeploySpec(r)
	if code != 0 {
		http.Error(w, msg, code)
		return
	}
	d, err := s.deps.DeployManager.Start(spec)
	var inUse *deploy.SeedInUseError
	if errors.As(err, &inUse) { // D16: this seed output is live in another deployment
		// The form shows this text inline and links the header's deployment.
		w.Header().Set("X-Deploy-Conflict", inUse.DeploymentID)
		http.Error(w, strings.ReplaceAll(translate(lang, "deploy.err_seed_in_use"), "{id}", inUse.DeploymentID[:min(8, len(inUse.DeploymentID))]), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/deploy/"+d.ID, http.StatusSeeOther)
}

// buildDeploySpec turns a deploy-form request into a deployment spec. On a
// problem it returns the HTTP status and the (translated) message; code is 0
// on success. The reconnect path after a restart (reconnectRequest) feeds it a
// request rebuilt from the recorded form snapshot.
func (s *Server) buildDeploySpec(r *http.Request) (deploy.Spec, int, string) {
	lang := langFromRequest(r)

	kind := topology.Kind(r.FormValue("kind"))
	specs := topology.Catalog(kind)
	if specs == nil {
		return deploy.Spec{}, http.StatusBadRequest, translate(lang, "deploy.err_kind")
	}

	provider := hypervisor.Provider(strDefault(strings.TrimSpace(r.FormValue("provider")), string(hypervisor.ProviderProxmox)))
	if !hypervisor.KnownProvider(provider) {
		return deploy.Spec{}, http.StatusBadRequest, translate(lang, "deploy.err_provider")
	}

	ks := ksParams{
		enabled: r.FormValue("remote_ks") != "",
		baseURL: strDefault(strings.TrimSpace(r.FormValue("ks_base_url")), "http://"+r.Host),
		vsaISO:  strings.TrimSpace(r.FormValue("vsa_base_iso")),
		viaISO:  strings.TrimSpace(r.FormValue("via_base_iso")),
	}
	// Remote kickstart types the GRUB command at the console; reject it up front
	// for providers with no keystroke-injection API (Nutanix AHV, XCP-ng).
	if ks.enabled && !hypervisor.SupportsKickstart(provider) {
		return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_ks_unsupported")
	}

	// Base roles come from the catalog; the form may APPEND extra VIA nodes
	// (node_count > len(specs)), each carrying its own node_<i>_role. The node
	// role (not the catalog) drives disk minimums and wiring classification.
	baseRoles := make([]string, len(specs))
	for i, sp := range specs {
		baseRoles[i] = roleLabel(sp)
	}
	nodeCount := atoiDefault(r.FormValue("node_count"), len(specs))
	if nodeCount < len(specs) {
		nodeCount = len(specs)
	}

	standalone := kind.IsStandalone()
	nodes := make([]deploy.NodeDeploy, nodeCount)
	seedCfgs := map[string]config.Config{} // seed outputs by job id, for the readiness hook
	nodeTZ := map[int]string{}             // build Timezone of each seed node, the Finish step default
	var primaryCfg config.Config           // first VSA's config — wiring creds come from it (non-standalone)
	seenIP := map[string]bool{}
	for i := 0; i < nodeCount; i++ {
		jobid := strings.TrimSpace(r.FormValue(fmt.Sprintf("node_%d_output", i)))
		if jobid == "" {
			return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_output_missing")
		}
		role := strings.TrimSpace(r.FormValue(fmt.Sprintf("node_%d_role", i)))
		if role == "" {
			if i < len(baseRoles) {
				role = baseRoles[i]
			} else {
				return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_output_missing")
			}
		}
		bootCmd := r.FormValue(fmt.Sprintf("node_%d_bootcmd", i))

		// Per-node disk sizing — up to 2 disks, each floored by buildNodeDisks.
		minDisk := minVIADiskGiB
		if strings.HasPrefix(role, "VSA") {
			minDisk = minVSADiskGiB
		}
		diskSizes := []int{
			atoiMin(r.FormValue(fmt.Sprintf("node_%d_disk_0", i)), minDisk, minDisk),
			atoiMin(r.FormValue(fmt.Sprintf("node_%d_disk_1", i)), minDisk, minDisk),
		}

		n, c, err := s.resolveOutputNode(jobid, role, diskSizes, ks, bootCmd)
		if err != nil {
			return deploy.Spec{}, http.StatusUnprocessableEntity, err.Error()
		}
		// Blocking review-panel checks, re-done here so a direct POST cannot
		// bypass them: the media must match the node role, and two nodes cannot
		// share a static IP.
		if strings.HasPrefix(role, "VSA") != (c.ApplianceType == "VSA") {
			return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.role_mismatch") + " (" + role + ")"
		}
		if !c.UseDHCP && c.StaticIP != "" {
			if seenIP[c.StaticIP] {
				return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.ip_conflict") + " " + c.StaticIP
			}
			seenIP[c.StaticIP] = true
		}
		n.CPUs = atoiDefault(r.FormValue(fmt.Sprintf("node_%d_cpus", i)), 4)
		n.MemoryMiB = atoiDefault(r.FormValue(fmt.Sprintf("node_%d_memory", i)), 8192)
		if n.Seed {
			seedCfgs[n.OutputID] = c
			// Only nodes with the autodeploy-api user have an HMC key: the
			// others keep what the seed applied, without a warning.
			if c.Timezone != "" && config.AutomationOf(c).On {
				nodeTZ[i] = c.Timezone
			}
		}
		// For non-standalone topologies the first node is the primary VSA — its
		// config carries the wiring credentials.
		if i == 0 && !standalone {
			primaryCfg = c
		}
		nodes[i] = n
	}

	// Configuration disks (seed): one method per deployment, a provider whose
	// driver can attach two CDs, and no remote kickstart.
	if len(seedCfgs) > 0 {
		switch {
		case len(seedCfgs) != len(nodes):
			return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_seed_mixed")
		case ks.enabled:
			return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_seed_ks")
		case !hypervisor.SupportsSeed(provider):
			return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_seed_unsupported")
		}
	}

	hv, err := buildHypervisor(provider, r)
	if err != nil {
		return deploy.Spec{}, http.StatusBadRequest, translate(lang, "deploy.err_destination") + err.Error()
	}

	// Bridge and VLAN are shared across all nodes on the same host.
	vmSpec := hypervisor.VMSpec{
		Bridge: strDefault(strings.TrimSpace(r.FormValue("vm_bridge")), "vmbr0"),
		VLAN:   atoiDefault(r.FormValue("vm_vlan"), 0),
		UEFI:   true, // Veeam VSA/VIA appliances boot via UEFI/OVMF
	}

	// Remote kickstart and wiring both require the VM to boot; force power-on.
	// A seed node is always powered on too (the seed must be removed after the install).
	powerOn := r.FormValue("power_on") != "" || ks.enabled || len(seedCfgs) > 0

	// Optional post-boot wiring (register VIA/HA into the VSA via Veeam REST).
	// Wiring needs the VMs powered on; enabling it implies power-on.
	// For non-standalone topologies the VSA REST credentials come from the chosen
	// output's own config (veeamadmin + VeeamAdminPassword) — never asked in UI.
	// For standalone topologies the target VBR is supplied via target_* form fields
	// or by resolving a past deployment (target_deploy_id).
	var wirer deploy.Wirer
	var installed func(context.Context, string) bool // nil: probe the nodes from here
	if r.FormValue("wire") != "" {
		powerOn = true
		wireCfg := wiring.Config{
			Insecure:        true,
			ClusterDNSName:  strings.TrimSpace(r.FormValue("cluster_dns")),
			ClusterEndpoint: strings.TrimSpace(r.FormValue("cluster_endpoint")),
		}

		if standalone {
			tv, errKey := s.resolveTargetVBR(r)
			if errKey == "deploy.err_target_removed" {
				return deploy.Spec{}, http.StatusConflict, translate(lang, errKey)
			}
			if errKey != "" {
				return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, errKey)
			}
			wireCfg.TargetVBR = tv
			if tv.Indirect {
				installed = wiring.InstalledThrough(tv)
			}
		} else {
			// Normal (VSA-present) topology: creds come from the primary VSA output.
			if primaryCfg.VeeamAdminPassword == "" {
				return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_no_admin_pw")
			}
			// D8: wiring must log in, which a temporary password refuses.
			if bool(primaryCfg.VeeamAdminIsTempPassword) {
				return deploy.Spec{}, http.StatusUnprocessableEntity, translate(lang, "deploy.err_wire_temp_pw")
			}
			// Optional license install over REST: a remote-kickstarted VSA cannot
			// carry the .lic inside the ISO, so it boots unlicensed. When a license
			// is selected, the wiring step pushes it once the VSA REST is up.
			if lf := strings.TrimSpace(r.FormValue("wire_license")); lf != "" {
				wireCfg.LicensePath = filepath.Join(s.deps.DataDir, "license", filepath.Base(lf))
			} else if len(seedCfgs) > 0 {
				wireCfg.LicensePath = seedLicensePath(s.deps.DataDir, primaryCfg)
			}
			wireCfg.Username = "veeamadmin"
			wireCfg.Password = primaryCfg.VeeamAdminPassword
		}

		applyAdvancedWiring(r, &wireCfg, standalone)
		wirer = wiring.New(wireCfg)
	}

	hostSetup, herr := s.hostSetupFromForm(r, nodeTZ, lang)
	if herr != "" {
		return deploy.Spec{}, http.StatusUnprocessableEntity, herr
	}

	snap := deployFormSnapshot(r, nodeCount)
	return deploy.Spec{
		Label:       string(kind),
		Nodes:       nodes,
		HV:          hv,
		VM:          vmSpec,
		PowerOn:     powerOn,
		Wirer:       wirer,
		WireTimeout: time.Duration(atoiMin(r.FormValue("wire_timeout"), 45, 5)) * time.Minute,
		BootWait:    time.Duration(atoiMin(r.FormValue("boot_wait"), 10, 3)) * time.Second,
		Form:        snap,
		SkipIPCheck: r.FormValue("skip_ip_check") != "",
		Ready:       seedReadyHook(seedCfgs),
		Installed:   installed,
		HostSetup:   hostSetup,
	}, 0, ""
}

// applyAdvancedWiring copies the "Advanced" wiring options (node_exporter, syslog,
// S3 repository) from the form into cfg.
//
// Two gates, both deliberate:
//
// 1. wire_advanced — the state of the "Advanced options" toggle. Alpine's x-show only
// sets display:none, so every field inside the collapsed block is still submitted with
// whatever value it last held. Without reading the toggle server-side, unticking
// "Advanced" still applied node_exporter and the S3 repository. Same trap as the VSA
// 13.1 section in form_decode.go, which guards server-side for the same reason.
//
// 2. standalone — these are GLOBAL VBR settings, or add a repository, so they are only
// applied when deploying a NEW environment. Adding a proxy/repo to an existing VBR must
// never mutate that VBR's global configuration.
func applyAdvancedWiring(r *http.Request, cfg *wiring.Config, standalone bool) {
	if standalone || r.FormValue("wire_advanced") == "" {
		return
	}
	if r.FormValue("wire_node_exporter") != "" {
		cfg.NodeExporter = true
		cfg.NodeExporterTLS = r.FormValue("wire_node_exporter_tls") != ""
		cfg.NodeExporterUser = strings.TrimSpace(r.FormValue("wire_node_exporter_user"))
		cfg.NodeExporterPass = r.FormValue("wire_node_exporter_pass")
	}
	if sl := strings.TrimSpace(r.FormValue("wire_syslog_server")); sl != "" {
		cfg.SyslogServer = sl
		cfg.SyslogPort = atoiDefault(r.FormValue("wire_syslog_port"), 514)
		cfg.SyslogProtocol = strDefault(strings.TrimSpace(r.FormValue("wire_syslog_protocol")), "Udp")
	}
	if r.FormValue("wire_s3") != "" && strings.TrimSpace(r.FormValue("wire_s3_bucket")) != "" {
		cfg.S3 = &wiring.S3Config{
			Name:            strDefault(strings.TrimSpace(r.FormValue("wire_s3_name")), "Object Storage"),
			Compatible:      r.FormValue("wire_s3_compatible") != "",
			ServicePoint:    strings.TrimSpace(r.FormValue("wire_s3_endpoint")),
			Region:          strings.TrimSpace(r.FormValue("wire_s3_region")),
			Bucket:          strings.TrimSpace(r.FormValue("wire_s3_bucket")),
			Folder:          strDefault(strings.TrimSpace(r.FormValue("wire_s3_folder")), "backups"),
			AccessKey:       strings.TrimSpace(r.FormValue("wire_s3_access_key")),
			SecretKey:       r.FormValue("wire_s3_secret_key"),
			ImmutableDays:   atoiDefault(r.FormValue("wire_s3_immutable_days"), 0),
			MountServerNode: strings.TrimSpace(r.FormValue("wire_s3_mount_node")),
			OverwriteOwner:  r.FormValue("wire_s3_overwrite") != "",
		}
	}
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
		return n
	}
	return def
}

// atoiMin parses s, falling back to def, then floors the result at min.
func atoiMin(s string, def, min int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		n = def
	}
	if n < min {
		n = min
	}
	return n
}

func strDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// resolveTargetVBR builds the target VBR connection from the standalone form
// fields. Returns an i18n error KEY ("" on success) so callers translate it.
// Either a picked past deployment (target_deploy_id → DeployManager.Get →
// first VSA node IP → loadOutputConfig → VeeamAdminPassword) or manual
// target_address / target_port / target_user / target_password / target_insecure.
func (s *Server) resolveTargetVBR(r *http.Request) (wiring.TargetVBR, string) {
	s.fillSavedSecrets(r)
	targetDeployID := strings.TrimSpace(r.FormValue("target_deploy_id"))
	if targetDeployID != "" && s.deps.DeployManager != nil {
		// Resolve VSA IP + password from the referenced past deployment.
		pastDep, ok := s.deps.DeployManager.Get(targetDeployID)
		if !ok {
			return wiring.TargetVBR{}, "deploy.err_target_deploy_not_found"
		}
		pastView := pastDep.View()
		if pastView.State == deploy.StateRemoved {
			// Its VMs were destroyed; the recorded IP may now belong to anything.
			return wiring.TargetVBR{}, "deploy.err_target_removed"
		}
		pastCfg, vsaIdx, errKey := s.vsaOutputConfig(pastView)
		if errKey == "deploy.err_target_no_vsa" {
			return wiring.TargetVBR{}, errKey
		}
		vsaIP := pastView.Nodes[vsaIdx].IP
		if vsaIP == "" {
			return wiring.TargetVBR{}, "deploy.err_target_no_ip"
		}
		if errKey == "deploy.err_target_no_output" {
			return wiring.TargetVBR{}, errKey
		}
		if errKey != "" || pastCfg.VeeamAdminPassword == "" {
			return wiring.TargetVBR{}, "deploy.err_no_admin_pw"
		}
		if bool(pastCfg.VeeamAdminIsTempPassword) {
			return wiring.TargetVBR{}, "deploy.err_wire_temp_pw" // D8
		}
		return wiring.TargetVBR{
			Address:  vsaIP,
			Port:     9419,
			Username: "veeamadmin",
			Password: pastCfg.VeeamAdminPassword,
			Insecure: true,
		}, ""
	}
	// Manual target fields.
	addr := strings.TrimSpace(r.FormValue("target_address"))
	if addr == "" {
		return wiring.TargetVBR{}, "deploy.err_no_target"
	}
	return wiring.TargetVBR{
		Address:  addr,
		Port:     atoiDefault(r.FormValue("target_port"), 9419),
		Username: strDefault(strings.TrimSpace(r.FormValue("target_user")), "veeamadmin"),
		Password: r.FormValue("target_password"),
		Insecure: r.FormValue("target_insecure") != "",
		Indirect: r.FormValue("target_indirect") != "",
		Name:     strings.TrimSpace(r.FormValue("target_name")),
	}, ""
}

// handleTestConnection tests the connection to a target without launching a
// deploy. The form field "kind" selects what to test; currently only "vbr" is
// implemented. Always responds HTTP 200 with a JSON object {ok, message}.
func (s *Server) handleTestConnection(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseMultipartForm(8 << 20) // multipart FormData from fetch; ParseForm alone would leave fields empty
	s.fillSavedSecrets(r)
	lang := langFromRequest(r)
	kind := r.FormValue("kind")
	if kind == "" {
		kind = "vbr"
	}

	type result struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}

	switch kind {
	case "vbr":
		tv, errKey := s.resolveTargetVBR(r)
		if errKey != "" {
			writeJSONStatus(w, http.StatusOK, result{OK: false, Message: translate(lang, errKey)})
			return
		}
		port := tv.Port
		if port == 0 {
			port = 9419
		}
		client := veeam.New(veeam.Config{
			BaseURL:  fmt.Sprintf("https://%s:%d", tv.Address, port),
			Username: strDefault(tv.Username, "veeamadmin"),
			Password: tv.Password,
			Insecure: tv.Insecure,
		})
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if err := client.Authenticate(ctx); err != nil {
			writeJSONStatus(w, http.StatusOK, result{OK: false, Message: err.Error()})
			return
		}
		// Best-effort logout; ignore errors.
		logoutCtx, logoutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer logoutCancel()
		client.Logout(logoutCtx)
		writeJSONStatus(w, http.StatusOK, result{OK: true, Message: translate(lang, "deploy.test_ok")})
	case "hypervisor":
		// The discovery call authenticates and lists resources: it is the
		// connection test. Nutanix and XCP-ng have no discovery.
		switch strings.TrimSpace(r.FormValue("provider")) {
		case "nutanix", "xcpng":
			writeJSONStatus(w, http.StatusOK, result{OK: false, Message: translate(lang, "deploy.test_unavailable")})
			return
		}
		s.handleHypervisorDiscover(w, r)
	default:
		writeJSONStatus(w, http.StatusOK, result{OK: false, Message: "unsupported test kind: " + kind})
	}
}

// handleHypervisorDiscover connects to the selected hypervisor provider,
// authenticates (this doubles as a connection test), and returns the available
// resource options for the discoverable form fields. The caller POSTs the full
// form so all connection fields are available.
//
// Response: HTTP 200, JSON { "ok": bool, "message": string, "resources": { "<field>": [{"value":"…","label":"…"}] } }
func (s *Server) handleHypervisorDiscover(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseMultipartForm(8 << 20) // multipart FormData from fetch; ParseForm alone would leave fields empty
	s.fillSavedSecrets(r)
	lang := langFromRequest(r)
	provider := strings.TrimSpace(r.FormValue("provider"))
	if provider == "" {
		provider = "proxmox"
	}

	type discoverResult struct {
		OK        bool                           `json:"ok"`
		Message   string                         `json:"message"`
		Resources map[string][]hypervisor.Option `json:"resources"`
	}

	emptyResources := map[string][]hypervisor.Option{}

	switch provider {
	case "proxmox":
		get := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
		cfg := hypervisor.ProxmoxConnConfig{
			BaseURL:     get("pve_url"),
			Username:    get("pve_user"),
			Password:    r.FormValue("pve_password"),
			TokenID:     get("pve_token_id"),
			TokenSecret: r.FormValue("pve_token_secret"),
			Insecure:    r.FormValue("pve_insecure") != "",
			Node:        get("pve_node"), // optional: scopes storage/bridge listing
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		resources, err := hypervisor.DiscoverProxmox(ctx, cfg)
		if err != nil {
			writeJSONStatus(w, http.StatusOK, discoverResult{OK: false, Message: err.Error(), Resources: emptyResources})
			return
		}
		writeJSONStatus(w, http.StatusOK, discoverResult{
			OK:        true,
			Message:   translate(lang, "deploy.connect_ok"),
			Resources: resources,
		})
	case "vsphere":
		get := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
		cfg := hypervisor.VSphereConnConfig{
			URL:        get("vs_url"),
			Username:   get("vs_user"),
			Password:   r.FormValue("vs_password"),
			Insecure:   r.FormValue("vs_insecure") != "",
			Datacenter: get("vs_datacenter"), // optional: scopes cluster/pool/datastore/network/folder
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		resources, err := hypervisor.DiscoverVSphere(ctx, cfg)
		if err != nil {
			writeJSONStatus(w, http.StatusOK, discoverResult{OK: false, Message: err.Error(), Resources: emptyResources})
			return
		}
		writeJSONStatus(w, http.StatusOK, discoverResult{
			OK:        true,
			Message:   translate(lang, "deploy.connect_ok"),
			Resources: resources,
		})

	case "hyperv":
		get := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
		port, _ := strconv.Atoi(get("hv_port"))
		cfg := hypervisor.HyperVConnConfig{
			Host:     get("hv_host"),
			Port:     port,
			Username: get("hv_user"),
			Password: r.FormValue("hv_password"),
			HTTPS:    r.FormValue("hv_https") != "",
			Insecure: r.FormValue("hv_insecure") != "",
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		resources, err := hypervisor.DiscoverHyperV(ctx, cfg)
		if err != nil {
			writeJSONStatus(w, http.StatusOK, discoverResult{OK: false, Message: err.Error(), Resources: emptyResources})
			return
		}
		writeJSONStatus(w, http.StatusOK, discoverResult{
			OK:        true,
			Message:   translate(lang, "deploy.connect_ok"),
			Resources: resources,
		})

	case "workstation":
		get := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
		port, _ := strconv.Atoi(get("ws_port"))
		cfg := hypervisor.WorkstationConnConfig{
			Host:     get("ws_host"),
			Port:     port,
			Username: get("ws_user"),
			Password: r.FormValue("ws_password"),
			HTTPS:    r.FormValue("ws_https") != "",
			Insecure: r.FormValue("ws_insecure") != "",
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		resources, err := hypervisor.DiscoverWorkstation(ctx, cfg)
		if err != nil {
			writeJSONStatus(w, http.StatusOK, discoverResult{OK: false, Message: err.Error(), Resources: emptyResources})
			return
		}
		writeJSONStatus(w, http.StatusOK, discoverResult{
			OK:        true,
			Message:   translate(lang, "deploy.connect_ok"),
			Resources: resources,
		})

	default:
		writeJSONStatus(w, http.StatusOK, discoverResult{
			OK:        false,
			Message:   "discovery not yet supported for " + provider,
			Resources: emptyResources,
		})
	}
}

// stageLabels maps each wiring stage to its label, for the page script that
// adds the stage chips live.
func stageLabels(lang string) map[string]string {
	m := map[string]string{}
	for _, st := range []string{wiring.StageConnect, wiring.StageLicence, wiring.StageAppliances,
		wiring.StageHA, wiring.StageNodeExporter, wiring.StageSyslog, wiring.StageS3} {
		m[st] = translate(lang, "stage."+st)
	}
	return m
}

// vsaOutputConfig loads the build output configuration of a deployment's first
// VSA node. errKey is deploy.err_target_no_vsa (no VSA node),
// deploy.err_target_no_output (no output recorded for it) or
// deploy.reveal_gone (the output folder is gone); vsaIdx is valid unless
// errKey is deploy.err_target_no_vsa.
func (s *Server) vsaOutputConfig(v deploy.View) (cfg config.Config, vsaIdx int, errKey string) {
	vsaIdx = -1
	for i, n := range v.Nodes {
		if strings.HasPrefix(n.Role, "VSA") {
			vsaIdx = i
			break
		}
	}
	if vsaIdx < 0 {
		return cfg, -1, "deploy.err_target_no_vsa"
	}
	out := v.Nodes[vsaIdx].OutputID
	if out == "" && vsaIdx < len(v.Form.NodeOutputs) {
		out = v.Form.NodeOutputs[vsaIdx]
	}
	if out == "" {
		return cfg, vsaIdx, "deploy.err_target_no_output"
	}
	cfg, _, _, ok := loadOutputConfig(filepath.Join(s.deps.DataDir, "output", filepath.Base(out)))
	if !ok {
		return cfg, vsaIdx, "deploy.reveal_gone"
	}
	return cfg, vsaIdx, ""
}

// handleDeployReveal answers the VSA admin credentials of a finished
// deployment, read from its build output, for the result card. The answer is
// never cached and the request is not logged (single-admin tool).
func (s *Server) handleDeployReveal(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.deps.DeployManager == nil {
		http.NotFound(w, r)
		return
	}
	d, ok := s.deps.DeployManager.Get(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	v := d.View()
	w.Header().Set("Cache-Control", "no-store")
	if v.State != deploy.StateDone {
		writeJSONError(w, http.StatusConflict, translate(lang, "deploy.reveal_not_done"))
		return
	}
	cfg, _, errKey := s.vsaOutputConfig(v)
	if errKey == "" && cfg.VeeamAdminPassword == "" {
		errKey = "deploy.reveal_gone"
	}
	if errKey != "" {
		writeJSONError(w, http.StatusNotFound, translate(lang, errKey))
		return
	}
	writeJSON(w, map[string]any{
		"user":      "veeamadmin",
		"password":  cfg.VeeamAdminPassword,
		"temporary": bool(cfg.VeeamAdminIsTempPassword),
		"mfa":       bool(cfg.VeeamAdminIsMfaEnabled),
	})
}

// seedLicensePath is the license file a configuration-disk build of cfg
// carries, for the wiring to install over REST; "" when there is none or the
// file is gone. The appliance applies the seed license some time after its
// REST API answers, and wiring steps such as node_exporter fail with "License
// restrictions apply" until then. The wiring skips the install when the
// license is already valid.
func seedLicensePath(dataDir string, cfg config.Config) string {
	if !cfg.LicenseVBRTune || strings.TrimSpace(cfg.LicenseFile) == "" {
		return ""
	}
	p := filepath.Join(dataDir, "license", filepath.Base(cfg.LicenseFile))
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return p
}
