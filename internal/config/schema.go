// Package config holds the JSON schema consumed by autodeploy.ps1.
// Field names and types are a 1:1 mirror of the keys documented in the
// upstream README (v2.8). Renaming or removing a field is a breaking change.
package config

import (
	"encoding/json"
	"fmt"
)

// Config matches the JSON consumed by autodeploy.ps1 -ConfigFile <json>.
//
// FlexBool / FlexStringArray exist because the upstream PS1 historically
// accepts both "true"/"false" strings and real booleans for some keys, and
// both a single string and an array for NtpServer / DNSServers.
//
// ⚠ ADDING OR RENAMING A FIELD — the JSON tag doubles as the HTML form
// `name=` attribute, an undocumented contract spanning 8 files. Update ALL of:
//  1. this file (struct + tag)
//  2. defaults.go             (default value)
//  3. validate.go             (server-side rules)
//  4. server/form_decode.go   (configFromForm parsing + VSA/VIA guards)
//  5. server/views/form.html  (expert-form input)
//  6. server/views/wizard.html (wizard-step input)
//  7. server/static/app.js    (STRING_BOOL_KEYS / REAL_BOOL_KEYS / INT_KEYS /
//     ARRAY_KEYS sets if the field is not a plain string)
//  8. server/i18n.go          (form.* label + wiz.help.* tooltip, EN AND FR)
//
// A missed file fails silently: the field decodes to its zero value.
type Config struct {
	// --- Core
	// LegacyISOPatch selects the install method: true = customised Veeam ISO.
	LegacyISOPatch StrictBool `json:"LegacyISOPatch"`

	SourceISO       string `json:"SourceISO"`
	OutputISO       string `json:"OutputISO"`
	ApplianceType   string `json:"ApplianceType"` // VSA | VIA | VIAVMware | VIAHR
	InPlace         bool   `json:"InPlace"`
	CreateBackup    bool   `json:"CreateBackup"`
	CleanupCFGFiles bool   `json:"CleanupCFGFiles"`
	CFGOnly         bool   `json:"CFGOnly"`
	GrubTimeout     int    `json:"GrubTimeout"`

	// --- Regional
	KeyboardLayout string `json:"KeyboardLayout"`
	Timezone       string `json:"Timezone"`
	Hostname       string `json:"Hostname"`

	// --- Network
	UseDHCP    bool            `json:"UseDHCP"`
	StaticIP   string          `json:"StaticIP"`
	Subnet     string          `json:"Subnet"`
	Gateway    string          `json:"Gateway"`
	DNSServers FlexStringArray `json:"DNSServers"`

	// HostsEntries are extra lines appended to /etc/hosts on the appliance, in
	// ordinary Linux hosts-file syntax ("<ip> <name> [alias...]"). Comment lines
	// are allowed. Empty means the file is left exactly as the image ships it:
	// autodeploy.ps1 v2.9 appends, so the stock localhost / ::1 entries always
	// survive. Applies to every appliance type.
	HostsEntries FlexStringArray `json:"HostsEntries"`

	// --- Veeam accounts
	VeeamAdminPassword     string   `json:"VeeamAdminPassword"`
	VeeamAdminMfaSecretKey string   `json:"VeeamAdminMfaSecretKey"`
	VeeamAdminIsMfaEnabled FlexBool `json:"VeeamAdminIsMfaEnabled"`
	VeeamSoPassword        string   `json:"VeeamSoPassword"`
	VeeamSoMfaSecretKey    string   `json:"VeeamSoMfaSecretKey"`
	VeeamSoIsMfaEnabled    FlexBool `json:"VeeamSoIsMfaEnabled"`
	VeeamSoRecoveryToken   string   `json:"VeeamSoRecoveryToken"`
	VeeamSoIsEnabled       FlexBool `json:"VeeamSoIsEnabled"`

	// --- NTP
	NtpServer  FlexStringArray `json:"NtpServer"`
	NtpRunSync FlexBool        `json:"NtpRunSync"`

	// --- VSA 13.1+
	ExternalManagersInstallationEnabled bool `json:"ExternalManagersInstallationEnabled"`
	ExternalManagersInstallationTimeout int  `json:"ExternalManagersInstallationTimeout"`
	HighAvailabilityEnabled             bool `json:"HighAvailabilityEnabled"`
	HighAvailabilityTimeout             int  `json:"HighAvailabilityTimeout"`

	// --- Monitoring (VSA-only)
	NodeExporter           bool `json:"NodeExporter"`
	NodeExporterTLSEnabled bool `json:"NodeExporterTLSEnabled"`

	// --- VBR tuning (VSA-only)
	LicenseVBRTune bool   `json:"LicenseVBRTune"`
	LicenseFile    string `json:"LicenseFile"`
	SyslogServer   string `json:"SyslogServer"`

	// --- VCSP (VSA-only)
	VCSPConnection bool   `json:"VCSPConnection"`
	VCSPUrl        string `json:"VCSPUrl"`
	VCSPLogin      string `json:"VCSPLogin"`
	VCSPPassword   string `json:"VCSPPassword"`

	// --- VIA-only
	VIASingleDisk bool `json:"VIASingleDisk"`

	// --- Debug
	Debug bool `json:"Debug"`

	// --- Seed-only keys (cloud-init configuration disk, script v2.10+).
	// Every one has omitempty so a legacy config, whose seed fields are zero,
	// marshals exactly as before. The seed writer sets the booleans explicitly.
	SeedISO                    string     `json:"SeedISO,omitempty"`
	InstallMode                string     `json:"InstallMode,omitempty"` // install | reinstall | none
	MacAddress                 string     `json:"MacAddress,omitempty"`
	InterfaceName              string     `json:"InterfaceName,omitempty"` // experimental
	NtpStrict                  FlexBool   `json:"NtpStrict,omitempty"`
	VeeamAdminIsTempPassword   FlexBool   `json:"VeeamAdminIsTempPassword,omitempty"`
	VeeamSoIsTempPassword      FlexBool   `json:"VeeamSoIsTempPassword,omitempty"`
	DomainAddress              string     `json:"DomainAddress,omitempty"`
	DomainOneTimePassword      string     `json:"DomainOneTimePassword,omitempty"`
	DomainKerberosTicketBase64 string     `json:"DomainKerberosTicketBase64,omitempty"`
	DomainComputerOU           string     `json:"DomainComputerOU,omitempty"`
	Users                      []SeedUser `json:"Users,omitempty"`
}

// SeedUser is one entry of the seed "Users" array. The script hashes every
// password itself, so there is no isPasswordCrypted field. Pointer booleans
// distinguish "absent" from false: the script treats an absent isTempPassword
// as true and rejects isMfaEnabled for the User and Service Account roles.
type SeedUser struct {
	Name         string   `json:"name"`
	Password     string   `json:"password"`
	Role         string   `json:"role"`
	Description  string   `json:"description,omitempty"`
	IsTempPass   *bool    `json:"isTempPassword,omitempty"`
	IsMfaEnabled *bool    `json:"isMfaEnabled,omitempty"`
	MfaSecretKey string   `json:"mfaSecretKey,omitempty"`
	VbrRoles     []string `json:"vbrRoles,omitempty"`
	APIKeys      []APIKey `json:"apiKeys,omitempty"`
}

// APIKey is one API key of a Host Administrator user.
type APIKey struct {
	Value        string   `json:"value"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	ValidForDays int      `json:"validForDays,omitempty"`
}

// FlexBool accepts both real booleans and "true"/"false" strings (the PS1
// uses string booleans for MFA / NtpRunSync / VeeamSoIsEnabled).
type FlexBool bool

func (f *FlexBool) UnmarshalJSON(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	switch string(b) {
	case "true", `"true"`, `"True"`, `"TRUE"`:
		*f = true
		return nil
	case "false", `"false"`, `"False"`, `"FALSE"`, "null":
		*f = false
		return nil
	}
	// Fallback: try generic bool unmarshal.
	var v bool
	if err := json.Unmarshal(b, &v); err == nil {
		*f = FlexBool(v)
		return nil
	}
	return fmt.Errorf("FlexBool: cannot parse %s", string(b))
}

// MarshalJSON always emits string form to stay byte-compatible with samples
// shipped by the upstream PS1 README.
func (f FlexBool) MarshalJSON() ([]byte, error) {
	if f {
		return []byte(`"true"`), nil
	}
	return []byte(`"false"`), nil
}

// FlexStringArray accepts either a single string or an array of strings.
// Always serialises as an array.
type FlexStringArray []string

func (s *FlexStringArray) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '[' {
		var arr []string
		if err := json.Unmarshal(b, &arr); err != nil {
			return err
		}
		*s = arr
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	if one == "" {
		*s = nil
	} else {
		*s = []string{one}
	}
	return nil
}

func (s FlexStringArray) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte(`[]`), nil
	}
	return json.Marshal([]string(s))
}

// StrictBool accepts the JSON booleans and the lower-case strings "true" and
// "false" (as autodeploy.ps1 does for LegacyISOPatch), and rejects anything
// else. It always serialises as a real JSON boolean.
type StrictBool bool

func (b *StrictBool) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "true", `"true"`:
		*b = true
		return nil
	case "false", `"false"`:
		*b = false
		return nil
	}
	return fmt.Errorf("StrictBool: cannot parse %s", string(data))
}

func (b StrictBool) MarshalJSON() ([]byte, error) {
	if b {
		return []byte("true"), nil
	}
	return []byte("false"), nil
}
