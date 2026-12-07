package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/hmc"
)

// configFromForm rebuilds a Config from an HTML form submission. Missing
// checkboxes default to false (HTML semantics). String arrays come in as
// comma- or newline-separated values.
func configFromForm(r *http.Request) (config.Config, error) {
	// install_method=seed selects the configuration-disk method. Anything else,
	// including a missing value (the wizard has none until S5), is legacy.
	seed := strings.TrimSpace(r.FormValue("install_method")) == "seed"
	c := config.Defaults()
	if seed {
		c = config.SeedDefaults()
	}

	get := func(k string) string { return strings.TrimSpace(r.FormValue(k)) }
	getBool := func(k string) bool {
		v := strings.ToLower(r.FormValue(k))
		return v == "on" || v == "true" || v == "1" || v == "yes"
	}
	getInt := func(k string, def int) int {
		v := r.FormValue(k)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return def
		}
		return n
	}
	getArray := func(k string) config.FlexStringArray {
		raw := r.FormValue(k)
		if raw == "" {
			return nil
		}
		raw = strings.ReplaceAll(raw, "\r", "")
		raw = strings.ReplaceAll(raw, "\n", ",")
		parts := strings.Split(raw, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				out = append(out, p)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return config.FlexStringArray(out)
	}

	if seed {
		return seedFromForm(c, r, get, getBool, getInt, getArray)
	}

	// Core
	c.SourceISO = get("SourceISO")
	c.OutputISO = get("OutputISO")
	if v := get("ApplianceType"); v != "" {
		c.ApplianceType = v
	}
	c.InPlace = getBool("InPlace")
	c.CreateBackup = getBool("CreateBackup")
	c.CleanupCFGFiles = getBool("CleanupCFGFiles")
	c.CFGOnly = getBool("CFGOnly")
	c.GrubTimeout = getInt("GrubTimeout", c.GrubTimeout)

	// Regional
	if v := get("KeyboardLayout"); v != "" {
		c.KeyboardLayout = v
	}
	if v := get("Timezone"); v != "" {
		c.Timezone = v
	}
	if v := get("Hostname"); v != "" {
		c.Hostname = v
	}

	// Network
	c.UseDHCP = getBool("UseDHCP")
	c.StaticIP = get("StaticIP")
	c.Subnet = get("Subnet")
	c.Gateway = get("Gateway")
	c.DNSServers = getArray("DNSServers")
	c.HostsEntries = hostsEntries(getArray("HostsEntries"))

	// Veeam accounts
	c.VeeamAdminPassword = get("VeeamAdminPassword")
	c.VeeamAdminMfaSecretKey = get("VeeamAdminMfaSecretKey")
	c.VeeamAdminIsMfaEnabled = config.FlexBool(getBool("VeeamAdminIsMfaEnabled"))
	c.VeeamSoPassword = get("VeeamSoPassword")
	c.VeeamSoMfaSecretKey = get("VeeamSoMfaSecretKey")
	c.VeeamSoIsMfaEnabled = config.FlexBool(getBool("VeeamSoIsMfaEnabled"))
	c.VeeamSoRecoveryToken = get("VeeamSoRecoveryToken")
	c.VeeamSoIsEnabled = config.FlexBool(getBool("VeeamSoIsEnabled"))

	// NTP
	c.NtpServer = getArray("NtpServer")
	c.NtpRunSync = config.FlexBool(getBool("NtpRunSync"))

	// VSA 13.1+ — only read when appliance is VSA (x-show hides the section
	// client-side but hidden inputs are still submitted; guard server-side).
	if c.ApplianceType == "VSA" {
		c.ExternalManagersInstallationEnabled = getBool("ExternalManagersInstallationEnabled")
		c.ExternalManagersInstallationTimeout = getInt("ExternalManagersInstallationTimeout", c.ExternalManagersInstallationTimeout)
		c.HighAvailabilityEnabled = getBool("HighAvailabilityEnabled")
		c.HighAvailabilityTimeout = getInt("HighAvailabilityTimeout", c.HighAvailabilityTimeout)

		// Monitoring
		c.NodeExporter = getBool("NodeExporter")
		c.NodeExporterTLSEnabled = getBool("NodeExporterTLSEnabled")

		// VBR
		c.LicenseVBRTune = getBool("LicenseVBRTune")
		c.LicenseFile = get("LicenseFile")
		c.SyslogServer = get("SyslogServer")

		// VCSP
		c.VCSPConnection = getBool("VCSPConnection")
		c.VCSPUrl = get("VCSPUrl")
		c.VCSPLogin = get("VCSPLogin")
		c.VCSPPassword = get("VCSPPassword")

	}

	// VIA-only — only read for VIA appliance types
	if c.ApplianceType != "VSA" {
		c.VIASingleDisk = getBool("VIASingleDisk")
	}

	// Debug
	c.Debug = getBool("Debug")

	return c, nil
}

// hostsEntries replaces tabs by spaces, as the script does, so the saved JSON
// matches what it writes to /etc/hosts.
func hostsEntries(a config.FlexStringArray) config.FlexStringArray {
	for i, e := range a {
		a[i] = strings.ReplaceAll(e, "\t", " ")
	}
	return a
}

// seedFromForm reads the seed fields of the expert form onto c (SeedDefaults).
// Legacy-only fields (ISO names, GrubTimeout, keyboard, node exporter, syslog,
// VCSP, debug) are left untouched: the method card hides them. Timezone and
// HostsEntries are read in both methods (script 2.11); an empty timezone keeps
// the factory value.
func seedFromForm(c config.Config, r *http.Request,
	get func(string) string, getBool func(string) bool, getInt func(string, int) int,
	getArray func(string) config.FlexStringArray) (config.Config, error) {

	if v := get("ApplianceType"); v != "" {
		c.ApplianceType = v
	}
	if v := get("InstallMode"); v != "" {
		c.InstallMode = v
	}
	if v := get("Hostname"); v != "" {
		c.Hostname = v
	}
	c.Timezone = get("Timezone")
	c.HostsEntries = hostsEntries(getArray("HostsEntries"))

	// Network. static_adapter picks how the static address is matched to the
	// adapter: "mac" (default) keeps MacAddress, "name" keeps InterfaceName.
	c.UseDHCP = getBool("UseDHCP")
	c.StaticIP = get("StaticIP")
	c.Subnet = get("Subnet")
	c.Gateway = get("Gateway")
	c.DNSServers = getArray("DNSServers")
	c.MacAddress, c.InterfaceName = "", ""
	if !c.UseDHCP {
		if get("static_adapter") == "name" {
			c.InterfaceName = get("InterfaceName")
		} else {
			c.MacAddress = get("MacAddress")
		}
	}

	// Accounts
	c.VeeamAdminPassword = get("VeeamAdminPassword")
	c.VeeamAdminMfaSecretKey = get("VeeamAdminMfaSecretKey")
	c.VeeamAdminIsMfaEnabled = config.FlexBool(getBool("VeeamAdminIsMfaEnabled"))
	c.VeeamAdminIsTempPassword = config.FlexBool(getBool("VeeamAdminIsTempPassword"))
	c.VeeamSoIsTempPassword = config.FlexBool(getBool("VeeamSoIsTempPassword"))
	c.VeeamSoIsEnabled = config.FlexBool(getBool("VeeamSoIsEnabled"))
	c.VeeamSoPassword = get("VeeamSoPassword")
	c.VeeamSoMfaSecretKey = get("VeeamSoMfaSecretKey")
	c.VeeamSoIsMfaEnabled = config.FlexBool(getBool("VeeamSoIsMfaEnabled"))
	c.VeeamSoRecoveryToken = get("VeeamSoRecoveryToken")

	// Domain join (VSA only: the script refuses it elsewhere). Both credentials
	// are passed on as typed; the script checks "exactly one".
	if c.ApplianceType == "VSA" {
		c.DomainAddress = get("DomainAddress")
		c.DomainOneTimePassword = get("DomainOneTimePassword")
		c.DomainKerberosTicketBase64 = get("DomainKerberosTicketBase64")
		c.DomainComputerOU = get("DomainComputerOU")
	}

	// Options
	c.NtpServer = getArray("NtpServer")
	c.NtpRunSync = config.FlexBool(getBool("NtpRunSync"))
	c.NtpStrict = config.FlexBool(getBool("NtpStrict"))
	if c.ApplianceType == "VSA" {
		c.ExternalManagersInstallationEnabled = getBool("ExternalManagersInstallationEnabled")
		c.ExternalManagersInstallationTimeout = getInt("ExternalManagersInstallationTimeout", c.ExternalManagersInstallationTimeout)
		c.HighAvailabilityEnabled = getBool("HighAvailabilityEnabled")
		c.HighAvailabilityTimeout = getInt("HighAvailabilityTimeout", c.HighAvailabilityTimeout)
		c.LicenseVBRTune = getBool("LicenseVBRTune")
		c.LicenseFile = get("LicenseFile")
	} else {
		c.VIASingleDisk = getBool("VIASingleDisk")
	}

	// Users is a hidden JSON field written by the users editor. Bad JSON is a
	// 400. MFA fields only make sense for Host Administrator and Security
	// Officer; isTempPassword stays nil unless the field is present.
	if raw := strings.TrimSpace(r.FormValue("Users")); raw != "" {
		var users []config.SeedUser
		if err := json.Unmarshal([]byte(raw), &users); err != nil {
			return c, fmt.Errorf("Users: %w", err)
		}
		for i := range users {
			if users[i].Role != config.RoleHostAdmin && users[i].Role != config.RoleSecurityOfficer {
				users[i].IsMfaEnabled = nil
				users[i].MfaSecretKey = ""
			}
		}
		c.Users = users
	}
	// The automation user is driven by its own fields, never by the Users
	// JSON: a hand-written user with the reserved name is replaced.
	config.SetAutomationUser(&c, getBool("hmc_manage"),
		hmc.GeneratedScopes(getBool("hmc_power")), getInt("hmc_key_days", config.DefaultAutomationKD))
	return c, nil
}
