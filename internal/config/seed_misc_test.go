package config

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func fields(errs ValidationErrors) map[string]bool {
	m := map[string]bool{}
	for _, e := range errs {
		m[e.Field] = true
	}
	return m
}

func validSeed() Config {
	c := SeedDefaults()
	c.Hostname = "vsa01"
	c.VeeamAdminPassword = "anything-the-script-checks"
	return c
}

func TestValidateSeedMinimal(t *testing.T) {
	if errs := ValidateSeed(validSeed()); len(errs) != 0 {
		t.Fatalf("valid seed refused: %v", errs)
	}
	// Validate routes to ValidateSeed, so the legacy 60-86400 range, the
	// 15-character password policy and the NTP rule do not apply.
	c := validSeed()
	c.HighAvailabilityTimeout, c.ExternalManagersInstallationTimeout = 5, 10
	if errs := Validate(c); len(errs) != 0 {
		t.Fatalf("Validate must use the seed rules: %v", errs)
	}
	// Legacy still uses the legacy rules.
	l := Defaults()
	l.SourceISO = "a.iso"
	l.HighAvailabilityTimeout = 5
	if !fields(Validate(l))["HighAvailabilityTimeout"] {
		t.Error("legacy timeout range lost")
	}
}

func TestValidateSeedHostnameAndPassword(t *testing.T) {
	for _, h := range []string{"", "-a", "a-", "a b", "a_b", strings.Repeat("a", 64)} {
		c := validSeed()
		c.Hostname = h
		if !fields(ValidateSeed(c))["Hostname"] {
			t.Errorf("hostname %q accepted", h)
		}
	}
	for _, h := range []string{"a", "vsa01", "My-Host-1", strings.Repeat("a", 63), "veeam-server-longer-than-15"} {
		c := validSeed()
		c.Hostname = h
		if fields(ValidateSeed(c))["Hostname"] {
			t.Errorf("hostname %q refused", h)
		}
	}
	c := validSeed()
	c.VeeamAdminPassword = ""
	if !fields(ValidateSeed(c))["VeeamAdminPassword"] {
		t.Error("empty admin password accepted")
	}
}

func TestValidateSeedStatic(t *testing.T) {
	static := validSeed()
	static.UseDHCP = false
	static.StaticIP, static.Subnet, static.Gateway = "10.0.0.5", "255.255.255.0", "10.0.0.1"

	// DHCP needs neither.
	if errs := ValidateSeed(validSeed()); len(errs) != 0 {
		t.Fatalf("DHCP refused: %v", errs)
	}
	// Exactly one of MAC or interface name.
	mac := static
	mac.MacAddress = "00:50:56:00:00:01"
	if errs := ValidateSeed(mac); len(errs) != 0 {
		t.Errorf("MAC only refused: %v", errs)
	}
	nic := static
	nic.InterfaceName = "enp6s18"
	if errs := ValidateSeed(nic); len(errs) != 0 {
		t.Errorf("interface name only refused: %v", errs)
	}
	both := mac
	both.InterfaceName = "enp6s18"
	if len(ValidateSeed(both)) == 0 {
		t.Error("both MAC and interface name accepted")
	}
	if len(ValidateSeed(static)) == 0 {
		t.Error("neither MAC nor interface name accepted")
	}
	missing := mac
	missing.StaticIP, missing.Subnet, missing.Gateway = "", "", ""
	got := fields(ValidateSeed(missing))
	for _, f := range []string{"StaticIP", "Subnet", "Gateway"} {
		if !got[f] {
			t.Errorf("missing %s accepted", f)
		}
	}
}

func TestValidateSeedUsers(t *testing.T) {
	yes := true
	user := func(u SeedUser) Config {
		c := validSeed()
		c.Users = []SeedUser{u}
		return c
	}
	ok := []SeedUser{
		{Name: "a", Password: "p", Role: RoleHostAdmin, IsMfaEnabled: &yes, MfaSecretKey: "K", VbrRoles: []string{"Backup Administrator"}, APIKeys: []APIKey{{Value: "v", Name: "n"}}},
		{Name: "a", Password: "p", Role: RoleSecurityOfficer, IsMfaEnabled: &yes},
		{Name: "a", Password: "p", Role: RoleUser, VbrRoles: []string{"Backup Operator"}},
		{Name: "a", Password: "p", Role: RoleServiceAccount},
	}
	for i, u := range ok {
		if errs := ValidateSeed(user(u)); len(errs) != 0 {
			t.Errorf("ok user %d refused: %v", i, errs)
		}
	}
	bad := []struct {
		name string
		u    SeedUser
		app  string
	}{
		{"no name", SeedUser{Password: "p", Role: RoleUser}, "VSA"},
		{"no password", SeedUser{Name: "a", Role: RoleUser}, "VSA"},
		{"unknown role", SeedUser{Name: "a", Password: "p", Role: "Root"}, "VSA"},
		{"service account on VIA", SeedUser{Name: "a", Password: "p", Role: RoleServiceAccount}, "VIA"},
		{"MFA flag on User", SeedUser{Name: "a", Password: "p", Role: RoleUser, IsMfaEnabled: &yes}, "VSA"},
		{"MFA key on Service Account", SeedUser{Name: "a", Password: "p", Role: RoleServiceAccount, MfaSecretKey: "K"}, "VSA"},
		{"vbrRoles on Security Officer", SeedUser{Name: "a", Password: "p", Role: RoleSecurityOfficer, VbrRoles: []string{"x"}}, "VSA"},
		{"vbrRoles on VIA", SeedUser{Name: "a", Password: "p", Role: RoleHostAdmin, VbrRoles: []string{"x"}}, "VIA"},
		{"apiKeys on User", SeedUser{Name: "a", Password: "p", Role: RoleUser, APIKeys: []APIKey{{Value: "v"}}}, "VSA"},
	}
	for _, b := range bad {
		c := user(b.u)
		c.ApplianceType = b.app
		if len(ValidateSeed(c)) == 0 {
			t.Errorf("%s accepted", b.name)
		}
	}
}

func TestSecretValuesCollectsNested(t *testing.T) {
	c := validSeed()
	c.VeeamAdminPassword = "adm"
	c.DomainOneTimePassword = "dom"
	c.DomainKerberosTicketBase64 = "krb"
	c.Users = []SeedUser{{Name: "n", Password: "up", Role: RoleHostAdmin, MfaSecretKey: "umfa",
		APIKeys: []APIKey{{Value: "k1", Name: "n1"}, {Value: "k2", Name: "n2"}}}}
	got := SecretValues(c)
	for _, want := range []string{"adm", "dom", "krb", "up", "umfa", "k1", "k2"} {
		found := false
		for _, g := range got {
			found = found || g == want
		}
		if !found {
			t.Errorf("SecretValues lacks %q: %v", want, got)
		}
	}
	for _, g := range got {
		if g == "n" || g == "n1" {
			t.Errorf("non-secret %q collected", g)
		}
	}
}

// TestNestedSecretFieldsCoverTypes: a SeedUser or APIKey field that looks
// secret must be named in SecretNestedFields.
func TestNestedSecretFieldsCoverTypes(t *testing.T) {
	listed := strings.Join(SecretNestedFields, " ")
	for _, ty := range []reflect.Type{reflect.TypeOf(SeedUser{}), reflect.TypeOf(APIKey{})} {
		for i := 0; i < ty.NumField(); i++ {
			tag := strings.Split(ty.Field(i).Tag.Get("json"), ",")[0]
			l := strings.ToLower(tag)
			isSecret := strings.Contains(l, "password") || strings.Contains(l, "secret") || strings.Contains(l, "token") ||
				(ty.Name() == "APIKey" && tag == "value")
			if ty.Field(i).Type.Kind() == reflect.Bool || ty.Field(i).Type.Kind() == reflect.Ptr {
				isSecret = false // isTempPassword is a flag
			}
			if isSecret && !strings.Contains(listed, "."+tag) {
				t.Errorf("%s.%s looks secret but is not in SecretNestedFields", ty.Name(), tag)
			}
		}
	}
}

func TestFreshSeedSecrets(t *testing.T) {
	b32 := regexp.MustCompile(`^[A-Z2-7]{16}$`)
	for i := 0; i < 200; i++ {
		s := FreshSeedSecrets()
		if !b32.MatchString(s.AdminMfa) || !b32.MatchString(s.SoMfa) || s.AdminMfa == s.SoMfa {
			t.Fatalf("bad MFA keys: %+v", s)
		}
		c := validSeed()
		s.Apply(&c)
		if pv := PublicValues(c); len(pv) > 0 {
			t.Fatalf("fresh seed secrets reported public: %v", pv)
		}
	}
	if got := len(FreshSecrets().AdminMfa); got != 32 {
		t.Errorf("FreshSecrets MFA key length = %d, want 32 (legacy unchanged)", got)
	}
}

func TestSeedSampleSecretsArePublic(t *testing.T) {
	c := validSeed()
	c.VeeamAdminPassword = "123q123Q123!123"
	c.VeeamAdminIsMfaEnabled = true
	c.VeeamAdminMfaSecretKey = "JBSWY2DPEHPK2PXP"
	got := PublicValues(c)
	if len(got) != 2 {
		t.Fatalf("PublicValues = %v, want the admin password and MFA key", got)
	}
}

func TestGenerateMAC(t *testing.T) {
	re := regexp.MustCompile(`^00:50:56:[0-3][0-9A-F](:[0-9A-F]{2}){2}$`)
	for i := 0; i < 1000; i++ {
		if m := GenerateMAC(); !re.MatchString(m) {
			t.Fatalf("GenerateMAC() = %q", m)
		}
	}
}

func TestStoreLoadDetectsMethod(t *testing.T) {
	s := NewStore(t.TempDir())
	seed := validSeed()
	seed.NtpStrict = false
	seed.Users = []SeedUser{{Name: "u", Password: "p", Role: RoleUser}}
	if err := s.Save("seed one", seed); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("seed one")
	if err != nil {
		t.Fatal(err)
	}
	if got.Method() != MethodSeed || bool(got.NtpStrict) || len(got.Users) != 1 || !got.UseDHCP {
		t.Fatalf("seed preset reloaded wrongly: %+v", got)
	}
	l := Defaults()
	l.SourceISO = "a.iso"
	if err := s.Save("legacy one", l); err != nil {
		t.Fatal(err)
	}
	got, err = s.Load("legacy one")
	if err != nil {
		t.Fatal(err)
	}
	if got.Method() != MethodLegacy || got.StaticIP != "192.168.1.100" {
		t.Fatalf("legacy preset reloaded wrongly: %+v", got)
	}
}

func TestMethodDefault(t *testing.T) {
	if Defaults().Method() != MethodLegacy || SeedDefaults().Method() != MethodSeed || DefaultMethod != MethodLegacy {
		t.Fatal("method wiring wrong")
	}
}
