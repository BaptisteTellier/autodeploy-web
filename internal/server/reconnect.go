package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
)

// A deployment reloaded after a restart has lost its hypervisor client and its
// spec (they held passwords, which are never persisted). Remove, Retry and
// Re-wire rebuild them from the recorded form snapshot plus a password: the one
// typed in the reconnect dialog, or the one of the saved connection named in
// the snapshot, used only for the snapshot's host and user.

// reconnectSecretKeys are the password fields the reconnect dialog may post.
// None of them is in the form snapshot.
var reconnectSecretKeys = []string{
	"pve_password", "pve_token_secret", "vs_password", "hv_password", "nx_password", "xen_password", "ws_password",
	"target_password", "wire_node_exporter_pass", "wire_s3_access_key", "wire_s3_secret_key",
}

// snapshotForm rebuilds the deploy-form values of a recorded deployment.
func snapshotForm(f deploy.FormSnapshot) url.Values {
	v := url.Values{}
	for k, s := range f.Text {
		v.Set(k, s)
	}
	for k, b := range f.Checks {
		if b {
			v.Set(k, "1")
		}
	}
	v.Set("kind", f.Kind)
	v.Set("provider", f.Provider)
	for k, b := range map[string]bool{"remote_ks": f.RemoteKS, "wire": f.Wire, "power_on": f.PowerOn} {
		if b {
			v.Set(k, "1")
		}
	}
	v.Set("node_count", strconv.Itoa(len(f.NodeOutputs)))
	for i, o := range f.NodeOutputs {
		v.Set(fmt.Sprintf("node_%d_output", i), o)
	}
	for i, b := range f.NodeBoots {
		if b != "" {
			v.Set(fmt.Sprintf("node_%d_bootcmd", i), b)
		}
	}
	return v
}

// reconnectRequest builds a deploy-form request from the snapshot of v, the
// passwords posted with r, and the saved connections the snapshot names.
func (s *Server) reconnectRequest(r *http.Request, v deploy.View) (*http.Request, error) {
	_ = r.ParseMultipartForm(1 << 20)
	form := snapshotForm(v.Form)
	for _, k := range reconnectSecretKeys {
		if x := r.FormValue(k); x != "" {
			form.Set(k, x)
		}
	}
	sub, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/deploy", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	sub.Host = r.Host
	sub.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sub.Header.Set("Accept-Language", r.Header.Get("Accept-Language"))
	for _, ck := range r.Cookies() { // keeps the UI language of the messages
		sub.AddCookie(ck)
	}
	if err := sub.ParseForm(); err != nil {
		return nil, err
	}
	s.fillSavedSecrets(sub)
	return sub, nil
}

func snapshotProvider(f deploy.FormSnapshot) string {
	return strDefault(strings.TrimSpace(f.Provider), string(hypervisor.ProviderProxmox))
}

// hvSecretKeys returns the hypervisor password fields the snapshot needs: the
// token secret for a Proxmox token, otherwise the password of the user.
func hvSecretKeys(f deploy.FormSnapshot) []string {
	p := snapshotProvider(f)
	_, _, secrets, _ := deploy.ConnFields(p)
	var keys []string
	for _, sec := range secrets {
		if p == "proxmox" && (sec.Key == "pve_token_secret") != (f.Text["pve_token_id"] != "") {
			continue
		}
		keys = append(keys, sec.Key)
	}
	return keys
}

// wireSecretKeys returns the wiring passwords a Retry or Re-wire of the
// snapshot needs (they are never recorded).
func wireSecretKeys(f deploy.FormSnapshot) []string {
	if !f.Wire {
		return nil
	}
	standalone := f.Kind == "proxy" || f.Kind == "hr"
	var keys []string
	if standalone {
		if f.Text["target_deploy_id"] == "" {
			keys = append(keys, "target_password")
		}
		return keys
	}
	if f.Checks["wire_advanced"] {
		if f.Checks["wire_node_exporter"] {
			keys = append(keys, "wire_node_exporter_pass")
		}
		if f.Checks["wire_s3"] && f.Text["wire_s3_bucket"] != "" {
			keys = append(keys, "wire_s3_access_key", "wire_s3_secret_key")
		}
	}
	return keys
}

// hasHVSecret reports whether the rebuilt request carries a hypervisor password.
func hasHVSecret(sub *http.Request, v deploy.View) bool {
	for _, k := range hvSecretKeys(v.Form) {
		if sub.Form.Get(k) != "" {
			return true
		}
	}
	return false
}

// reconnectInfo is what the deployment page needs for its reconnect dialog:
// the password fields to ask (those no saved connection fills).
type reconnectInfo struct {
	HV      []string // hypervisor password fields to type
	HVSaved bool     // a saved connection provides the hypervisor password
	Wire    []string // wiring passwords to type for Retry / Re-wire
}

func (s *Server) reconnectFor(r *http.Request, v deploy.View) reconnectInfo {
	var ri reconnectInfo
	probe, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/deploy", strings.NewReader(snapshotForm(v.Form).Encode()))
	if err != nil {
		return ri
	}
	probe.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_ = probe.ParseForm()
	s.fillSavedSecrets(probe)
	ri.HVSaved = hasHVSecret(probe, v)
	if !ri.HVSaved {
		ri.HV = hvSecretKeys(v.Form)
	}
	for _, k := range wireSecretKeys(v.Form) {
		if probe.Form.Get(k) == "" {
			ri.Wire = append(ri.Wire, k)
		}
	}
	return ri
}

// reconnectHV gives a reloaded deployment a hypervisor client again, after a
// connection test so a wrong password does not mark its VMs as kept. ok is
// false when no password is available: the caller keeps the old behaviour.
func (s *Server) reconnectHV(w http.ResponseWriter, r *http.Request, v deploy.View) (handled, ok bool) {
	sub, err := s.reconnectRequest(r, v)
	if err != nil || !hasHVSecret(sub, v) {
		return false, false
	}
	lang := langFromRequest(r)
	provider := hypervisor.Provider(snapshotProvider(v.Form))
	if msg := s.testHV(sub, string(provider)); msg != "" {
		http.Error(w, translate(lang, "deploy.reconnect_failed")+" "+msg, http.StatusUnprocessableEntity)
		return true, false
	}
	hv, err := buildHypervisor(provider, sub)
	if err != nil {
		http.Error(w, translate(lang, "deploy.err_destination")+err.Error(), http.StatusBadRequest)
		return true, false
	}
	if err := s.deps.DeployManager.AttachHV(v.ID, hv); err != nil && err != deploy.ErrHasClient {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return true, false
	}
	return false, true
}

// testHV runs the connection test on the rebuilt request; it returns "" when
// the hypervisor accepted the credentials (or has no test).
func (s *Server) testHV(sub *http.Request, provider string) string {
	if provider == "nutanix" || provider == "xcpng" {
		return ""
	}
	rec := &jsonRecorder{h: http.Header{}, code: http.StatusOK}
	s.handleHypervisorDiscover(rec, sub)
	var res struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if json.Unmarshal(rec.body.Bytes(), &res) != nil {
		return "no answer"
	}
	if !res.OK {
		return res.Message
	}
	return ""
}

// reconnectSpec rebuilds the full spec of a reloaded deployment and attaches
// it, for Retry (fresh nodes) or Re-wire (keepRefs: the recorded VM ids and
// IPs). It writes the error and returns false on a problem.
func (s *Server) reconnectSpec(w http.ResponseWriter, r *http.Request, v deploy.View, keepRefs bool) bool {
	lang := langFromRequest(r)
	sub, err := s.reconnectRequest(r, v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	if !hasHVSecret(sub, v) {
		http.Error(w, translate(lang, "deploy.reconnect_need_pw"), http.StatusUnprocessableEntity)
		return false
	}
	if msg := s.testHV(sub, snapshotProvider(v.Form)); msg != "" {
		http.Error(w, translate(lang, "deploy.reconnect_failed")+" "+msg, http.StatusUnprocessableEntity)
		return false
	}
	spec, code, msg := s.buildDeploySpec(sub)
	if code != 0 {
		http.Error(w, msg, code)
		return false
	}
	if keepRefs {
		for i := range spec.Nodes {
			if i < len(v.Nodes) {
				spec.Nodes[i].Ref = hypervisor.VMRef{ID: v.Nodes[i].VMID, Node: sub.Form.Get("pve_node")}
				if v.Nodes[i].IP != "" {
					spec.Nodes[i].IP = v.Nodes[i].IP
				}
			}
		}
	}
	if err := s.deps.DeployManager.AttachSpec(v.ID, spec); err != nil && err != deploy.ErrHasClient {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	return true
}
