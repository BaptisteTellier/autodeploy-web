package config

import "testing"

func TestSeedOptionLists(t *testing.T) {
	for name, tc := range map[string]struct{ got, want int }{
		"UserRoles":         {len(UserRoles), 4},
		"APIScopes":         {len(APIScopes), 13},
		"VBRRolesUser":      {len(VBRRolesUser), 7},
		"InstallModesBuild": {len(InstallModesBuild), 2},
	} {
		if tc.got != tc.want {
			t.Errorf("%s has %d entries, want %d", name, tc.got, tc.want)
		}
	}
	for _, r := range UserRoles {
		if !contains(SeedRoles, r) {
			t.Errorf("role %q is not a seed role", r)
		}
	}
}
