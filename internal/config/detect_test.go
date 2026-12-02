package config

import (
	"testing"
)

func TestDetectMethod(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want Method
	}{
		{"legacy file without the key", `{"SourceISO":"a.iso","Hostname":"x"}`, MethodLegacy},
		{"OutputISO only", `{"OutputISO":"a.iso"}`, MethodLegacy},
		{"explicit true", `{"LegacyISOPatch":true}`, MethodLegacy},
		{"explicit false", `{"LegacyISOPatch":false,"SourceISO":"a.iso"}`, MethodSeed},
		{"string true", `{"LegacyISOPatch":"true"}`, MethodLegacy},
		{"string false", `{"LegacyISOPatch":"false"}`, MethodSeed},
		{"seed sample, no key", string(readTestdata(t, "seed-via.json")), MethodSeed},
		{"seed sample with key", string(readTestdata(t, "seed-vsa-static.json")), MethodSeed},
		{"empty object", `{}`, MethodSeed},
		{"parse error", `{not json`, MethodLegacy},
		{"bad key value", `{"LegacyISOPatch":"yes"}`, MethodLegacy},
		{"BOM", "\xef\xbb\xbf" + `{"Hostname":"x"}`, MethodSeed},
	}
	for _, c := range cases {
		if got := DetectMethod([]byte(c.raw)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDecodeDetectedBases(t *testing.T) {
	// Seed file: SeedDefaults base, so DHCP stays on and no sample IP appears.
	c, err := DecodeDetected([]byte(`{"Hostname":"vsa01"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Method() != MethodSeed || !c.UseDHCP || c.StaticIP != "" || c.VeeamAdminPassword != "" || c.HighAvailabilityTimeout != 28800 {
		t.Fatalf("seed base not applied: %+v", c)
	}
	// Legacy file: Defaults base.
	c, err = DecodeDetected([]byte(`{"SourceISO":"a.iso"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Method() != MethodLegacy || c.UseDHCP || c.StaticIP != "192.168.1.100" || c.HighAvailabilityTimeout != 3600 {
		t.Fatalf("legacy base not applied: %+v", c)
	}
	if _, err := DecodeDetected([]byte(`{"LegacyISOPatch":"maybe"}`)); err == nil {
		t.Error("an invalid LegacyISOPatch must fail to decode")
	}
}
