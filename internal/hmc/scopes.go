package hmc

// DefaultScopes is the scope set of a key generated at build time: the spec's
// ApiKeyScopeType_String enum minus "power" (opt-in) and
// "configurationRestore" (no endpoint here needs it). A missing scope is
// reported from the 403 requiredScopes; there is no per-action table.
var DefaultScopes = []string{
	"monitoring", "storage", "appliance", "network", "certificates", "events",
	"supportBundles", "services", "time", "tasks", "security",
}

// PowerScopes is added when the build allows reboot and shutdown.
var PowerScopes = []string{"power"}

// GeneratedScopes returns the scopes of a generated key.
func GeneratedScopes(power bool) []string {
	s := append([]string(nil), DefaultScopes...)
	if power {
		s = append(s, PowerScopes...)
	}
	return s
}
