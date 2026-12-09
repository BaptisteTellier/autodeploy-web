package config

// Key lists copied from the $script:KeyClass block of autodeploy.ps1 v2.11
// (vendored in testdata/autodeploy-keyclass.ps1). TestKeyListsMatchScript
// compares them with that copy, and the server compares them with the script in
// use at run time. The writer only ever emits keys of these lists.

// SharedKeys are the keys of class Common (both methods).
var SharedKeys = []string{
	"ApplianceType", "Hostname", "UseDHCP", "StaticIP", "Subnet", "Gateway", "DNSServers",
	"VeeamAdminPassword", "VeeamAdminMfaSecretKey", "VeeamAdminIsMfaEnabled",
	"VeeamSoPassword", "VeeamSoMfaSecretKey", "VeeamSoIsMfaEnabled",
	"VeeamSoRecoveryToken", "VeeamSoIsEnabled",
	"NtpServer", "NtpRunSync",
	"ExternalManagersInstallationEnabled", "ExternalManagersInstallationTimeout",
	"HighAvailabilityEnabled", "HighAvailabilityTimeout",
	"LicenseVBRTune", "LicenseFile", "VIASingleDisk", "LegacyISOPatch",
	"Timezone", "HostsEntries", // Common since script 2.11 (cloud-init timezone / write_files)
}

// LegacyKeys are the keys of class Legacy (customised ISO only), except the
// ones listed in Unmodelled.
var LegacyKeys = []string{
	"SourceISO", "OutputISO", "InPlace", "CreateBackup", "CleanupCFGFiles", "CFGOnly",
	"GrubTimeout", "KeyboardLayout", "Debug",
	"NodeExporter", "NodeExporterTLSEnabled", "SyslogServer",
	"VCSPConnection", "VCSPUrl", "VCSPLogin", "VCSPPassword",
}

// SeedKeys are the keys of class Seed (configuration disk only).
var SeedKeys = []string{
	"SeedISO", "InstallMode", "MacAddress", "InterfaceName", "NtpStrict",
	"VeeamAdminIsTempPassword", "VeeamSoIsTempPassword",
	"DomainAddress", "DomainOneTimePassword", "DomainKerberosTicketBase64", "DomainComputerOU",
	"Users",
}

// Unmodelled lists legacy keys the script knows but Config has no field for.
var Unmodelled = []string{"EnableIPv6"}

// ExpectedKeyClasses returns the compiled key -> class map ("Common", "Legacy"
// or "Seed"), including the unmodelled keys (class Legacy).
func ExpectedKeyClasses() map[string]string {
	m := make(map[string]string, 64)
	for _, k := range SharedKeys {
		m[k] = "Common"
	}
	for _, k := range LegacyKeys {
		m[k] = "Legacy"
	}
	for _, k := range Unmodelled {
		m[k] = "Legacy"
	}
	for _, k := range SeedKeys {
		m[k] = "Seed"
	}
	return m
}

// KeyListDiff compares the compiled key lists with the key classes read from a
// script. missing are compiled keys the script lacks, wrongClass are compiled
// keys the script classes differently, extra are keys only the script has.
// All three are sorted.
func KeyListDiff(script map[string]string) (missing, wrongClass, extra []string) {
	exp := ExpectedKeyClasses()
	for k, cls := range exp {
		got, ok := script[k]
		switch {
		case !ok:
			missing = append(missing, k)
		case got != cls:
			wrongClass = append(wrongClass, k)
		}
	}
	for k := range script {
		if _, ok := exp[k]; !ok {
			extra = append(extra, k)
		}
	}
	sortStrings(missing)
	sortStrings(wrongClass)
	sortStrings(extra)
	return
}
