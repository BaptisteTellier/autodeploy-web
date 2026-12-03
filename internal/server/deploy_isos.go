package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
)

// handleHypervisorISOs lists the ISO files already in the hypervisor's ISO
// library, so the deploy form can offer them as installers: the deployment
// uses an ISO found there by name and copies the local one only when absent.
// The configuration disks autodeploy-web uploads itself (adw-*) are left out.
func (s *Server) handleHypervisorISOs(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseMultipartForm(8 << 20)
	s.fillSavedSecrets(r)
	type result struct {
		OK      bool     `json:"ok"`
		Message string   `json:"message"`
		ISOs    []string `json:"isos"`
	}
	provider := hypervisor.Provider(strDefault(strings.TrimSpace(r.FormValue("provider")), string(hypervisor.ProviderProxmox)))
	// Listing needs only the ISO storage: do not require the VM storage yet.
	if provider == hypervisor.ProviderProxmox && strings.TrimSpace(r.FormValue("pve_storage")) == "" {
		r.Form.Set("pve_storage", r.FormValue("pve_iso_storage"))
	}
	if provider == hypervisor.ProviderVSphere && strings.TrimSpace(r.FormValue("vs_datastore")) == "" {
		r.Form.Set("vs_datastore", r.FormValue("vs_iso_datastore"))
	}
	hv, err := buildHypervisor(provider, r)
	if err != nil {
		writeJSONStatus(w, http.StatusOK, result{Message: err.Error(), ISOs: []string{}})
		return
	}
	lister, ok := hv.(hypervisor.ISOLister)
	if !ok {
		writeJSONStatus(w, http.StatusOK, result{Message: "this hypervisor cannot list its ISOs", ISOs: []string{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	names, err := lister.ListISOs(ctx)
	if err != nil {
		writeJSONStatus(w, http.StatusOK, result{Message: err.Error(), ISOs: []string{}})
		return
	}
	out := []string{}
	for _, n := range names {
		if !strings.HasPrefix(n, "adw-") {
			out = append(out, n)
		}
	}
	writeJSONStatus(w, http.StatusOK, result{OK: true, ISOs: out})
}
