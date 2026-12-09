package server

import (
	"errors"
	"log"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
	"github.com/BaptisteTellier/autodeploy-web/internal/hostsetup"
)

// hmcTimezones is the deploy form's timezone list: config.Timezones without
// the "custom" entry. The appliance checks the value again at Finish.
func hmcTimezones() []config.NamedOption {
	var out []config.NamedOption
	for _, o := range config.Timezones {
		if o.Value != "custom" && o.Value != "" {
			out = append(out, o)
		}
	}
	return out
}

func validHMCTimezone(tz string) bool {
	for _, o := range hmcTimezones() {
		if o.Value == tz {
			return true
		}
	}
	return false
}

// hostSetupFromForm reads the deploy form's host settings. nodeTZ holds the
// build Timezone of each seed node by index: it is the default when the form
// leaves hmc_timezone empty (rule G1, one value with two appliers). It returns
// a nil step when nothing is to be applied, or a translated error message.
func (s *Server) hostSetupFromForm(r interface{ FormValue(string) string }, nodeTZ map[int]string, lang string) (deploy.HostSetup, string) {
	st := hostsetup.Settings{NodeTimezones: nodeTZ}
	if tz := strings.TrimSpace(r.FormValue("hmc_timezone")); tz != "" {
		if !validHMCTimezone(tz) {
			return nil, translate(lang, "hmc.err.timezone")
		}
		st.Timezone = tz
	}
	if v := strings.TrimSpace(r.FormValue("hmc_max_age")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || !hostsetup.ValidMaxAge(n) {
			return nil, translate(lang, "hmc.err.max_age")
		}
		st.MaxAgeDays = &n
	}
	if st.Empty() {
		return nil, ""
	}
	return hostsetup.New(st, s.hmcKey), ""
}

// hmcKey finds the HMC key of node n of a deployment: the key store first,
// then the automation user of the node's build output, which is then copied
// into the store (Source "build") so the key survives the output's deletion.
func (s *Server) hmcKey(deployID string, n int) (string, bool) {
	if ks := s.deps.HMCKeys; ks != nil {
		if _, key, err := ks.Get(deployID, n); err == nil {
			return key, true
		} else if !errors.Is(err, hmc.ErrNoStoredKey) {
			log.Printf("hmc: key store %s/%d: %v", deployID, n, err)
		}
	}
	if s.deps.DeployManager == nil {
		return "", false
	}
	d, ok := s.deps.DeployManager.Get(deployID)
	if !ok {
		return "", false
	}
	v := d.View()
	if n < 0 || n >= len(v.Nodes) || v.Nodes[n].OutputID == "" {
		return "", false
	}
	cfg, _, _, ok := loadOutputConfig(filepath.Join(s.deps.DataDir, "output", filepath.Base(v.Nodes[n].OutputID)))
	if !ok {
		return "", false
	}
	key, ok := config.AutomationKey(cfg)
	if !ok {
		return "", false
	}
	if ks := s.deps.HMCKeys; ks != nil {
		a := config.AutomationOf(cfg)
		if err := ks.Put(deployID, n, hmc.KeyRecord{Source: hmc.SourceBuild, Scopes: a.Scopes}, key); err != nil {
			log.Printf("hmc: copy build key %s/%d: %v", deployID, n, err)
		}
	}
	return key, true
}

// sweepHMCKeys removes key folders whose deployment record no longer exists.
func (s *Server) sweepHMCKeys() {
	if s.deps.HMCKeys == nil || s.deps.DeployManager == nil {
		return
	}
	SweepHMCKeys(s.deps.HMCKeys, s.deps.DeployManager)
}

// SweepHMCKeys is the clean-up run at start-up and after a delete.
func SweepHMCKeys(ks *hmc.KeyStore, m *deploy.Manager) {
	if ks == nil || m == nil {
		return
	}
	if n, err := ks.Sweep(func(id string) bool { _, ok := m.Get(id); return ok }); err != nil {
		log.Printf("hmc: key sweep: %v", err)
	} else if n > 0 {
		log.Printf("hmc: removed %d orphan key folder(s)", n)
	}
}

// seedTZ is the build Timezone of a seed output ("" for a legacy output, whose
// timezone is baked into the ISO and not applied again after boot).
func seedTZ(m config.Method, c config.Config) string {
	if m != config.MethodSeed {
		return ""
	}
	return c.Timezone
}
