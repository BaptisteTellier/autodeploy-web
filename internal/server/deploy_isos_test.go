package server

import (
	"encoding/json"
	"net/url"
	"testing"
)

// TestHypervisorISOsError: an incomplete connection answers ok=false with a
// message and an empty list (never a 500), so the form can show why.
func TestHypervisorISOsError(t *testing.T) {
	s, h := newConnServer(t)
	w := connDo(t, s, h, "POST", "/deploy/hypervisor/isos", url.Values{"provider": {"proxmox"}})
	var res struct {
		OK      bool     `json:"ok"`
		Message string   `json:"message"`
		ISOs    []string `json:"isos"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		t.Fatalf("status %d body %s", w.Code, w.Body)
	}
	if res.OK || res.Message == "" || res.ISOs == nil {
		t.Fatalf("unexpected answer: %+v", res)
	}
}
