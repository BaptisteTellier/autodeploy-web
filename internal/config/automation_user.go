package config

import (
	"regexp"
	"strings"
)

// The automation user is a Host Administrator that autodeploy-web adds to a
// seed build so it can call the appliance's Host Management API afterwards.
// A config or template only records the intent (the user, its scopes and
// key validity); its password and API key are drawn fresh at every build
// (FillAutomationUser) and blanked before a config is saved or shown
// (BlankAutomationUser), so two builds never share a key.
const (
	AutomationUserName  = "autodeploy-api"
	AutomationKeyName   = "autodeploy-web"
	DefaultAutomationKD = 30
	MaxAutomationKD     = 365
)

// apiKeyAlphabet matches genAPIKeyValue in app.js.
const apiKeyAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// AutomationKeyRe is the format of a generated HMC API key.
var AutomationKeyRe = regexp.MustCompile(`^vhmk_[A-Za-z0-9]{64,}$`)

// NewAPIKeyValue returns "vhmk_" plus 64 characters drawn without bias.
func NewAPIKeyValue() string {
	b := make([]byte, 64)
	for i := range b {
		b[i] = apiKeyAlphabet[randIndex(len(apiKeyAlphabet))]
	}
	return "vhmk_" + string(b)
}

// AutomationUser builds the user with an empty password and key value.
// MFA and temporary password are set to false explicitly: the key must work
// on an appliance nobody has logged into. It gets no VBR role.
func AutomationUser(scopes []string, validDays int) SeedUser {
	f := false
	return SeedUser{
		Name:         AutomationUserName,
		Role:         RoleHostAdmin,
		Description:  "Managed by autodeploy-web (Host Management API)",
		IsTempPass:   &f,
		IsMfaEnabled: &f,
		APIKeys: []APIKey{{
			Name:         AutomationKeyName,
			Scopes:       append([]string(nil), scopes...),
			ValidForDays: validDays,
		}},
	}
}

// FindAutomationUser returns the index of the automation user in users.
func FindAutomationUser(users []SeedUser) (int, bool) {
	for i, u := range users {
		if strings.EqualFold(strings.TrimSpace(u.Name), AutomationUserName) {
			return i, true
		}
	}
	return -1, false
}

// WithoutAutomationUser returns users minus any automation user.
func WithoutAutomationUser(users []SeedUser) []SeedUser {
	var out []SeedUser
	for _, u := range users {
		if !strings.EqualFold(strings.TrimSpace(u.Name), AutomationUserName) {
			out = append(out, u)
		}
	}
	return out
}

// AutomationIntent is what a config says about the automation user.
type AutomationIntent struct {
	On        bool
	Scopes    []string
	ValidDays int
}

// HasScope reports whether the intent's key has scope s.
func (a AutomationIntent) HasScope(s string) bool {
	for _, v := range a.Scopes {
		if v == s {
			return true
		}
	}
	return false
}

// AutomationOf reads the intent from c.
func AutomationOf(c Config) AutomationIntent {
	i, ok := FindAutomationUser(c.Users)
	if !ok {
		return AutomationIntent{ValidDays: DefaultAutomationKD}
	}
	a := AutomationIntent{On: true, ValidDays: DefaultAutomationKD}
	if len(c.Users[i].APIKeys) > 0 {
		k := c.Users[i].APIKeys[0]
		a.Scopes = k.Scopes
		if k.ValidForDays > 0 {
			a.ValidDays = k.ValidForDays
		}
	}
	return a
}

// SetAutomationUser removes any automation user from c, then adds a new one
// when on. Seed configs only: a legacy config is left unchanged.
func SetAutomationUser(c *Config, on bool, scopes []string, validDays int) {
	if c.Method() != MethodSeed {
		return
	}
	c.Users = WithoutAutomationUser(c.Users)
	if on {
		c.Users = append(c.Users, AutomationUser(scopes, validDays))
	}
}

// FillAutomationUser gives the automation user of c a fresh password and key
// and normalises the fields a hand edit could have changed. The key
// description names the build's hostname.
func FillAutomationUser(c *Config) {
	i, ok := FindAutomationUser(c.Users)
	if !ok || c.Method() != MethodSeed {
		return
	}
	a := AutomationOf(*c)
	u := AutomationUser(a.Scopes, a.ValidDays)
	u.Password = freshPassword()
	u.APIKeys[0].Value = NewAPIKeyValue()
	if h := strings.TrimSpace(c.Hostname); h != "" {
		u.APIKeys[0].Description = "autodeploy-web key for " + h
	}
	c.Users[i] = u
}

// BlankAutomationUser empties the password and key of the automation user,
// so a config can be saved as a template or shown in a page without them.
func BlankAutomationUser(c *Config) {
	i, ok := FindAutomationUser(c.Users)
	if !ok {
		return
	}
	users := append([]SeedUser(nil), c.Users...)
	u := users[i]
	u.Password = ""
	keys := append([]APIKey(nil), u.APIKeys...)
	for k := range keys {
		keys[k].Value = ""
	}
	u.APIKeys = keys
	users[i] = u
	c.Users = users
}

// AutomationKey returns the key value of the automation user, if any.
func AutomationKey(c Config) (string, bool) {
	i, ok := FindAutomationUser(c.Users)
	if !ok || len(c.Users[i].APIKeys) == 0 || c.Users[i].APIKeys[0].Value == "" {
		return "", false
	}
	return c.Users[i].APIKeys[0].Value, true
}
