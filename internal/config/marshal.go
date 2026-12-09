package config

import (
	"bytes"
	"encoding/json"
)

// MarshalForScript returns the JSON that autodeploy.ps1 -ConfigFile consumes,
// keeping only the keys of the active method (LegacyISOPatch decides).
//
// Legacy: the indented JSON of the whole Config with every seed-only field
// zeroed, and LegacyISOPatch forced to true so script v2.10+ never falls back
// to its seed mode. Field order is the struct order, so the output is
// byte-identical to the S0 golden file.
//
// Seed: SharedKeys plus SeedKeys, with the omission rules of the design (see
// marshalSeed).
func MarshalForScript(c Config) ([]byte, error) {
	if c.Method() == MethodSeed {
		return marshalSeed(c)
	}
	c.LegacyISOPatch = true
	c.SeedISO, c.InstallMode, c.MacAddress, c.InterfaceName = "", "", "", ""
	c.NtpStrict, c.VeeamAdminIsTempPassword, c.VeeamSoIsTempPassword = false, false, false
	c.DomainAddress, c.DomainOneTimePassword, c.DomainKerberosTicketBase64, c.DomainComputerOU = "", "", "", ""
	c.Users = nil
	return json.MarshalIndent(c, "", "  ")
}

// seedOptionalStrings are left out of the seed JSON when empty.
var seedOptionalStrings = []string{
	"VeeamAdminMfaSecretKey", "VeeamSoPassword", "VeeamSoMfaSecretKey", "VeeamSoRecoveryToken",
	"LicenseFile", "SeedISO", "InstallMode",
	"DomainAddress", "DomainOneTimePassword", "DomainKerberosTicketBase64", "DomainComputerOU",
	"Timezone", // empty = keep the factory timezone (no cloud-init key)
}

// networkKeys are written only for a static address.
var networkKeys = []string{"StaticIP", "Subnet", "Gateway", "DNSServers", "MacAddress", "InterfaceName"}

func marshalSeed(c Config) ([]byte, error) {
	c.LegacyISOPatch = false
	c.Users = seedUsersForWriter(c.Users)

	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var all map[string]any
	if err := dec.Decode(&all); err != nil {
		return nil, err
	}

	out := make(map[string]any, len(all))
	for _, k := range SharedKeys {
		if v, ok := all[k]; ok {
			out[k] = v
		}
	}
	for _, k := range SeedKeys {
		if v, ok := all[k]; ok {
			out[k] = v
		}
	}

	setSeedBooleans(out, c)

	for _, k := range seedOptionalStrings {
		if s, ok := out[k].(string); ok && s == "" {
			delete(out, k)
		}
	}
	if len(c.Users) == 0 {
		delete(out, "Users")
	}
	if len(c.HostsEntries) == 0 {
		delete(out, "HostsEntries")
	}

	if c.UseDHCP {
		for _, k := range networkKeys {
			delete(out, k)
		}
	} else {
		// Exactly one of MacAddress / InterfaceName: a MAC wins when both are
		// set (validation refuses that case anyway).
		if c.MacAddress != "" {
			delete(out, "InterfaceName")
		} else {
			delete(out, "MacAddress")
		}
	}
	return json.MarshalIndent(out, "", "  ")
}

// seedUsersForWriter returns a copy of users with the fields the script
// rejects for a role removed: MFA fields are for Host Administrator and
// Security Officer only.
func seedUsersForWriter(users []SeedUser) []SeedUser {
	if len(users) == 0 {
		return nil
	}
	out := make([]SeedUser, len(users))
	copy(out, users)
	for i := range out {
		if out[i].Role != RoleHostAdmin && out[i].Role != RoleSecurityOfficer {
			out[i].IsMfaEnabled = nil
			out[i].MfaSecretKey = ""
		}
	}
	return out
}

// setSeedBooleans writes the boolean keys of the seed method as real JSON
// booleans, explicitly even when false (omitempty dropped them): the script
// reads an absent key as its own default, which is true for NtpStrict.
func setSeedBooleans(out map[string]any, c Config) {
	out["VeeamAdminIsMfaEnabled"] = bool(c.VeeamAdminIsMfaEnabled)
	out["VeeamSoIsMfaEnabled"] = bool(c.VeeamSoIsMfaEnabled)
	out["VeeamSoIsEnabled"] = bool(c.VeeamSoIsEnabled)
	out["NtpRunSync"] = bool(c.NtpRunSync)
	out["NtpStrict"] = bool(c.NtpStrict)
	out["VeeamAdminIsTempPassword"] = bool(c.VeeamAdminIsTempPassword)
	out["VeeamSoIsTempPassword"] = bool(c.VeeamSoIsTempPassword)
	out["LegacyISOPatch"] = false
}

// MarshalPreset returns the JSON stored for a saved preset. Legacy presets are
// the plain indented Config, as before. A seed preset keeps every field, with
// the seed booleans explicit so that reloading it onto SeedDefaults() cannot
// turn a saved false (for example NtpStrict) back into the default true.
func MarshalPreset(c Config) ([]byte, error) {
	if c.Method() != MethodSeed {
		return json.MarshalIndent(c, "", "  ")
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var all map[string]any
	if err := dec.Decode(&all); err != nil {
		return nil, err
	}
	setSeedBooleans(all, c)
	return json.MarshalIndent(all, "", "  ")
}
