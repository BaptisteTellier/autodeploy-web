package server

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

// isoFile is a Source ISO entry for the dashboard "Source ISOs" card / KPI.
type isoFile struct {
	Name string
	Size int64
}

// firstN returns the first n elements of s (or all of them if shorter).
func firstN[T any](s []T, n int) []T {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// listSourceISOs returns the .iso files staged under <DataDir>/iso, sorted by
// name, with their byte sizes (for the dashboard card + the "GB staged" KPI).
func listSourceISOs(dir string) []isoFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]isoFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".iso") {
			continue
		}
		var size int64
		if fi, err := e.Info(); err == nil {
			size = fi.Size()
		}
		out = append(out, isoFile{Name: e.Name(), Size: size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// handleIndex renders the dashboard at "/": a "running / needs attention"
// strip, the launch cards and the recent lists. The expert build form lives
// at /new (handleNewJob).
// handleIndex must only be registered as "GET /{$}". Registered as "GET /"
// it would also answer every unknown path, which once let /static%2Fx reach the
// dashboard without a session.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	jobs := s.deps.JobManager.List() // newest first
	var deps []deploy.View
	if s.deps.DeployManager != nil {
		deps = s.deps.DeployManager.List() // newest first
	}

	// "Needs attention": running deployments and failures of the last 24 h.
	var attention []deploy.View
	cutoff := time.Now().Add(-24 * time.Hour)
	for _, d := range deps {
		running := d.State == deploy.StateRunning || d.State == deploy.StatePending
		failedRecently := d.State == deploy.StateFailed && d.FinishedAt.After(cutoff)
		if running || failedRecently {
			attention = append(attention, d)
		}
	}

	// First-run checklist: hidden once a deployment ended "done". A source ISO
	// counts as present when an ISO is staged or a configuration-disk build
	// exists (that method needs no ISO to build).
	check := map[string]bool{}
	check["ISO"] = len(listSourceISOs(filepath.Join(s.deps.DataDir, "iso"))) > 0
	for _, j := range jobs {
		if j.Method == config.MethodSeed {
			check["ISO"] = true
		}
	}
	check["Licence"] = len(listDir(filepath.Join(s.deps.DataDir, "license"), []string{".lic"})) > 0
	check["Build"] = len(jobs) > 0
	for _, d := range deps {
		if d.State == deploy.StateDone {
			check["Deploy"] = true
		}
	}

	s.render(w, r, "views/dashboard.html", map[string]any{
		"Check":      check,
		"Attention":  attention,
		"RecentJobs": firstN(jobs, 5),
		"RecentDeps": firstN(deps, 5),
	})
}
