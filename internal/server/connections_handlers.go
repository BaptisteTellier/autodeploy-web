package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

// Saved connections: the hypervisor or Veeam identity fields of the deploy
// form, kept under a name, with the passwords sealed (secretbox) only when the
// user ticks "Save password". No handler ever returns a password: the server
// fills an empty password field itself (fillSavedSecrets) when the request
// names a connection and still targets the host and user it was saved for.

// connSpecJS is the allow-list the deploy form needs to fill its fields.
type connSpecJS struct {
	Fields  []string `json:"fields"`
	Checks  []string `json:"checks"`
	Secrets []string `json:"secrets"`
}

func connSpecsJS() map[string]connSpecJS {
	out := map[string]connSpecJS{}
	for _, p := range []string{"proxmox", "vsphere", "hyperv", "nutanix", "xcpng", "workstation", "vbr"} {
		f, c, sec, _ := deploy.ConnFields(p)
		js := connSpecJS{Fields: f, Checks: c}
		for _, s := range sec {
			js.Secrets = append(js.Secrets, s.Key)
		}
		out[p] = js
	}
	return out
}

func (s *Server) listConnections() []deploy.ConnectionInfo {
	if s.deps.Connections == nil {
		return []deploy.ConnectionInfo{}
	}
	list, err := s.deps.Connections.List()
	if err != nil || list == nil {
		return []deploy.ConnectionInfo{}
	}
	return list
}

// fillSavedSecrets fills the empty password fields of r from the saved
// connections the form names ("connection" for the hypervisor, and
// "target_connection" for the target VBR). A saved password is sealed with
// the host and user it was saved for, so it is only used when the request
// still targets them: after an edited URL or user the field stays empty.
func (s *Server) fillSavedSecrets(r *http.Request) {
	if s.deps.Connections == nil {
		return
	}
	_ = r.ParseMultipartForm(32 << 20) // also parses url-encoded bodies
	if r.Form == nil {
		return
	}
	fill := func(field, provider string) {
		name := strings.TrimSpace(r.Form.Get(field))
		if name == "" {
			return
		}
		c, err := s.deps.Connections.Get(name)
		if err != nil || c.Provider != provider {
			return
		}
		_, _, secrets, _ := deploy.ConnFields(provider)
		for _, sec := range secrets {
			if r.Form.Get(sec.Key) != "" || !slices.Contains(c.Saved, sec.Key) {
				continue
			}
			v, err := s.deps.Connections.Secret(name, sec.Key, strings.TrimSpace(r.Form.Get(sec.HostKey)), strings.TrimSpace(r.Form.Get(sec.UserKey)))
			if err == nil {
				r.Form.Set(sec.Key, v)
			}
		}
	}
	provider := strings.TrimSpace(r.Form.Get("provider"))
	if provider == "" {
		provider = "proxmox"
	}
	fill("connection", provider)
	fill("target_connection", "vbr")
}

// handleConnectionsPage renders the Library > Connections page.
func (s *Server) handleConnectionsPage(w http.ResponseWriter, r *http.Request) {
	type row struct {
		deploy.ConnectionInfo
		Host, User string
	}
	var rows []row
	for _, c := range s.listConnections() {
		rw := row{ConnectionInfo: c}
		if _, _, sec, ok := deploy.ConnFields(c.Provider); ok && len(sec) > 0 {
			rw.Host, rw.User = c.Fields[sec[0].HostKey], c.Fields[sec[0].UserKey]
		}
		rows = append(rows, rw)
	}
	s.render(w, r, "views/connections.html", map[string]any{
		"Connections":      rows,
		"CanSavePasswords": s.deps.Connections.CanSavePasswords(),
	})
}

// handleListConnections returns the saved connections as JSON (no passwords).
func (s *Server) handleListConnections(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSONStatus(w, http.StatusOK, s.listConnections())
}

// handleSaveConnection saves the connection fields of the posted deploy form
// under connection_name. kind is "hypervisor" (the provider comes from the
// form) or "veeam". The passwords are saved only when save_password is set;
// without it, any saved password of that connection is forgotten.
func (s *Server) handleSaveConnection(w http.ResponseWriter, r *http.Request) {
	lang := langFromRequest(r)
	if s.deps.Connections == nil {
		http.Error(w, translate(lang, "deploy.err_unavailable"), http.StatusServiceUnavailable)
		return
	}
	_ = r.ParseMultipartForm(8 << 20)
	name := strings.TrimSpace(r.FormValue("connection_name"))
	provider := "vbr"
	if r.FormValue("kind") != deploy.ConnVeeam {
		provider = strings.TrimSpace(r.FormValue("provider"))
	}
	fieldKeys, checkKeys, secrets, ok := deploy.ConnFields(provider)
	if !ok || provider == "" {
		http.Error(w, "unknown provider", http.StatusBadRequest)
		return
	}
	fields, checks, plain := map[string]string{}, map[string]bool{}, map[string]string{}
	for _, k := range fieldKeys {
		fields[k] = r.FormValue(k)
	}
	for _, k := range checkKeys {
		checks[k] = r.FormValue(k) != ""
	}
	savePw := r.FormValue("save_password") != ""
	if savePw {
		for _, sec := range secrets {
			plain[sec.Key] = r.FormValue(sec.Key)
		}
	}
	err := s.deps.Connections.Save(name, provider, fields, checks, plain)
	if err == nil && !savePw {
		err = s.deps.Connections.ForgetSecrets(name)
	}
	if errors.Is(err, deploy.ErrNoSecretStore) {
		http.Error(w, translate(lang, "conn.no_key"), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c, _ := s.deps.Connections.Get(name)
	writeJSONStatus(w, http.StatusOK, c)
}

func (s *Server) connectionOr404(w http.ResponseWriter, r *http.Request) (deploy.ConnectionInfo, bool) {
	if s.deps.Connections == nil {
		http.NotFound(w, r)
		return deploy.ConnectionInfo{}, false
	}
	c, err := s.deps.Connections.Get(r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return deploy.ConnectionInfo{}, false
	}
	return c, true
}

// handleForgetConnectionSecrets removes the saved passwords of a connection.
func (s *Server) handleForgetConnectionSecrets(w http.ResponseWriter, r *http.Request) {
	c, ok := s.connectionOr404(w, r)
	if !ok {
		return
	}
	if err := s.deps.Connections.ForgetSecrets(c.Name); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteConnection removes a saved connection.
func (s *Server) handleDeleteConnection(w http.ResponseWriter, r *http.Request) {
	c, ok := s.connectionOr404(w, r)
	if !ok {
		return
	}
	if err := s.deps.Connections.Delete(c.Name); err != nil && !errors.Is(err, os.ErrNotExist) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// jsonRecorder captures the JSON answer of an in-process handler call.
type jsonRecorder struct {
	h    http.Header
	code int
	body bytes.Buffer
}

func (j *jsonRecorder) Header() http.Header         { return j.h }
func (j *jsonRecorder) Write(b []byte) (int, error) { return j.body.Write(b) }
func (j *jsonRecorder) WriteHeader(code int)        { j.code = code }

// handleTestSavedConnection runs the deploy form's connection test with the
// saved fields and password, records the result and returns it.
func (s *Server) handleTestSavedConnection(w http.ResponseWriter, r *http.Request) {
	c, ok := s.connectionOr404(w, r)
	if !ok {
		return
	}
	form := url.Values{}
	for k, v := range c.Fields {
		form.Set(k, v)
	}
	for k, v := range c.Checks {
		if v {
			form.Set(k, "1")
		}
	}
	if c.Kind == deploy.ConnVeeam {
		form.Set("kind", "vbr")
		form.Set("target_connection", c.Name)
	} else {
		form.Set("kind", "hypervisor")
		form.Set("provider", c.Provider)
		form.Set("connection", c.Name)
	}
	sub, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/deploy/test-connection", strings.NewReader(form.Encode()))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sub.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, ck := range r.Cookies() { // keeps the UI language of the answer
		sub.AddCookie(ck)
	}
	sub.Header.Set("Accept-Language", r.Header.Get("Accept-Language"))
	rec := &jsonRecorder{h: http.Header{}, code: http.StatusOK}
	s.handleTestConnection(rec, sub)
	var res struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(rec.body.Bytes(), &res)
	_ = s.deps.Connections.RecordTest(c.Name, res.OK, time.Now())
	writeJSONStatus(w, http.StatusOK, res)
}
