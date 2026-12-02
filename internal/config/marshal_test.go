package config

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// TestMarshalForScriptGoldenLegacy locks the legacy JSON: today's output for
// Defaults(), plus "LegacyISOPatch": true, without the removed restore keys.
func TestMarshalForScriptGoldenLegacy(t *testing.T) {
	got, err := MarshalForScript(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/legacy-defaults.json")
	if err != nil {
		t.Fatal(err)
	}
	want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(bytes.TrimRight(got, "\n"), bytes.TrimRight(want, "\n")) {
		t.Fatalf("legacy JSON differs from testdata/legacy-defaults.json:\n%s", got)
	}
	for _, k := range []string{"RestoreConfig", "ConfigPasswordSo"} {
		if strings.Contains(string(got), `"`+k+`"`) {
			t.Errorf("removed key %s is still written", k)
		}
	}
}
