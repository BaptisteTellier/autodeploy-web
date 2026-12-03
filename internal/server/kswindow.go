package server

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/deploy"
)

// ksGrace is how long /ks/{jobid}/* keeps answering after a kickstart
// deployment that uses the job finished successfully, and how long a manual
// "open" lasts. The installer fetches the file within minutes of the GRUB
// command being typed.
const ksGrace = 15 * time.Minute

// ksAllowedIn reports whether a kickstart file of jobID may be served now,
// given the current deployments: some remote-kickstart deployment lists the job
// and is still pending or running, or finished successfully less than ksGrace
// ago. Failed, canceled and removed deployments close the window at once; a
// Retry creates a new running deployment, which reopens it.
func ksAllowedIn(views []deploy.View, jobID string, now time.Time) bool {
	for _, v := range views {
		if !v.Form.RemoteKS || !slices.Contains(v.Form.NodeOutputs, jobID) {
			continue
		}
		switch v.State {
		case deploy.StatePending, deploy.StateRunning:
			return true
		case deploy.StateDone:
			if !v.FinishedAt.IsZero() && now.Sub(v.FinishedAt) < ksGrace {
				return true
			}
		}
	}
	return false
}

// ksManual holds kickstart windows opened by hand (manual GRUB entry). It is
// in memory only: a restart closes every manual window.
type ksManual struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func (k *ksManual) open(jobID string, now time.Time) time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.until == nil {
		k.until = map[string]time.Time{}
	}
	for id, t := range k.until { // lazy prune
		if !now.Before(t) {
			delete(k.until, id)
		}
	}
	exp := now.Add(ksGrace)
	k.until[jobID] = exp
	return exp
}

func (k *ksManual) allowed(jobID string, now time.Time) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	t, ok := k.until[jobID]
	if ok && !now.Before(t) {
		delete(k.until, jobID)
		return false
	}
	return ok
}

// manualKS returns the server's manual-window table, creating it on first use.
func (s *Server) manualKS() *ksManual {
	if s.ksManual == nil {
		s.ksManual = &ksManual{}
	}
	return s.ksManual
}

// ksAllowed combines the manual windows and the deployment-derived window.
func (s *Server) ksAllowed(jobID string, now time.Time) bool {
	if s.manualKS().allowed(jobID, now) {
		return true
	}
	if s.deps.DeployManager == nil {
		return false
	}
	return ksAllowedIn(s.deps.DeployManager.List(), jobID, now)
}

// handleKickstartOpen opens a manual kickstart window for a job (authenticated)
// and returns the URL to type in GRUB plus its expiry.
func (s *Server) handleKickstartOpen(w http.ResponseWriter, r *http.Request) {
	jobID := filepath.Base(r.PathValue("jobid"))
	_, _, cfgFile, ok := loadOutputConfig(filepath.Join(s.deps.DataDir, "output", jobID))
	if !ok || cfgFile == "" {
		http.NotFound(w, r)
		return
	}
	exp := s.manualKS().open(jobID, time.Now())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"url":        "http://" + r.Host + "/ks/" + jobID + "/" + cfgFile,
		"expires_at": exp.Format(time.RFC3339),
	})
}
