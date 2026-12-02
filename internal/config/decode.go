package config

import (
	"bytes"
	"encoding/json"
)

// DecodeDetected decodes a stored config onto the base of its detected method:
// Defaults() for legacy, SeedDefaults() for seed. A seed file therefore never
// inherits legacy values (DHCP off, a sample static IP, published secrets).
// LegacyISOPatch matches the detected method.
func DecodeDetected(raw []byte) (Config, error) {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	m := DetectMethod(raw)
	return DecodeOnto(BaseFor(m), raw)
}

// BaseFor returns the starting Config of a method.
func BaseFor(m Method) Config {
	if m == MethodSeed {
		return SeedDefaults()
	}
	return Defaults()
}

// DecodeOnto decodes raw JSON over base. The base carries LegacyISOPatch, which
// only an explicit key in the JSON overrides.
func DecodeOnto(base Config, raw []byte) (Config, error) {
	c := base
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, err
	}
	return c, nil
}
