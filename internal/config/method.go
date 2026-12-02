package config

// Method is how an appliance is configured at install time.
type Method int

const (
	// MethodLegacy patches the Veeam ISO (LegacyISOPatch = true).
	MethodLegacy Method = iota
	// MethodSeed builds a cloud-init configuration disk (LegacyISOPatch = false).
	MethodSeed
)

// DefaultMethod is the method a new build starts with. It stays the customised
// ISO until seed deploy ships (design decision D9).
const DefaultMethod = MethodLegacy

// Method returns the install method selected by LegacyISOPatch.
func (c Config) Method() Method {
	if c.LegacyISOPatch {
		return MethodLegacy
	}
	return MethodSeed
}
