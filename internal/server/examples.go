package server

import (
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

// examplesFS holds the example build templates shipped with the app: copies of
// the autodeploy repository's sample files with every secret emptied.
//
//go:embed examples/*.json
var examplesFS embed.FS

// examplePrefix starts the name of every example template. Saved templates
// cannot use it, so an example is never shadowed, renamed or deleted.
const examplePrefix = "example-"

// Example is one shipped example template.
type Example struct {
	Name           string   // examplePrefix + file name without .json
	ScriptVersion  string   // autodeploy.ps1 version the sample targets
	RequiredFields []string // JSON keys the user must fill or check
	Config         config.Config
}

// loadExamples decodes every embedded example; the _example object is read
// for its metadata and removed before the config is decoded.
func loadExamples() ([]Example, error) {
	files, err := examplesFS.ReadDir("examples")
	if err != nil {
		return nil, err
	}
	var out []Example
	for _, f := range files {
		raw, err := examplesFS.ReadFile(path.Join("examples", f.Name()))
		if err != nil {
			return nil, err
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		var meta struct {
			ScriptVersion  string   `json:"script_version"`
			RequiredFields []string `json:"required_fields"`
		}
		if err := json.Unmarshal(m["_example"], &meta); err != nil {
			return nil, fmt.Errorf("%s: _example: %w", f.Name(), err)
		}
		delete(m, "_example")
		clean, _ := json.Marshal(m)
		cfg, err := config.DecodeDetected(clean)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name(), err)
		}
		out = append(out, Example{
			Name:           examplePrefix + strings.TrimSuffix(f.Name(), ".json"),
			ScriptVersion:  meta.ScriptVersion,
			RequiredFields: meta.RequiredFields,
			Config:         cfg,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// examples is loaded once; a broken embedded file is caught by the tests, and
// the app then simply shows no examples.
var examples, _ = loadExamples()

// exampleByName returns the example of that name.
func exampleByName(name string) (Example, bool) {
	for _, e := range examples {
		if e.Name == name {
			return e, true
		}
	}
	return Example{}, false
}

// isExampleName reports whether name is reserved for examples.
func isExampleName(name string) bool { return strings.HasPrefix(name, examplePrefix) }

// exampleForForm returns an example ready for a form: the empty secrets get
// fresh random values (a form never shows blank or public secrets).
func exampleForForm(name string) (Example, bool) {
	e, ok := exampleByName(name)
	if !ok {
		return e, false
	}
	if e.Config.Method() == config.MethodSeed {
		config.FreshSeedSecrets().Apply(&e.Config)
	} else {
		config.FreshSecrets().Apply(&e.Config)
	}
	return e, true
}
