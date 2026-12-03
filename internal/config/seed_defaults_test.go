package config

import (
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var seedDefaultLineRe = regexp.MustCompile(`^\s{8}([A-Za-z0-9]+)\s*=\s*(.+?)\s*(#.*)?$`)

// scriptSeedDefaults parses the $seedDefaults table of the vendored
// Set-SeedModeDefault into Go values: string, bool, float64 or []any{}.
func scriptSeedDefaults(t *testing.T) map[string]any {
	t.Helper()
	src := string(readTestdata(t, "autodeploy-keyclass.ps1"))
	start := strings.Index(src, "$seedDefaults = [ordered]@{")
	if start < 0 {
		t.Fatal("seedDefaults table not found in vendored script")
	}
	out := map[string]any{}
	for _, line := range strings.Split(src[start:], "\n")[1:] {
		if strings.TrimSpace(line) == "}" {
			break
		}
		m := seedDefaultLineRe.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("cannot parse seed default line %q", line)
		}
		v := m[2]
		switch {
		case v == "$true":
			out[m[1]] = true
		case v == "$false":
			out[m[1]] = false
		case v == "@()":
			out[m[1]] = []any{}
		case strings.HasPrefix(v, `"`):
			out[m[1]] = strings.Trim(v, `"`)
		default:
			n, err := strconv.Atoi(v)
			if err != nil {
				t.Fatalf("cannot parse value %q of %s", v, m[1])
			}
			out[m[1]] = float64(n)
		}
	}
	if len(out) < 20 {
		t.Fatalf("parsed only %d seed defaults", len(out))
	}
	return out
}

// TestSeedDefaultsMatchScript: each value set by Set-SeedModeDefault equals the
// corresponding SeedDefaults() field.
func TestSeedDefaultsMatchScript(t *testing.T) {
	c := SeedDefaults()
	rv := reflect.ValueOf(c)
	rt := rv.Type()
	byTag := map[string]reflect.Value{}
	for i := 0; i < rt.NumField(); i++ {
		byTag[strings.Split(rt.Field(i).Tag.Get("json"), ",")[0]] = rv.Field(i)
	}
	for k, want := range scriptSeedDefaults(t) {
		f, ok := byTag[k]
		if !ok {
			t.Errorf("script default %s has no Config field", k)
			continue
		}
		var got any
		switch f.Kind() {
		case reflect.String:
			got = f.String()
		case reflect.Bool:
			got = f.Bool()
		case reflect.Int:
			got = float64(f.Int())
		case reflect.Slice:
			if f.Len() != 0 {
				t.Errorf("%s: want empty, got %v", k, f.Interface())
			}
			continue
		default:
			t.Errorf("%s: unexpected kind %s", k, f.Kind())
			continue
		}
		if got != want {
			t.Errorf("%s: SeedDefaults = %v, script = %v", k, got, want)
		}
	}
	if c.LegacyISOPatch || c.Method() != MethodSeed {
		t.Error("SeedDefaults must be the seed method")
	}
	if Defaults().HighAvailabilityTimeout != 3600 || Defaults().ExternalManagersInstallationTimeout != 3600 {
		t.Error("legacy timeouts must stay 3600")
	}
}
