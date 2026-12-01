package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func TestSecretFieldsCoverSchema(t *testing.T) {
	in := map[string]bool{}
	for _, f := range SecretFields {
		in[f] = true
	}
	ty := reflect.TypeOf(Config{})
	for i := 0; i < ty.NumField(); i++ {
		n := ty.Field(i).Name
		l := strings.ToLower(n)
		if !strings.Contains(l, "password") && !strings.Contains(l, "secret") && !strings.Contains(l, "token") {
			continue
		}
		if ty.Field(i).Type.Kind() != reflect.String {
			continue // flags such as *IsMfaEnabled are not secrets
		}
		if !in[n] {
			t.Errorf("field %s looks secret but is not in SecretFields", n)
		}
	}
	for _, f := range SecretFields {
		if _, ok := ty.FieldByName(f); !ok {
			t.Errorf("SecretFields lists unknown field %s", f)
		}
	}
}

func TestPublicValuesDefaults(t *testing.T) {
	got := PublicValues(Defaults())
	sort.Strings(got)
	want := []string{"VeeamAdminMfaSecretKey", "VeeamAdminPassword", "VeeamSoMfaSecretKey", "VeeamSoPassword", "VeeamSoRecoveryToken"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PublicValues(Defaults()) = %v, want %v", got, want)
	}
}

func TestFreshSecretsValidate(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		c := Defaults()
		c.SourceISO = "x.iso"
		s := FreshSecrets()
		s.Apply(&c)
		if errs := Validate(c); len(errs) > 0 {
			t.Fatalf("run %d: Validate: %v (%+v)", i, errs, s)
		}
		if pv := PublicValues(c); len(pv) > 0 {
			t.Fatalf("run %d: fresh secrets reported public: %v", i, pv)
		}
		if s.AdminMfa == s.SoMfa || s.AdminPassword == s.SoPassword {
			t.Fatalf("run %d: admin and SO values must differ", i)
		}
		if seen[s.AdminPassword] {
			t.Fatalf("run %d: repeated password", i)
		}
		seen[s.AdminPassword] = true
	}
}

func TestSamplesReportPublic(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "samples", "*.json"))
	if len(files) == 0 {
		t.Skip("no samples")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		c := Defaults()
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if len(PublicValues(c)) == 0 {
			t.Errorf("%s: expected at least one public secret", filepath.Base(f))
		}
	}
}

func TestPublicValuesIgnoresDisabledAndEmpty(t *testing.T) {
	c := Defaults()
	FreshSecrets().Apply(&c)
	c.VCSPPassword = "Aa1!Bb2!Cc3!Dd4!"
	c.VCSPConnection = false
	if pv := PublicValues(c); len(pv) != 0 {
		t.Fatalf("disabled VCSP must be ignored: %v", pv)
	}
	c.VCSPConnection = true
	if pv := PublicValues(c); len(pv) != 1 || pv[0] != "VCSPPassword" {
		t.Fatalf("got %v", pv)
	}
	c = Defaults()
	FreshSecrets().Apply(&c)
	c.VeeamSoMfaSecretKey = c.VeeamAdminMfaSecretKey
	if pv := PublicValues(c); len(pv) != 1 || pv[0] != "VeeamSoMfaSecretKey" {
		t.Fatalf("identical seeds: %v", pv)
	}
}

func TestOutputISOValidation(t *testing.T) {
	for in, ok := range map[string]bool{"": true, "a.iso": true, "A.ISO": true, "job-config.json": false, "../x.iso": false, `sub\x.iso`: false} {
		c := Defaults()
		c.SourceISO = "x.iso"
		FreshSecrets().Apply(&c)
		c.OutputISO = in
		bad := false
		for _, e := range Validate(c) {
			if e.Field == "OutputISO" {
				bad = true
			}
		}
		if bad == ok {
			t.Errorf("OutputISO %q: valid=%v, want %v", in, !bad, ok)
		}
	}
}

func TestSecretValues(t *testing.T) {
	c := Config{VeeamAdminPassword: "a", VCSPPassword: "", ConfigPasswordSo: "z"}
	got := SecretValues(c)
	if !reflect.DeepEqual(got, []string{"a", "z"}) {
		t.Fatalf("got %v", got)
	}
}

func TestTightenModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes only")
	}
	root := t.TempDir()
	d := filepath.Join(root, "configs", ".jobs")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(d, "x.json")
	if err := os.WriteFile(f, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, failed := TightenModes(root)
	if failed != 0 || changed < 2 {
		t.Fatalf("changed=%d failed=%d", changed, failed)
	}
	if st, _ := os.Stat(f); st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", st.Mode().Perm())
	}
	if st, _ := os.Stat(d); st.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", st.Mode().Perm())
	}
}
