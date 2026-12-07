package config

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func jsonKeys(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, b)
	}
	return m
}

func mustMarshal(t *testing.T, c Config) []byte {
	t.Helper()
	b, err := MarshalForScript(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func withSeedFields(c Config) Config {
	c.SeedISO, c.InstallMode, c.MacAddress, c.InterfaceName = "x_seed.iso", "install", "00:50:56:00:00:01", "ens18"
	c.NtpStrict, c.VeeamAdminIsTempPassword, c.VeeamSoIsTempPassword = true, true, true
	c.DomainAddress, c.DomainOneTimePassword, c.DomainKerberosTicketBase64, c.DomainComputerOU = "a", "b", "c", "d"
	c.Users = []SeedUser{{Name: "u", Password: "p", Role: RoleUser}}
	return c
}

func seedForTest() Config {
	c := SeedDefaults()
	c.Hostname = "vsa01"
	c.VeeamAdminPassword = "Aa1!Bb2!Cc3!Dd4!"
	return c
}

// TestLegacyOutputIgnoresSeedFields: the legacy writer zeroes every seed-only
// field, so the output stays byte-identical to the S0 golden file.
func TestLegacyOutputIgnoresSeedFields(t *testing.T) {
	want := mustMarshal(t, Defaults())
	got := mustMarshal(t, withSeedFields(Defaults()))
	if !bytes.Equal(got, want) {
		t.Fatalf("seed fields leaked into legacy output:\n%s", got)
	}
	for k := range jsonKeys(t, got) {
		if contains(SeedKeys, k) {
			t.Errorf("legacy output contains seed key %s", k)
		}
	}
}

// TestMethodFollowsFlag: LegacyISOPatch=false selects the seed writer and the
// output states LegacyISOPatch false as a real boolean.
func TestMethodFollowsFlag(t *testing.T) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(mustMarshal(t, seedForTest()), &m); err != nil {
		t.Fatal(err)
	}
	if string(m["LegacyISOPatch"]) != "false" {
		t.Fatalf("LegacyISOPatch = %s, want false", m["LegacyISOPatch"])
	}
}

func TestSeedOutputKeysBelongToSeedMethod(t *testing.T) {
	c := withSeedFields(seedForTest())
	c.UseDHCP = false
	c.InterfaceName = ""
	c.StaticIP, c.Subnet, c.Gateway = "10.0.0.5", "255.255.255.0", "10.0.0.1"
	c.SourceISO, c.OutputISO, c.Timezone, c.HostsEntries = "a.iso", "b.iso", "UTC", FlexStringArray{"1.1.1.1 x"}
	c.NodeExporter, c.VCSPPassword, c.Debug = true, "secret", true
	got := mustMarshal(t, c)
	for k := range jsonKeys(t, got) {
		if !contains(SharedKeys, k) && !contains(SeedKeys, k) {
			t.Errorf("seed output contains non-seed key %s", k)
		}
		if contains(LegacyKeys, k) || contains(Unmodelled, k) {
			t.Errorf("seed output contains legacy key %s", k)
		}
	}
	for _, bad := range []string{"VeeamAdminIsPasswordCrypted", "VeeamSoIsPasswordCrypted", "isPasswordCrypted"} {
		if strings.Contains(string(got), bad) {
			t.Errorf("seed output contains %s", bad)
		}
	}
}

func TestSeedDHCPOmitsNetworkKeys(t *testing.T) {
	c := seedForTest()
	c.StaticIP, c.Subnet, c.Gateway = "10.0.0.5", "255.255.255.0", "10.0.0.1"
	c.DNSServers = FlexStringArray{"10.0.0.2"}
	c.MacAddress, c.InterfaceName = "00:50:56:00:00:01", "ens18"
	m := jsonKeys(t, mustMarshal(t, c))
	for _, k := range networkKeys {
		if _, ok := m[k]; ok {
			t.Errorf("DHCP output contains %s", k)
		}
	}
	if m["UseDHCP"] != true {
		t.Errorf("UseDHCP = %v, want true", m["UseDHCP"])
	}
}

func TestSeedStaticWritesExactlyOneOfMacOrInterface(t *testing.T) {
	base := seedForTest()
	base.UseDHCP = false
	base.StaticIP, base.Subnet, base.Gateway = "10.0.0.5", "255.255.255.0", "10.0.0.1"
	base.DNSServers = FlexStringArray{"10.0.0.2"}

	mac := base
	mac.MacAddress = "00:50:56:00:00:01"
	m := jsonKeys(t, mustMarshal(t, mac))
	if m["MacAddress"] != "00:50:56:00:00:01" {
		t.Errorf("MacAddress = %v", m["MacAddress"])
	}
	if _, ok := m["InterfaceName"]; ok {
		t.Error("InterfaceName written next to MacAddress")
	}

	nic := base
	nic.InterfaceName = "enp6s18"
	m = jsonKeys(t, mustMarshal(t, nic))
	if m["InterfaceName"] != "enp6s18" {
		t.Errorf("InterfaceName = %v", m["InterfaceName"])
	}
	if _, ok := m["MacAddress"]; ok {
		t.Error("MacAddress written next to InterfaceName")
	}
	for _, k := range []string{"StaticIP", "Subnet", "Gateway", "DNSServers"} {
		if _, ok := m[k]; !ok {
			t.Errorf("static output lacks %s", k)
		}
	}
}

func TestSeedOmitsEmptyOptionals(t *testing.T) {
	m := jsonKeys(t, mustMarshal(t, seedForTest()))
	for _, k := range []string{"VeeamSoPassword", "VeeamSoRecoveryToken", "VeeamAdminMfaSecretKey", "VeeamSoMfaSecretKey",
		"DomainAddress", "DomainOneTimePassword", "DomainKerberosTicketBase64", "DomainComputerOU", "Users", "LicenseFile", "SeedISO"} {
		if _, ok := m[k]; ok {
			t.Errorf("empty %s is written", k)
		}
	}
}

func TestSeedBooleansAreRealAndExplicit(t *testing.T) {
	c := seedForTest()
	c.NtpStrict = false
	c.NtpRunSync = true
	c.VeeamSoIsEnabled = false
	m := jsonKeys(t, mustMarshal(t, c))
	want := map[string]bool{
		"NtpStrict": false, "NtpRunSync": true, "VeeamSoIsEnabled": false, "VeeamSoIsMfaEnabled": true,
		"VeeamAdminIsMfaEnabled": true, "VeeamAdminIsTempPassword": false, "VeeamSoIsTempPassword": false,
		"UseDHCP": true, "LegacyISOPatch": false,
	}
	for k, v := range want {
		got, ok := m[k].(bool)
		if !ok || got != v {
			t.Errorf("%s = %#v, want real boolean %v", k, m[k], v)
		}
	}
}

func TestSeedUsersRoleFiltering(t *testing.T) {
	yes, no := true, false
	c := seedForTest()
	c.Users = []SeedUser{
		{Name: "a", Password: "p", Role: RoleHostAdmin, IsMfaEnabled: &yes, MfaSecretKey: "MFRGGZDFMZTWQ2LK", IsTempPass: &no},
		{Name: "b", Password: "p", Role: RoleUser, IsMfaEnabled: &yes, MfaSecretKey: "MFRGGZDFMZTWQ2LK"},
	}
	m := jsonKeys(t, mustMarshal(t, c))
	users := m["Users"].([]any)
	a, b := users[0].(map[string]any), users[1].(map[string]any)
	if a["isMfaEnabled"] != true || a["mfaSecretKey"] != "MFRGGZDFMZTWQ2LK" || a["isTempPassword"] != false {
		t.Errorf("Host Administrator fields lost: %v", a)
	}
	for _, k := range []string{"isMfaEnabled", "mfaSecretKey", "isTempPassword", "description", "vbrRoles", "apiKeys"} {
		if _, ok := b[k]; ok {
			t.Errorf("User carries %s", k)
		}
	}
	if c.Users[1].IsMfaEnabled == nil {
		t.Error("the writer must not modify the caller's Users")
	}
}

// TestSeedSamplesRoundTrip: decode each sample, write it, and compare with the
// sample. Every sample key comes back equal; the extra keys are exactly the
// listed ones and equal the value set by Set-SeedModeDefault.
func TestSeedSamplesRoundTrip(t *testing.T) {
	defaults := scriptSeedDefaults(t)
	common := []string{"VeeamAdminIsTempPassword", "VeeamSoIsTempPassword", "NtpStrict", "HighAvailabilityEnabled",
		"HighAvailabilityTimeout", "ExternalManagersInstallationEnabled", "ExternalManagersInstallationTimeout", "LicenseVBRTune"}
	samples := map[string][]string{
		"seed-via.json":        {"VeeamAdminIsMfaEnabled", "VeeamSoIsEnabled", "VeeamSoIsMfaEnabled"},
		"seed-viahr.json":      {"InstallMode", "UseDHCP", "VIASingleDisk", "VeeamSoIsMfaEnabled"},
		"seed-vsa-dhcp.json":   {"InstallMode", "UseDHCP", "VIASingleDisk", "VeeamAdminIsMfaEnabled", "VeeamSoIsEnabled", "VeeamSoIsMfaEnabled"},
		"seed-vsa-static.json": {"VIASingleDisk"},
	}
	for name, extras := range samples {
		raw := readTestdata(t, name)
		c, err := DecodeDetected(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.Method() != MethodSeed {
			t.Fatalf("%s: not detected as seed", name)
		}
		var want, got map[string]any
		if err := json.Unmarshal(raw, &want); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(mustMarshal(t, c), &got); err != nil {
			t.Fatal(err)
		}
		for k, v := range want {
			// The writer leaves out empty optional strings, which the script
			// reads as the same empty default (design: per-method writer, step 3).
			if _, written := got[k]; !written && v == "" && contains(seedOptionalStrings, k) {
				continue
			}
			if !reflect.DeepEqual(got[k], v) {
				t.Errorf("%s: key %s = %#v, sample has %#v", name, k, got[k], v)
			}
		}
		allowed := map[string]bool{"LegacyISOPatch": true}
		for _, k := range append(append([]string{}, common...), extras...) {
			allowed[k] = true
		}
		for k, v := range got {
			if _, inSample := want[k]; inSample || k == "SeedISO" {
				continue
			}
			if !allowed[k] {
				t.Errorf("%s: unexpected extra key %s = %#v", name, k, v)
				continue
			}
			if k == "LegacyISOPatch" {
				if v != false {
					t.Errorf("%s: LegacyISOPatch = %v", name, v)
				}
				continue
			}
			if !reflect.DeepEqual(v, defaults[k]) {
				t.Errorf("%s: extra key %s = %#v, Set-SeedModeDefault sets %#v", name, k, v, defaults[k])
			}
		}
		for k := range allowed {
			if _, inGot := got[k]; !inGot {
				t.Errorf("%s: listed extra key %s is not written", name, k)
			}
		}
	}
}

// TestMarshalPresetKeepsSeedFalse: a saved seed preset reloads onto
// SeedDefaults() with an explicit false (NtpStrict) kept.
func TestMarshalPresetKeepsSeedFalse(t *testing.T) {
	c := seedForTest()
	c.NtpStrict = false
	b, err := MarshalPreset(c)
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeDetected(b)
	if err != nil {
		t.Fatal(err)
	}
	if back.Method() != MethodSeed || bool(back.NtpStrict) || back.Hostname != "vsa01" {
		t.Fatalf("preset round trip lost data: %+v", back)
	}
	// Legacy presets are unchanged.
	lb, _ := MarshalPreset(Defaults())
	if bytes.Contains(lb, []byte("NtpStrict")) {
		t.Error("legacy preset contains a seed key")
	}
}

// Script 2.11: Timezone and HostsEntries are Common keys, written for a seed
// build when set and left out when empty (empty = no cloud-init key).
func TestSeedTimezoneAndHosts(t *testing.T) {
	c := seedForTest()
	m := jsonKeys(t, mustMarshal(t, c))
	for _, k := range []string{"Timezone", "HostsEntries"} {
		if _, has := m[k]; has {
			t.Errorf("empty %s written to the seed JSON", k)
		}
	}
	c.Timezone, c.HostsEntries = "Europe/Paris", FlexStringArray{"10.0.0.10 vbr01"}
	var got map[string]any
	if err := json.Unmarshal(mustMarshal(t, c), &got); err != nil {
		t.Fatal(err)
	}
	if got["Timezone"] != "Europe/Paris" {
		t.Errorf("Timezone = %v", got["Timezone"])
	}
	if h, ok := got["HostsEntries"].([]any); !ok || len(h) != 1 || h[0] != "10.0.0.10 vbr01" {
		t.Errorf("HostsEntries = %v", got["HostsEntries"])
	}
}

func TestTimezoneShape(t *testing.T) {
	for _, ok := range []string{"UTC", "Europe/Paris", "America/Argentina/Buenos_Aires", "Etc/GMT+1", "America/Port-au-Prince"} {
		if !TimezoneShapeOK(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "Romance Standard Time", "Europe/../etc", "/Europe/Paris", "Europe/Paris'", "Europe/", "utc x", "a/b/c/d"} {
		if TimezoneShapeOK(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestValidateSeedTimezoneAndHosts(t *testing.T) {
	field := func(errs ValidationErrors, f string) bool {
		for _, e := range errs {
			if e.Field == f {
				return true
			}
		}
		return false
	}
	c := seedForTest()
	if errs := ValidateSeed(c); field(errs, "Timezone") || field(errs, "HostsEntries") {
		t.Fatalf("empty values refused: %v", errs)
	}
	c.Timezone = "Romance Standard Time"
	if !field(ValidateSeed(c), "Timezone") {
		t.Error("Windows timezone name accepted in seed mode")
	}
	c.Timezone = "Europe/Paris"
	for _, bad := range []string{"10.0.0.1 a\nb", "EOF", string(rune(0xFEFF)) + "10.0.0.1 a", "10.0.0.1 a\x07"} {
		c.HostsEntries = FlexStringArray{bad}
		if !field(ValidateSeed(c), "HostsEntries") {
			t.Errorf("hosts entry %q accepted", bad)
		}
	}
	c.HostsEntries = FlexStringArray{"10.0.0.1\tvbr01", "  # comment  ", "fd00::1 hr01"}
	if errs := ValidateSeed(c); field(errs, "HostsEntries") {
		t.Errorf("valid hosts entries refused: %v", errs)
	}
}
