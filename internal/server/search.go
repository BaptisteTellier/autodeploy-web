package server

import (
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
)

type searchResult struct {
	Type     string `json:"type"`
	Icon     string `json:"icon"`
	Label    string `json:"label"`
	Sublabel string `json:"sublabel"`
	URL      string `json:"url"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	results := []searchResult{}
	if q == "" {
		writeJSON(w, results)
		return
	}

	lang := langFromRequest(r)
	contains := func(field string) bool {
		return strings.Contains(strings.ToLower(field), q)
	}

	// 1. ISO templates (config.Store)
	if isoPresets, err := s.deps.Store.List(); err == nil {
		for _, p := range isoPresets {
			if contains(p.Name) {
				results = append(results, searchResult{
					Type:     "iso_template",
					Icon:     "description",
					Label:    p.Name,
					Sublabel: translate(lang, "search.type.iso_template"),
					URL:      "/new?preset=" + url.QueryEscape(p.Name),
				})
			}
			if len(results) >= 25 {
				writeJSON(w, results)
				return
			}
		}
	}

	// 2. Deploy templates (deploy.PresetStore)
	if s.deps.DeployPresets != nil {
		if deployPresets, err := s.deps.DeployPresets.List(); err == nil {
			for _, p := range deployPresets {
				if contains(p.Name) {
					results = append(results, searchResult{
						Type:     "deploy_template",
						Icon:     "account_tree",
						Label:    p.Name,
						Sublabel: translate(lang, "search.type.deploy_template"),
						URL:      "/deploy?preset=" + url.QueryEscape(p.Name),
					})
				}
				if len(results) >= 25 {
					writeJSON(w, results)
					return
				}
			}
		}
	}

	// 3. Deployments by id (the short id shown everywhere in the UI).
	if s.deps.DeployManager != nil {
		for _, d := range s.deps.DeployManager.List() {
			if !strings.HasPrefix(strings.ToLower(d.ID), q) {
				continue
			}
			results = append(results, searchResult{
				Type:     "deployment",
				Icon:     "rocket_launch",
				Label:    d.ID[:min(8, len(d.ID))] + " · " + d.Kind,
				Sublabel: translate(lang, "search.type.deployment") + " · " + string(d.State),
				URL:      "/deploy/" + d.ID,
			})
			if len(results) >= 25 {
				writeJSON(w, results)
				return
			}
		}
	}

	// 4. Builds: by id prefix, hostname or appliance type. Running and failed
	// jobs come from the job manager; finished outputs from the output folders.
	seen := map[string]bool{}
	addBuild := func(id, appliance, hostname, net string) bool {
		if id == "" || seen[id] {
			return false
		}
		if !strings.HasPrefix(strings.ToLower(id), q) && !contains(hostname) {
			return false
		}
		seen[id] = true
		var parts []string
		for _, p := range []string{appliance, hostname, net} {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		results = append(results, searchResult{
			Type:     "build",
			Icon:     "history",
			Label:    id[:min(8, len(id))] + " · " + strings.Join(parts, " - "),
			Sublabel: translate(lang, "search.type.build"),
			URL:      "/jobs/" + id,
		})
		return len(results) >= 25
	}
	for _, o := range s.listOutputs() {
		if addBuild(o.JobID, o.Appliance, o.Hostname, o.Network) {
			writeJSON(w, results)
			return
		}
	}
	if s.deps.JobManager != nil {
		for _, j := range s.deps.JobManager.List() {
			if addBuild(j.ID, j.Appliance, j.Hostname, "") {
				writeJSON(w, results)
				return
			}
		}
	}

	// 5. Deployed VMs (deploy.Manager)
	if s.deps.DeployManager != nil {
		for _, d := range s.deps.DeployManager.List() {
			for _, n := range d.Nodes {
				if n.Hostname == "" {
					continue
				}
				if contains(n.Hostname) || contains(n.IP) {
					sublabel := n.IP
					if sublabel == "" {
						sublabel = translate(lang, "search.type.vm")
					}
					results = append(results, searchResult{
						Type:     "vm",
						Icon:     "dns",
						Label:    n.Hostname,
						Sublabel: sublabel,
						URL:      "/deploy/" + d.ID,
					})
				}
				if len(results) >= 25 {
					writeJSON(w, results)
					return
				}
			}
		}
	}

	// 6. Workspace ISOs
	for _, name := range listDir(filepath.Join(s.deps.DataDir, "iso"), []string{".iso"}) {
		if contains(name) {
			results = append(results, searchResult{
				Type:     "iso",
				Icon:     "album",
				Label:    name,
				Sublabel: translate(lang, "search.type.iso"),
				URL:      "/media/workspace",
			})
		}
		if len(results) >= 25 {
			writeJSON(w, results)
			return
		}
	}

	// 7. License files
	for _, name := range listDir(filepath.Join(s.deps.DataDir, "license"), []string{".lic"}) {
		if contains(name) {
			results = append(results, searchResult{
				Type:     "license",
				Icon:     "key",
				Label:    name,
				Sublabel: translate(lang, "search.type.license"),
				URL:      "/media/license",
			})
		}
		if len(results) >= 25 {
			writeJSON(w, results)
			return
		}
	}

	writeJSON(w, results)
}
