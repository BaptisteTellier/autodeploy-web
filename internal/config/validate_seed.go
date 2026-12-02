package config

import (
	"fmt"
	"regexp"
)

// Roles of a seed user.
const (
	RoleHostAdmin       = "Host Administrator"
	RoleSecurityOfficer = "Security Officer"
	RoleUser            = "User"
	RoleServiceAccount  = "Service Account"
)

// SeedRoles lists the roles the script accepts for a seed user.
var SeedRoles = []string{RoleHostAdmin, RoleSecurityOfficer, RoleUser, RoleServiceAccount}

// seedHostnameRe is the hostname rule of the script's Test-SeedInput. The
// hostname becomes the seed file name (<Hostname>_seed.iso).
var seedHostnameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// ValidateSeed checks only what the app itself depends on to build a correct
// form and name the seed file. Everything else (password policy, crypt-looking
// passwords, MFA format, GUID, IPv4 formats, InterfaceName format, timeout
// bounds, domain join) is left to the script, which names the offending key.
func ValidateSeed(c Config) ValidationErrors {
	var errs ValidationErrors
	add := func(field, msg string) { errs = append(errs, ValidationError{field, msg}) }

	if c.Hostname == "" {
		add("Hostname", "required")
	} else if !seedHostnameRe.MatchString(c.Hostname) {
		add("Hostname", "letters, digits and hyphens only (1-63 characters, no leading or trailing hyphen)")
	}
	if c.VeeamAdminPassword == "" {
		add("VeeamAdminPassword", "required")
	}

	if !c.UseDHCP {
		if c.StaticIP == "" {
			add("StaticIP", "required for a static address")
		}
		if c.Subnet == "" {
			add("Subnet", "required for a static address")
		}
		if c.Gateway == "" {
			add("Gateway", "required for a static address")
		}
		switch {
		case c.MacAddress != "" && c.InterfaceName != "":
			add("InterfaceName", "set either MacAddress or InterfaceName, not both")
		case c.MacAddress == "" && c.InterfaceName == "":
			add("MacAddress", "a static address needs a MacAddress or an InterfaceName")
		}
	}

	for i, u := range c.Users {
		field := func(k string) string { return fmt.Sprintf("Users[%d].%s", i, k) }
		if u.Name == "" {
			add(field("name"), "required")
		}
		if u.Password == "" {
			add(field("password"), "required")
		}
		if !contains(SeedRoles, u.Role) {
			add(field("role"), "must be one of Host Administrator, Security Officer, User, Service Account")
			continue
		}
		if u.Role == RoleServiceAccount && c.ApplianceType != "VSA" {
			add(field("role"), "Service Account is available on VSA only")
		}
		if u.Role != RoleHostAdmin && u.Role != RoleSecurityOfficer {
			if u.IsMfaEnabled != nil {
				add(field("isMfaEnabled"), "MFA is not allowed for the "+u.Role+" role")
			}
			if u.MfaSecretKey != "" {
				add(field("mfaSecretKey"), "MFA is not allowed for the "+u.Role+" role")
			}
		}
		if len(u.VbrRoles) > 0 {
			if c.ApplianceType != "VSA" {
				add(field("vbrRoles"), "VBR roles are available on VSA only")
			}
			if u.Role != RoleHostAdmin && u.Role != RoleUser {
				add(field("vbrRoles"), "VBR roles are for Host Administrator or User only")
			}
		}
		if len(u.APIKeys) > 0 && u.Role != RoleHostAdmin {
			add(field("apiKeys"), "API keys are for Host Administrator only")
		}
	}
	return errs
}
