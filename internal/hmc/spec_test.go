package hmc

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// specFile is the HMC public API spec saved from a 13.2 appliance.
const specFile = "../../samples/hmc_public_api_v1_13.2.json"

type spec struct {
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas map[string]struct {
			Enum []string `json:"enum"`
		} `json:"schemas"`
	} `json:"components"`
}

func loadSpec(t *testing.T) spec {
	t.Helper()
	data, err := os.ReadFile(specFile)
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	var s spec
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	return s
}

// TestEndpointsMatchSpec fails when an endpoint the client calls is not in
// the saved spec with that method (drift after a Veeam update).
func TestEndpointsMatchSpec(t *testing.T) {
	s := loadSpec(t)
	seen := map[Endpoint]bool{}
	for _, e := range Endpoints {
		if seen[e] {
			t.Errorf("duplicate endpoint %s %s", e.Method, e.Path)
		}
		seen[e] = true
		path, _, _ := strings.Cut(e.Path, "?")
		ops, ok := s.Paths[strings.TrimSuffix(apiPrefix, "/")+"/"+path]
		if !ok {
			t.Errorf("%s %s: path not in spec", e.Method, e.Path)
			continue
		}
		if _, ok := ops[strings.ToLower(e.Method)]; !ok {
			t.Errorf("%s %s: method not in spec", e.Method, e.Path)
		}
	}
}

func TestScopesMatchSpec(t *testing.T) {
	s := loadSpec(t)
	enum := map[string]bool{}
	for _, v := range s.Components.Schemas["ApiKeyScopeType_String"].Enum {
		enum[v] = true
	}
	if len(enum) == 0 {
		t.Fatal("scope enum missing from spec")
	}
	for _, sc := range append(append([]string(nil), DefaultScopes...), PowerScopes...) {
		if !enum[sc] {
			t.Errorf("scope %q not in spec enum", sc)
		}
	}
}
