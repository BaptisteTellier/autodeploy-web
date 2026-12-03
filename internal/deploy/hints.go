package deploy

import "strings"

// Hint actions: what the deployment page offers next to a hint.
const (
	HintActionConsole = "console" // look at the VM console on the hypervisor
	HintActionRewire  = "rewire"  // run the wiring again
)

// hintRules map a fragment of a real error text to the i18n key of a possible
// cause and an action. They are checked in order; add a rule only for an error
// text captured from a real run, with a test that uses that text.
var hintRules = []struct {
	match  func(string) bool
	key    string
	action string
}{
	{ // seedTimeoutErr: a configuration-disk node never came up
		match: func(s string) bool {
			return strings.Contains(s, "timed out after ") && strings.Contains(s, " waiting for ")
		},
		key: "hint.seed_timeout", action: HintActionConsole,
	},
	{ // veeam client: the appliance refused the credentials of the build output
		match: func(s string) bool {
			return strings.Contains(s, "veeam: HTTP 401 ") || strings.Contains(s, "veeam: HTTP 403 ")
		},
		key: "hint.veeam_auth", action: HintActionRewire,
	},
	{ // static-IP pre-flight
		match: func(s string) bool { return strings.Contains(s, "IP in use: ") },
		key:   "hint.ip_in_use",
	},
}

// Hint returns the i18n key of a possible cause for a deployment error text and
// the action to offer ("" when none), or an empty key when no rule matches.
func Hint(errText string) (key, action string) {
	for _, r := range hintRules {
		if r.match(errText) {
			return r.key, r.action
		}
	}
	return "", ""
}
