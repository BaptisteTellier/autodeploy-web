package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
)

// The node's Host management block. Every route answers the re-rendered
// fragment with status 200, also when the appliance refuses the key: a 401
// from this server would send the browser to the login page (app.js), so
// HMC errors are always shown inside the block. A node the block does not
// apply to gives 404.

const (
	hmcProbeTimeout  = 5 * time.Second
	hmcRenderTimeout = 30 * time.Second
)

// hmcClient returns the HMC client of a node. Tests replace hmcNew.
func (s *Server) hmcClient(host, key string) *hmc.Client {
	if s.hmcNew != nil {
		return s.hmcNew(host, key)
	}
	return hmc.New(hmc.Config{Host: host, Key: key})
}

// hmcTarget is a node the block applies to.
type hmcTarget struct {
	DeployID string
	N        int
	Hostname string
	IP       string
	OutputID string
}

// hmcNodeOf resolves {id} and {n}. It fails for an unknown or removed
// deployment, and for a node without a build output or an IP.
func (s *Server) hmcNodeOf(r *http.Request) (hmcTarget, bool) {
	if s.deps.DeployManager == nil {
		return hmcTarget{}, false
	}
	d, ok := s.deps.DeployManager.Get(r.PathValue("id"))
	if !ok {
		return hmcTarget{}, false
	}
	v := d.View()
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 || n >= len(v.Nodes) || v.State == deploy.StateRemoved {
		return hmcTarget{}, false
	}
	nd := v.Nodes[n]
	if nd.OutputID == "" || nd.IP == "" {
		return hmcTarget{}, false
	}
	return hmcTarget{DeployID: v.ID, N: n, Hostname: nd.Hostname, IP: nd.IP, OutputID: nd.OutputID}, true
}

// hmcEligible is the template's test for showing the block under a node.
func hmcEligible(v deploy.View, n deploy.NodeStatus) bool {
	return v.State != deploy.StateRemoved && n.OutputID != "" && n.IP != ""
}

// hmcErrText turns an HMC error into a sentence in the page language.
func hmcErrText(lang string, err error) string {
	var he *hmc.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, hmc.ErrUnauthorized):
		return translate(lang, "hmc.err.401")
	case errors.Is(err, hmc.ErrForbidden):
		if errors.As(err, &he) && len(he.RequiredScopes) > 0 {
			return translate(lang, "hmc.err.scope") + " " + strings.Join(he.RequiredScopes, ", ")
		}
		if errors.As(err, &he) && he.Type == "SecofApprovalRequired" {
			return translate(lang, "hmc.err.secof")
		}
		return translate(lang, "hmc.err.403")
	case errors.Is(err, hmc.ErrNotFound):
		return translate(lang, "hmc.err.404")
	case errors.Is(err, hmc.ErrNotReady):
		return translate(lang, "hmc.err.not_ready")
	case errors.Is(err, hmc.ErrUnreachable), errors.Is(err, context.DeadlineExceeded):
		return translate(lang, "hmc.err.unreachable")
	case errors.Is(err, hmc.ErrTooLarge):
		return translate(lang, "hmc.err.too_large")
	case errors.As(err, &he):
		msg := translate(lang, "hmc.err.other") + " (" + strconv.Itoa(he.Status)
		if he.Type != "" {
			msg += " " + he.Type
		}
		msg += ")"
		if he.Detail != "" {
			msg += ": " + he.Detail
		}
		return msg
	}
	return err.Error()
}

// hmcView is the data of the hmc_node fragment. Values are formatted here so
// the template stays plain.
type hmcView struct {
	T        hmcTarget
	Lang     string
	CanPaste bool   // the key store is available
	Notice   string // result of the last action
	NoticeOK bool

	// Key bar.
	HasKey    bool
	Source    string // build | pasted
	Last4     string
	Expires   string
	Scopes    []string
	CanForget bool   // pasted keys only
	KeyErr    string // probe failure: nothing else is shown

	// Status cards: each value is empty when its read failed; Errs holds the
	// sentence per card.
	Errs        map[string]string
	Product     string
	Version     string
	ApplType    string
	HostName    string
	SecOfficer  bool
	Timezone    string
	LocalTime   string
	NTPServers  []string
	NTPDiffers  bool
	BuildNTP    []string
	NTPStatus   string
	MaxAge      string
	CPU         string
	RAM         string
	Load        string
	StorageWarn bool
	Volumes     []hmcVolume
	Syslog      string
	NodeExp     string
	ServicesOff []hmcService // services that are not running
	ServicesN   int
	ServicesUp  int
	Events      []hmcEvent
	Bundles     []hmcBundle
	HMCURL      string

	// Write actions (stage 5).
	Loaded        bool     // the probe passed and the cards were read
	Timezones     []string // from the appliance, for the timezone form
	CanPower      bool     // the key has the power scope
	MaxAgeDays    string   // raw value for the form
	NTPText       string   // servers for the NTP form, comma separated
	BundleRunning bool     // a bundle is being created: the card polls
	Hardware      string   // last hardware report state, "" = none
	HardwareDone  bool     // a report can be downloaded
	HardwareBusy  bool
}

type hmcVolume struct{ Name, Used, Total string }
type hmcService struct {
	Name, Activity string
	Warn           bool // neither running nor stopped (failed, ...)
}
type hmcEvent struct{ Time, Severity, User, Text string }
type hmcBundle struct{ ID, Status, Size, Finished, Error string }

func fmtBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return strconv.FormatInt(b, 10) + " B"
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}

func fmtUnix(sec int64) string {
	if sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format("2006-01-02 15:04 UTC")
}

func fmtMaxAge(lang string, d int) string {
	if d < 0 {
		return translate(lang, "hmc.card.never")
	}
	return strconv.Itoa(d)
}

// hmcLoad fills v from the appliance. The probe runs first with a short
// timeout; when it fails only the key bar and the error are shown.
func (s *Server) hmcLoad(ctx context.Context, v *hmcView) {
	v.HMCURL = "https://" + v.T.IP + ":" + hmc.Port
	v.Errs = map[string]string{}
	if ks := s.deps.HMCKeys; ks != nil {
		if rec, err := ks.Info(v.T.DeployID, v.T.N); err == nil {
			v.Source, v.Last4 = rec.Source, rec.Last4
			v.CanForget = rec.Source == hmc.SourcePasted
		}
	}
	key, ok := s.hmcKey(v.T.DeployID, v.T.N)
	if !ok {
		return
	}
	v.HasKey = true
	if v.Last4 == "" {
		v.Source, v.Last4 = hmc.SourceBuild, hmc.Last4(key)
	}
	c := s.hmcClient(v.T.IP, key)

	pctx, cancel := context.WithTimeout(ctx, hmcProbeTimeout)
	info, err := c.KeySelf(pctx)
	cancel()
	if err != nil {
		v.KeyErr = hmcErrText(v.Lang, err)
		return
	}
	v.Expires = fmtUnix(info.ExpiresUtcUnix)
	v.Scopes = append([]string(nil), info.Permission.Scopes...)
	sort.Strings(v.Scopes)
	v.Loaded = true
	for _, sc := range v.Scopes {
		if sc == "power" {
			v.CanPower = true
		}
	}

	rctx, cancel := context.WithTimeout(ctx, hmcRenderTimeout)
	defer cancel()
	var mu sync.Mutex
	fail := func(card string, err error) {
		mu.Lock()
		v.Errs[card] = hmcErrText(v.Lang, err)
		mu.Unlock()
	}
	var wg sync.WaitGroup
	run := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }

	run(func() {
		a, err := c.Appliance(rctx)
		if err != nil {
			fail("appliance", err)
			return
		}
		v.Product, v.Version, v.ApplType, v.HostName, v.SecOfficer = a.ProductName, a.ProductVersion, a.ApplianceType, a.HostName, a.IsSecurityOfficerEnabled
	})
	run(func() {
		t, err := c.Time(rctx)
		if err != nil {
			fail("time", err)
			return
		}
		v.Timezone = t.Timezone
		if t.UnixtimeLocal > 0 {
			v.LocalTime = time.Unix(t.UnixtimeLocal, 0).UTC().Format("2006-01-02 15:04")
		}
	})
	run(func() {
		n, err := c.NTP(rctx)
		if err != nil {
			fail("ntp", err)
			return
		}
		for _, srv := range n.Servers {
			v.NTPServers = append(v.NTPServers, srv.Server)
		}
		v.NTPText = strings.Join(v.NTPServers, ", ")
	})
	run(func() {
		tz, err := c.Timezones(rctx)
		if err != nil {
			fail("timezones", err)
			return
		}
		v.Timezones = tz
	})
	run(func() {
		h, err := c.HardwareReportStatus(rctx)
		switch {
		case errors.Is(err, hmc.ErrNotFound):
			// no report yet
		case err != nil:
			fail("hardware", err)
		default:
			v.Hardware = h.State
			v.HardwareDone = h.State == "Completed" && h.ErrorMessage == ""
			v.HardwareBusy = h.State == "Pending" || h.State == "Running" || h.State == "Stopping"
			if h.ErrorMessage != "" {
				v.Hardware += ": " + h.ErrorMessage
			}
		}
	})
	run(func() {
		st, err := c.NTPStatus(rctx)
		if err != nil {
			fail("ntpstatus", err)
			return
		}
		v.NTPStatus = st
	})
	run(func() {
		d, err := c.PasswordMaxAge(rctx)
		if err != nil {
			fail("maxage", err)
			return
		}
		v.MaxAge = fmtMaxAge(v.Lang, d)
		v.MaxAgeDays = strconv.Itoa(d)
	})
	run(func() {
		u, err := c.ResourceUsage(rctx)
		if err != nil {
			fail("resources", err)
			return
		}
		v.CPU = fmt.Sprintf("%d%% · %d vCPU", u.CPUTotalUsage, u.CPUCount)
		v.RAM = fmtBytes(u.TotalRAM-u.FreeRAM) + " / " + fmtBytes(u.TotalRAM)
		v.Load = fmt.Sprintf("%.2f %.2f %.2f", u.LoadAverage1Min, u.LoadAverage5Min, u.LoadAverage15Min)
		v.StorageWarn = u.IsStorageThresholdExceeded
	})
	run(func() {
		gs, err := c.Volumes(rctx)
		if err != nil {
			fail("volumes", err)
			return
		}
		var out []hmcVolume
		for _, g := range gs {
			for _, it := range g.Items {
				name := it.DisplayName
				if name == "" {
					name = it.Name
				}
				if len(it.MountPoints) > 0 {
					name += " (" + strings.Join(it.MountPoints, ", ") + ")"
				}
				out = append(out, hmcVolume{Name: name, Used: fmtBytes(it.UsedSizeBytes), Total: fmtBytes(it.TotalSizeBytes)})
			}
		}
		v.Volumes = out
	})
	fwd := func(card string, get func(context.Context) (hmc.ForwardingStatus, error), dst *string) {
		run(func() {
			f, err := get(rctx)
			if err != nil {
				fail(card, err)
				return
			}
			*dst = f.Status
			if *dst == "" {
				*dst = "-"
			}
		})
	}
	fwd("syslog", c.Syslog, &v.Syslog)
	fwd("nodeexp", c.NodeExporter, &v.NodeExp)
	run(func() {
		l, err := c.Services(rctx)
		if err != nil {
			fail("services", err)
			return
		}
		v.ServicesN = len(l.Results)
		for _, sv := range l.Results {
			switch strings.ToLower(sv.Activity) {
			case "running", "active":
				v.ServicesUp++
			case "stopped", "inactive":
				v.ServicesOff = append(v.ServicesOff, hmcService{Name: sv.Name, Activity: sv.Activity})
			default:
				v.ServicesOff = append(v.ServicesOff, hmcService{Name: sv.Name, Activity: sv.Activity, Warn: true})
			}
		}
	})
	run(func() {
		l, err := c.Events(rctx)
		if err != nil {
			fail("events", err)
			return
		}
		for _, e := range l.Results {
			text := e.Description
			if text == "" {
				text = e.EventType
			}
			v.Events = append(v.Events, hmcEvent{Time: fmtUnix(e.TimestampUtc), Severity: e.Severity, User: e.UserName, Text: text})
		}
	})
	run(func() { hmcReadBundles(rctx, c, v, fail) })
	wg.Wait()

	// Compare with the NTP servers of the build, when the output still exists.
	if _, ok := v.Errs["ntp"]; !ok {
		if cfg, ok := s.outputConfigOf(v.T.OutputID); ok && len(cfg.NtpServer) > 0 {
			v.BuildNTP = append([]string(nil), cfg.NtpServer...)
			v.NTPDiffers = !sameSet(v.BuildNTP, v.NTPServers)
		}
	}
}

func (s *Server) outputConfigOf(outputID string) (config.Config, bool) {
	if outputID == "" {
		return config.Config{}, false
	}
	cfg, _, _, ok := loadOutputConfig(filepath.Join(s.deps.DataDir, "output", filepath.Base(outputID)))
	return cfg, ok
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, x := range a {
		seen[strings.ToLower(strings.TrimSpace(x))]++
	}
	for _, x := range b {
		k := strings.ToLower(strings.TrimSpace(x))
		if seen[k] == 0 {
			return false
		}
		seen[k]--
	}
	return true
}

// renderFragment executes a named template of the deploy detail set and
// writes it with status 200.
func (s *Server) renderFragment(w http.ResponseWriter, r *http.Request, name string, data any) {
	lang := langFromRequest(r)
	set, ok := s.templates[lang]
	if !ok {
		set = s.templates[defaultLang]
	}
	t, ok := set["views/deploy_detail.html"]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("hmc: render %s: %v", name, err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) hmcRespond(w http.ResponseWriter, r *http.Request, t hmcTarget, notice string, ok bool) {
	v := &hmcView{T: t, Lang: langFromRequest(r), CanPaste: s.deps.HMCKeys != nil, Notice: notice, NoticeOK: ok}
	s.hmcLoad(r.Context(), v)
	s.renderFragment(w, r, "hmc_node", v)
}

// handleHMCNode: GET /deploy/{id}/nodes/{n}/host.
func (s *Server) handleHMCNode(w http.ResponseWriter, r *http.Request) {
	t, ok := s.hmcNodeOf(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.hmcRespond(w, r, t, "", false)
}

// handleHMCPasteKey: POST /deploy/{id}/nodes/{n}/host/key. The key is checked
// with keys/self before it is stored; it is never sent back to the browser.
func (s *Server) handleHMCPasteKey(w http.ResponseWriter, r *http.Request) {
	t, ok := s.hmcNodeOf(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	lang := langFromRequest(r)
	ks := s.deps.HMCKeys
	if ks == nil {
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.no_store"), false)
		return
	}
	key := strings.TrimSpace(r.FormValue("key"))
	if !config.AutomationKeyRe.MatchString(key) {
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.bad_format"), false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), hmcProbeTimeout)
	info, err := s.hmcClient(t.IP, key).KeySelf(ctx)
	cancel()
	if err != nil {
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.refused")+" "+hmcErrText(lang, err), false)
		return
	}
	rec := hmc.KeyRecord{Source: hmc.SourcePasted, Scopes: info.Permission.Scopes}
	if info.ExpiresUtcUnix > 0 {
		rec.ExpiresAt = time.Unix(info.ExpiresUtcUnix, 0).UTC()
	}
	if err := ks.Put(t.DeployID, t.N, rec, key); err != nil {
		log.Printf("hmc: store pasted key %s/%d: %v", t.DeployID, t.N, err)
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.save_failed"), false)
		return
	}
	s.audit(t, "pasted a Host Management API key ending in "+hmc.Last4(key))
	s.hmcRespond(w, r, t, translate(lang, "hmc.key.saved"), true)
}

// handleHMCForgetKey: POST /deploy/{id}/nodes/{n}/host/forget. Pasted keys
// only: the key is revoked on the appliance, then its file is deleted, also
// when the revoke fails.
func (s *Server) handleHMCForgetKey(w http.ResponseWriter, r *http.Request) {
	t, ok := s.hmcNodeOf(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	lang := langFromRequest(r)
	ks := s.deps.HMCKeys
	if ks == nil {
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.no_store"), false)
		return
	}
	rec, key, err := ks.Get(t.DeployID, t.N)
	if err != nil || rec.Source != hmc.SourcePasted {
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.forget_pasted_only"), false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), hmcProbeTimeout)
	rerr := s.hmcClient(t.IP, key).RevokeSelf(ctx)
	cancel()
	if err := ks.Delete(t.DeployID, t.N); err != nil {
		log.Printf("hmc: delete key %s/%d: %v", t.DeployID, t.N, err)
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.save_failed"), false)
		return
	}
	if rerr != nil {
		s.audit(t, "forgot the pasted Host Management API key (revoke failed: "+hmcErrText("en", rerr)+")")
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.forgot_not_revoked")+" "+hmcErrText(lang, rerr), false)
		return
	}
	s.audit(t, "revoked and forgot the pasted Host Management API key")
	s.hmcRespond(w, r, t, translate(lang, "hmc.key.forgot"), true)
}

// audit writes one line about a Host management action to the deployment log.
func (s *Server) audit(t hmcTarget, what string) {
	line := fmt.Sprintf("Host management · %s: %s.", t.Hostname, what)
	if err := s.deps.DeployManager.AppendAudit(t.DeployID, line); err != nil {
		log.Printf("hmc: audit %s: %v", t.DeployID, err)
	}
}

// hmcReadBundles fills the support bundle card.
func hmcReadBundles(ctx context.Context, c *hmc.Client, v *hmcView, fail func(string, error)) {
	bs, err := c.SupportBundles(ctx)
	if err != nil {
		fail("bundles", err)
		return
	}
	for _, b := range bs {
		hb := hmcBundle{ID: b.ID, Status: b.Status, Finished: fmtUnix(b.FinishTimeUtc), Error: b.ErrorMessage}
		if b.FileSize > 0 {
			hb.Size = fmtBytes(b.FileSize)
		}
		if b.Status == "InProgress" {
			v.BundleRunning = true
		}
		v.Bundles = append(v.Bundles, hb)
	}
}
