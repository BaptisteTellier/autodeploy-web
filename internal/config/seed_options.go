package config

// Value lists for the users editor of the seed forms. They are copied from the
// script's seed-reference.jsonc; the editor offers them as choices.

// UserRoles are the roles of a seed user. Service Account is offered for a VSA
// only (the script rejects it for the other appliance types).
var UserRoles = []string{RoleHostAdmin, RoleSecurityOfficer, RoleUser, RoleServiceAccount}

// APIScopes are the scopes of an API key. They match the ApiKeyScopeType_String
// enum of the HMC public API spec (samples/hmc_public_api_v1_13.2.json). The
// script does not check the values, so the editor also accepts free text.
var APIScopes = []string{
	"appliance", "certificates", "configurationRestore", "events", "monitoring",
	"network", "power", "security", "services", "storage", "supportBundles",
	"tasks", "time",
}

// VBRRolesUser are the Veeam Backup & Replication roles a User can get (VSA
// only). A Host Administrator gets only Backup Administrator. [ACK pending]
// The list comes from a script comment and the script does not check the
// values, so the editor also accepts free text.
var VBRRolesUser = []string{
	"Backup Administrator", "Backup Operator", "Backup Viewer",
	"Incident API Operator", "Restore Operator", "Security Administrator",
	"Tape Operator",
}

// VBRRoleHostAdmin is the only VBR role a Host Administrator accepts.
const VBRRoleHostAdmin = "Backup Administrator"

// InstallModesBuild are the install modes the wizard offers. "reinstall" is
// left to the expert form (design decision D7).
var InstallModesBuild = []string{"install", "none"}
