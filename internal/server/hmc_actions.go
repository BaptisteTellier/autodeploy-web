package server

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
	"github.com/BaptisteTellier/autodeploy-web/internal/hostsetup"
)

// Write actions of the Host management block (stage 5). Like the block
// itself, every action answers the re-rendered fragment with status 200.

const hmcActionTimeout = 20 * time.Second

// hmcAction is one write action. run returns the audit text (English).
type hmcAction struct {
	risky bool // needs the node's hostname typed to confirm
	power bool // reboot or shutdown: the appliance goes away, skip the re-read
	run   func(ctx context.Context, c *hmc.Client, r *http.Request) (string, error)
}

// errHMCInput is an invalid form value; its text is an i18n key.
type errHMCInput string

func (e errHMCInput) Error() string { return string(e) }

var ntpHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.\-:]*[A-Za-z0-9])?$`)

var hmcActions = map[string]hmcAction{
	"ntp": {run: func(ctx context.Context, c *hmc.Client, r *http.Request) (string, error) {
		var names []string
		for _, f := range strings.FieldsFunc(r.FormValue("servers"), func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' || r == '\r' || r == '\t' }) {
			if !ntpHostRe.MatchString(f) || len(f) > 253 {
				return "", errHMCInput("hmc.act.err_ntp")
			}
			names = append(names, f)
		}
		if len(names) == 0 || len(names) > 10 {
			return "", errHMCInput("hmc.act.err_ntp")
		}
		cur, err := c.NTP(ctx)
		if err != nil {
			return "", err
		}
		opts := map[string][]string{}
		for _, s := range cur.Servers {
			opts[strings.ToLower(s.Server)] = s.Options
		}
		var cfg hmc.NTPConfig
		for _, n := range names {
			o := opts[strings.ToLower(n)]
			if o == nil {
				o = []string{}
			}
			cfg.Servers = append(cfg.Servers, hmc.NTPServer{Type: "server", Server: n, Options: o})
		}
		return "set the NTP servers to " + strings.Join(names, ", "), c.SetNTP(ctx, cfg)
	}},
	"ntp-sync": {run: func(ctx context.Context, c *hmc.Client, _ *http.Request) (string, error) {
		return "asked for an NTP sync", c.SyncNTP(ctx)
	}},
	"timezone": {run: func(ctx context.Context, c *hmc.Client, r *http.Request) (string, error) {
		tz := strings.TrimSpace(r.FormValue("timezone"))
		list, err := c.Timezones(ctx)
		if err != nil {
			return "", err
		}
		ok := false
		for _, v := range list {
			ok = ok || v == tz
		}
		if !ok {
			return "", errHMCInput("hmc.err.timezone")
		}
		return "set the timezone to " + tz, c.SetTimezone(ctx, tz)
	}},
	"max-age": {risky: true, run: func(ctx context.Context, c *hmc.Client, r *http.Request) (string, error) {
		n, err := strconv.Atoi(strings.TrimSpace(r.FormValue("days")))
		if err != nil || !hostsetup.ValidMaxAge(n) {
			return "", errHMCInput("hmc.err.max_age")
		}
		return fmt.Sprintf("set the password maximum age to %d days", n), c.SetPasswordMaxAge(ctx, n)
	}},
	"rescan": {run: func(ctx context.Context, c *hmc.Client, _ *http.Request) (string, error) {
		return "started a storage rescan", c.RescanStorage(ctx)
	}},
	"reboot": {risky: true, power: true, run: func(ctx context.Context, c *hmc.Client, _ *http.Request) (string, error) {
		return "asked the appliance to reboot", c.Reboot(ctx)
	}},
	"shutdown": {risky: true, power: true, run: func(ctx context.Context, c *hmc.Client, _ *http.Request) (string, error) {
		return "asked the appliance to shut down", c.Shutdown(ctx)
	}},
	"bundle-create": {run: func(ctx context.Context, c *hmc.Client, _ *http.Request) (string, error) {
		id, err := c.CreateSupportBundle(ctx)
		return "started a support bundle " + id, err
	}},
	"bundle-delete": {run: func(ctx context.Context, c *hmc.Client, r *http.Request) (string, error) {
		id := strings.TrimSpace(r.FormValue("bundle"))
		if !hmcIDRe.MatchString(id) {
			return "", errHMCInput("hmc.act.err_bundle")
		}
		return "deleted the support bundle " + id, c.DeleteSupportBundle(ctx, id)
	}},
	"hardware": {run: func(ctx context.Context, c *hmc.Client, _ *http.Request) (string, error) {
		return "started a hardware report", c.StartHardwareReport(ctx)
	}},
}

var hmcIDRe = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,64}$`)

// hmcNodeClient returns the client of a node, or false with no key.
func (s *Server) hmcNodeClient(t hmcTarget) (*hmc.Client, bool) {
	key, ok := s.hmcKey(t.DeployID, t.N)
	if !ok {
		return nil, false
	}
	return s.hmcClient(t.IP, key), true
}

// handleHMCAction: POST /deploy/{id}/nodes/{n}/host/action/{name}.
func (s *Server) handleHMCAction(w http.ResponseWriter, r *http.Request) {
	t, ok := s.hmcNodeOf(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	a, ok := hmcActions[r.PathValue("name")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	lang := langFromRequest(r)
	if a.risky && !strings.EqualFold(strings.TrimSpace(r.FormValue("confirm")), t.Hostname) {
		s.hmcRespond(w, r, t, translate(lang, "hmc.act.err_confirm"), false)
		return
	}
	c, ok := s.hmcNodeClient(t)
	if !ok {
		s.hmcRespond(w, r, t, translate(lang, "hmc.key.none"), false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), hmcActionTimeout)
	what, err := a.run(ctx, c, r)
	cancel()
	if what == "" {
		what = "action " + r.PathValue("name")
	}
	if err != nil {
		if in, ok := err.(errHMCInput); ok {
			s.hmcRespond(w, r, t, translate(lang, string(in)), false)
			return
		}
		s.audit(t, what+" — failed: "+hmcErrText("en", err))
		s.hmcRespond(w, r, t, translate(lang, "hmc.act.failed")+" "+hmcErrText(lang, err), false)
		return
	}
	s.audit(t, what)
	if a.power {
		// The appliance is going away: do not read it again now.
		v := &hmcView{T: t, Lang: lang, CanPaste: s.deps.HMCKeys != nil, Notice: translate(lang, "hmc.act.power_done"), NoticeOK: true, HMCURL: "https://" + t.IP + ":" + hmc.Port}
		s.renderFragment(w, r, "hmc_node", v)
		return
	}
	s.hmcRespond(w, r, t, translate(lang, "hmc.act.done"), true)
}

// handleHMCBundles: GET /deploy/{id}/nodes/{n}/host/bundles, the bundle
// card alone. It polls itself while a bundle is being created.
func (s *Server) handleHMCBundles(w http.ResponseWriter, r *http.Request) {
	t, ok := s.hmcNodeOf(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	v := &hmcView{T: t, Lang: langFromRequest(r), Errs: map[string]string{}, Loaded: true}
	if c, ok := s.hmcNodeClient(t); ok {
		ctx, cancel := context.WithTimeout(r.Context(), hmcProbeTimeout*2)
		hmcReadBundles(ctx, c, v, func(card string, err error) { v.Errs[card] = hmcErrText(v.Lang, err) })
		cancel()
	} else {
		v.Errs["bundles"] = translate(v.Lang, "hmc.key.none")
	}
	s.renderFragment(w, r, "hmc_bundles", v)
}

// handleHMCDownload streams a support bundle or the hardware report from the
// appliance to the browser without holding it in memory.
func (s *Server) handleHMCDownload(w http.ResponseWriter, r *http.Request) {
	t, ok := s.hmcNodeOf(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	c, ok := s.hmcNodeClient(t)
	if !ok {
		http.Error(w, translate(langFromRequest(r), "hmc.key.none"), http.StatusConflict)
		return
	}
	var (
		dl   *hmc.Download
		err  error
		name string
	)
	if id := r.PathValue("bid"); id != "" {
		if !hmcIDRe.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		dl, err = c.OpenSupportBundle(r.Context(), id)
		name = "support-bundle-" + t.Hostname + "-" + id
	} else {
		dl, err = c.OpenHardwareReport(r.Context())
		name = "hardware-report-" + t.Hostname
	}
	if err != nil {
		// Never 401: that would send the browser to the login page.
		http.Error(w, hmcErrText(langFromRequest(r), err), http.StatusBadGateway)
		return
	}
	defer dl.Body.Close()
	name += hmcExt(dl.Type)
	ct := dl.Type
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", `attachment; filename="`+safeFileName(name)+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if dl.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(dl.Size, 10))
	}
	n, err := io.Copy(w, dl.Body)
	if err != nil {
		log.Printf("hmc: download %s after %d bytes: %v", name, n, err)
		return
	}
	s.audit(t, "downloaded "+name)
}

func hmcExt(ct string) string {
	switch {
	case strings.Contains(ct, "zip") && !strings.Contains(ct, "gzip"):
		return ".zip"
	case strings.Contains(ct, "gzip"):
		return ".tar.gz"
	case strings.Contains(ct, "json"):
		return ".json"
	case strings.Contains(ct, "text"):
		return ".txt"
	}
	return ".bin"
}

var unsafeNameRe = regexp.MustCompile(`[^A-Za-z0-9._\-]`)

func safeFileName(n string) string { return unsafeNameRe.ReplaceAllString(n, "_") }
