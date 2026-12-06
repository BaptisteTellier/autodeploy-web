package config

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
)

// SecretFields lists the Config fields treated as secrets: never logged,
// masked in the browser, stored 0600. A test fails if a field whose name
// contains Password, Secret or Token is missing here.
var SecretFields = []string{
	"VeeamAdminPassword",
	"VeeamAdminMfaSecretKey",
	"VeeamSoPassword",
	"VeeamSoMfaSecretKey",
	"VeeamSoRecoveryToken",
	"VCSPPassword",
	"DomainOneTimePassword",
	"DomainKerberosTicketBase64",
}

// SecretNestedFields names the secrets inside Config.Users, as JSON paths. They
// are collected by SecretValues but cannot be listed in SecretFields, which holds
// top-level Go field names.
var SecretNestedFields = []string{
	"Users[].password",
	"Users[].mfaSecretKey",
	"Users[].apiKeys[].value",
}

// Secrets is a set of freshly generated credentials for a new build form.
type Secrets struct {
	AdminPassword, SoPassword, AdminMfa, SoMfa, RecoveryToken string
}

// Alphabets shared with app.js genCompliantPassword (ambiguous glyphs removed).
const (
	pwUpper  = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	pwLower  = "abcdefghijkmnpqrstuvwxyz"
	pwDigit  = "23456789"
	pwSymbol = "!@#$%^&*()-_=+"
	pwLength = 20
)

func randIndex(n int) int {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic(fmt.Sprintf("config: crypto/rand failed: %v", err))
	}
	return int(v.Int64())
}

// freshPassword draws pwLength characters from the union of the alphabets
// and redraws until the result passes checkVeeamPassword (all four classes,
// no run of more than 3 characters of the same class).
func freshPassword() string {
	all := pwUpper + pwLower + pwDigit + pwSymbol
	for {
		b := make([]byte, pwLength)
		for i := range b {
			b[i] = all[randIndex(len(all))]
		}
		if p := string(b); checkVeeamPassword(p) == "" {
			return p
		}
	}
}

// freshSeedN returns n random bytes as Base32 (n=20 gives 32 characters, n=10
// gives 16, neither padded).
func freshSeedN(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("config: crypto/rand failed: %v", err))
	}
	return base32.StdEncoding.EncodeToString(b)
}

func freshSeed() string { return freshSeedN(20) }

func freshGUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("config: crypto/rand failed: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// FreshSecrets returns new random credentials: two distinct compliant
// passwords, two distinct 32-character Base32 seeds and a version-4 GUID.
func FreshSecrets() Secrets {
	s := Secrets{AdminPassword: freshPassword(), AdminMfa: freshSeed(), RecoveryToken: freshGUID()}
	for s.SoPassword = freshPassword(); s.SoPassword == s.AdminPassword; s.SoPassword = freshPassword() {
	}
	for s.SoMfa = freshSeed(); s.SoMfa == s.AdminMfa; s.SoMfa = freshSeed() {
	}
	return s
}

// FreshSeedSecrets is FreshSecrets for the seed method: same passwords and
// recovery token, but 16-character Base32 MFA keys (the length the script's
// MFA check expects).
func FreshSeedSecrets() Secrets {
	s := FreshSecrets()
	s.AdminMfa = freshSeedN(10)
	for s.SoMfa = freshSeedN(10); s.SoMfa == s.AdminMfa; s.SoMfa = freshSeedN(10) {
	}
	return s
}

// Apply writes the 5 generated values into c. VCSPPassword
// is left unchanged (it belongs to an optional feature).
func (s Secrets) Apply(c *Config) {
	c.VeeamAdminPassword = s.AdminPassword
	c.VeeamSoPassword = s.SoPassword
	c.VeeamAdminMfaSecretKey = s.AdminMfa
	c.VeeamSoMfaSecretKey = s.SoMfa
	c.VeeamSoRecoveryToken = s.RecoveryToken
}

// knownPublic holds secret values published in this repository: Defaults()
// and the samples/*.json example configs (copied by hand), plus the
// all-zero GUID.
var knownPublic = []string{
	// defaults.go
	"Aa1!Bb2!Cc3!Dd4!",
	"Ee5!Ff6!Gg7!Hh8!",
	"JBSWY3DPEHPK3PXP",
	"12345678-90ab-cdef-1234-567890abcdef",
	// samples/*.json
	"MyStr0ng!Admin#Pass",
	"MyStr0ng!SoUser#Pass",
	"VIAHRAdm1n!Pass#Strong",
	"VIAHRS0Officer!#Pass",
	"ONSWG4TFOQQGS5DJ",
	"16173f8b-54de-43c7-8364-da36a11ec8ab",
	// autodeploy seed-*.json samples
	"123q123Q123!123",
	"123w123W123!123",
	"JBSWY2DPEHPK2PXP",
	"Ch@ng3M3-Us3r-Pw",
	"MFRGGZDFMZTWQ2LK",
	"vhmk_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	"Ch@ng3M3-0ps-Pw-4",
	// all-zero GUID
	"00000000-0000-0000-0000-000000000000",
}

// KnownPublicValues returns a copy of the secret values known to be public.
func KnownPublicValues() []string {
	out := make([]string, len(knownPublic))
	copy(out, knownPublic)
	return out
}

func isKnownPublic(v string) bool {
	for _, k := range knownPublic {
		if v == k {
			return true
		}
	}
	return false
}

// PublicValues returns the names of secret fields of c that hold a known
// public value. Empty values and fields of disabled features are ignored.
// An SO seed equal to the admin seed is reported as VeeamSoMfaSecretKey.
func PublicValues(c Config) []string {
	var out []string
	check := func(field, v string, enabled bool) {
		if enabled && v != "" && isKnownPublic(v) {
			out = append(out, field)
		}
	}
	so := bool(c.VeeamSoIsEnabled)
	check("VeeamAdminPassword", c.VeeamAdminPassword, true)
	check("VeeamAdminMfaSecretKey", c.VeeamAdminMfaSecretKey, bool(c.VeeamAdminIsMfaEnabled))
	check("VeeamSoPassword", c.VeeamSoPassword, so)
	soMfa := so && bool(c.VeeamSoIsMfaEnabled)
	check("VeeamSoMfaSecretKey", c.VeeamSoMfaSecretKey, soMfa)
	check("VeeamSoRecoveryToken", c.VeeamSoRecoveryToken, so)
	check("VCSPPassword", c.VCSPPassword, c.VCSPConnection)
	if soMfa && c.VeeamSoMfaSecretKey != "" && c.VeeamSoMfaSecretKey == c.VeeamAdminMfaSecretKey {
		already := false
		for _, f := range out {
			if f == "VeeamSoMfaSecretKey" {
				already = true
			}
		}
		if !already {
			out = append(out, "VeeamSoMfaSecretKey")
		}
	}
	return out
}

// SecretValues returns the non-empty values of the SecretFields of c, so a
// runner can mask them verbatim in its output.
func SecretValues(c Config) []string {
	v := reflect.ValueOf(c)
	var out []string
	for _, name := range SecretFields {
		f := v.FieldByName(name)
		if f.IsValid() && f.Kind() == reflect.String && f.String() != "" {
			out = append(out, f.String())
		}
	}
	for _, u := range c.Users {
		for _, s := range []string{u.Password, u.MfaSecretKey} {
			if s != "" {
				out = append(out, s)
			}
		}
		for _, k := range u.APIKeys {
			if k.Value != "" {
				out = append(out, k.Value)
			}
		}
	}
	return out
}

// TightenModes walks configs/, output/, deploy-presets/, connections/ and hmc-keys/ under root once
// and sets mode 0600 on regular files and 0700 on directories. Symlinks are
// skipped. Missing directories are ignored. Returns how many entries were
// changed and how many chmods failed (e.g. on a bind mount the process does
// not own); failures never stop the walk.
func TightenModes(root string) (changed, failed int) {
	for _, sub := range []string{"configs", "output", "deploy-presets", "connections", "hmc-keys"} {
		base := filepath.Join(root, sub)
		_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if !os.IsNotExist(err) {
					failed++
				}
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				failed++
				return nil
			}
			want := fs.FileMode(0o600)
			if d.IsDir() {
				want = 0o700
			} else if !info.Mode().IsRegular() {
				return nil
			}
			if info.Mode().Perm() == want {
				return nil
			}
			if cerr := os.Chmod(p, want); cerr != nil {
				failed++
			} else {
				changed++
			}
			return nil
		})
	}
	return changed, failed
}
