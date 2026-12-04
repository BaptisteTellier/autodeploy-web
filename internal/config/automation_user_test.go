package config

import (
	"strings"
	"testing"
)

func seedWithAutomation(t *testing.T) Config {
	t.Helper()
	c := SeedDefaults()
	c.ApplianceType = "VSA"
	c.Hostname = "vsa01"
	c.UseDHCP = true
	FreshSeedSecrets().Apply(&c)
	SetAutomationUser(&c, true, []string{"time", "monitoring"}, 30)
	return c
}

func TestNewAPIKeyValueFormat(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		k := NewAPIKeyValue()
		if !AutomationKeyRe.MatchString(k) || len(k) != 69 {
			t.Fatalf("bad key format %q", k)
		}
		if seen[k] {
			t.Fatal("duplicate key")
		}
		seen[k] = true
	}
}

func TestFillGivesFreshSecretsEachBuild(t *testing.T) {
	a, b := seedWithAutomation(t), seedWithAutomation(t)
	FillAutomationUser(&a)
	FillAutomationUser(&b)
	ka, ok := AutomationKey(a)
	kb, _ := AutomationKey(b)
	if !ok || ka == kb {
		t.Fatalf("keys %q %q: want two different keys", ka, kb)
	}
	i, _ := FindAutomationUser(a.Users)
	u := a.Users[i]
	if u.Password == "" || u.Role != RoleHostAdmin || *u.IsMfaEnabled || *u.IsTempPass || len(u.VbrRoles) != 0 {
		t.Fatalf("automation user: %+v", u)
	}
	if !strings.Contains(u.APIKeys[0].Description, "vsa01") || u.APIKeys[0].Name != AutomationKeyName {
		t.Errorf("key name/description: %+v", u.APIKeys[0])
	}
	if errs := Validate(a); len(errs) > 0 {
		t.Fatalf("filled config does not validate: %v", errs)
	}
	secrets := strings.Join(SecretValues(a), "\n")
	if !strings.Contains(secrets, ka) || !strings.Contains(secrets, u.Password) {
		t.Error("automation secrets are not masked in logs")
	}
}

func TestBlankKeepsIntentOnly(t *testing.T) {
	c := seedWithAutomation(t)
	FillAutomationUser(&c)
	orig, _ := AutomationKey(c)
	shown := c
	BlankAutomationUser(&shown)
	if _, ok := AutomationKey(shown); ok {
		t.Fatal("key kept after Blank")
	}
	i, _ := FindAutomationUser(shown.Users)
	if shown.Users[i].Password != "" {
		t.Fatal("password kept after Blank")
	}
	if a := AutomationOf(shown); !a.On || a.ValidDays != 30 || !a.HasScope("time") {
		t.Fatalf("intent lost: %+v", a)
	}
	if k, _ := AutomationKey(c); k != orig {
		t.Fatal("Blank changed the caller's config (shared slice)")
	}
}

func TestStoreSaveBlanksAutomationUser(t *testing.T) {
	st := NewStore(t.TempDir())
	c := seedWithAutomation(t)
	FillAutomationUser(&c)
	key, _ := AutomationKey(c)
	if err := st.Save("tpl", c); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load("tpl")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := AutomationKey(got); ok {
		t.Fatal("template holds the key")
	}
	if !AutomationOf(got).On {
		t.Fatal("template lost the intent")
	}
	raw := strings.Join(SecretValues(got), "")
	if strings.Contains(raw, key) {
		t.Fatal("key value in saved template")
	}
}

func TestAutomationValidation(t *testing.T) {
	c := seedWithAutomation(t)
	FillAutomationUser(&c)
	i, _ := FindAutomationUser(c.Users)
	bad := func(mut func(u *SeedUser), field string) {
		t.Helper()
		cc := c
		cc.Users = append([]SeedUser(nil), c.Users...)
		u := cc.Users[i]
		u.APIKeys = append([]APIKey(nil), u.APIKeys...)
		mut(&u)
		cc.Users[i] = u
		errs := Validate(cc)
		for _, e := range errs {
			if strings.Contains(e.Field, field) {
				return
			}
		}
		t.Errorf("no error on %s: %v", field, errs)
	}
	bad(func(u *SeedUser) { u.APIKeys[0].Value = "vhmk_short" }, "value")
	bad(func(u *SeedUser) { u.APIKeys[0].ValidForDays = 0 }, "validForDays")
	bad(func(u *SeedUser) { u.APIKeys[0].ValidForDays = 366 }, "validForDays")
	bad(func(u *SeedUser) { u.APIKeys[0].Scopes = []string{"everything"} }, "scopes")
	bad(func(u *SeedUser) { u.Role = RoleUser; u.IsMfaEnabled = nil }, "role")
}

func TestHandWrittenUsersUnchanged(t *testing.T) {
	c := SeedDefaults()
	c.ApplianceType = "VSA"
	c.UseDHCP = true
	c.Hostname = "vsa02"
	FreshSeedSecrets().Apply(&c)
	c.Users = []SeedUser{{Name: "ops", Password: "Ch@ng3M3-0ps-Pw-9x", Role: RoleHostAdmin,
		APIKeys: []APIKey{{Value: "anything", Name: "k", Scopes: []string{"custom"}, ValidForDays: 0}}}}
	if errs := Validate(c); len(errs) > 0 {
		t.Fatalf("hand-written user now refused: %v", errs)
	}
}

func TestSetAutomationUserLegacyIsNoop(t *testing.T) {
	c := Defaults()
	SetAutomationUser(&c, true, []string{"time"}, 30)
	if len(c.Users) != 0 {
		t.Fatal("legacy config got an automation user")
	}
	s := seedWithAutomation(t)
	s.Users = append(s.Users, SeedUser{Name: "Autodeploy-API", Role: RoleUser})
	SetAutomationUser(&s, false, nil, 0)
	if _, ok := FindAutomationUser(s.Users); ok {
		t.Fatal("reserved name kept when the option is off")
	}
}
