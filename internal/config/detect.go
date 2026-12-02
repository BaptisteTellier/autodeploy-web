package config

import (
	"bytes"
	"encoding/json"
)

// DetectMethod tells the method of a stored config from its raw JSON, because a
// missing LegacyISOPatch key must be told apart from false:
//   - LegacyISOPatch present: its value decides;
//   - otherwise SourceISO or OutputISO present: legacy (every file written
//     before seed mode existed);
//   - otherwise: seed.
//
// On a parse error it returns legacy; the caller's decode reports the error.
func DetectMethod(raw []byte) Method {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &m); err != nil {
		return MethodLegacy
	}
	if v, ok := m["LegacyISOPatch"]; ok {
		var b StrictBool
		if err := b.UnmarshalJSON(bytes.TrimSpace(v)); err != nil {
			return MethodLegacy
		}
		if b {
			return MethodLegacy
		}
		return MethodSeed
	}
	if _, ok := m["SourceISO"]; ok {
		return MethodLegacy
	}
	if _, ok := m["OutputISO"]; ok {
		return MethodLegacy
	}
	return MethodSeed
}
