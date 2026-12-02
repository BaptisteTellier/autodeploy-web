package config

// SeedDefaults mirrors Set-SeedModeDefault of autodeploy.ps1 v2.10: no secret,
// no network value, DHCP on, and the script's own timeouts. ApplianceType is
// the one value the script takes from its general defaults.
func SeedDefaults() Config {
	return Config{
		LegacyISOPatch: false,
		ApplianceType:  "VSA",

		UseDHCP:     true,
		InstallMode: "install",

		VeeamAdminIsMfaEnabled: true,
		VeeamSoIsMfaEnabled:    true,
		VeeamSoIsEnabled:       true,
		NtpRunSync:             false,
		NtpStrict:              true,

		HighAvailabilityTimeout:             28800, // Veeam default (8 h)
		ExternalManagersInstallationTimeout: 1800,  // Veeam default (30 min)
	}
}
