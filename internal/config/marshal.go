package config

import "encoding/json"

// MarshalForScript returns the JSON that autodeploy.ps1 -ConfigFile consumes.
//
// Only the legacy (customised Veeam ISO) method exists for now: the output is
// the indented JSON of the whole Config, with LegacyISOPatch forced to true so
// that script v2.10+ never falls back to its seed mode.
func MarshalForScript(c Config) ([]byte, error) {
	c.LegacyISOPatch = true
	return json.MarshalIndent(c, "", "  ")
}
