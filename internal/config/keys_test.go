package config

import (
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.ReplaceAll(string(b), "\r\n", "\n"))
}

// TestKeyListsMatchScript compares the compiled key lists with the vendored
// $script:KeyClass block, with the same classes.
func TestKeyListsMatchScript(t *testing.T) {
	script, err := ParseKeyClass(readTestdata(t, "autodeploy-keyclass.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	missing, wrong, extra := KeyListDiff(script)
	if len(missing)+len(wrong)+len(extra) > 0 {
		t.Fatalf("compiled key lists differ from testdata/autodeploy-keyclass.ps1: missing from script %v, other class %v, only in script %v", missing, wrong, extra)
	}
	if len(script) != len(ExpectedKeyClasses()) {
		t.Fatalf("script has %d keys, compiled lists %d", len(script), len(ExpectedKeyClasses()))
	}
}

// TestKeyListsHaveNoDuplicates: a key sits in exactly one list.
func TestKeyListsHaveNoDuplicates(t *testing.T) {
	seen := map[string]bool{}
	for _, l := range [][]string{SharedKeys, LegacyKeys, SeedKeys, Unmodelled} {
		for _, k := range l {
			if seen[k] {
				t.Errorf("key %s is listed twice", k)
			}
			seen[k] = true
		}
	}
}

// TestConfigMatchesKeyLists: every JSON key of Config is in a key list, and
// every listed key has a Config field except the Unmodelled ones.
func TestConfigMatchesKeyLists(t *testing.T) {
	fields := map[string]bool{}
	ty := reflect.TypeOf(Config{})
	for i := 0; i < ty.NumField(); i++ {
		tag := strings.Split(ty.Field(i).Tag.Get("json"), ",")[0]
		fields[tag] = true
	}
	exp := ExpectedKeyClasses()
	for f := range fields {
		if _, ok := exp[f]; !ok {
			t.Errorf("Config field %s is in no key list", f)
		}
	}
	for k := range exp {
		if !fields[k] && !contains(Unmodelled, k) {
			t.Errorf("key %s is listed but Config has no field for it", k)
		}
	}
}

func TestParseKeyClassErrors(t *testing.T) {
	if _, err := ParseKeyClass([]byte("nothing here")); err == nil {
		t.Error("block-less source must fail")
	}
	if _, err := ParseKeyClass([]byte("$script:KeyClass = [ordered]@{\n}\n")); err == nil {
		t.Error("empty block must fail")
	}
	got, err := ParseKeyClass([]byte("x\r\n$script:KeyClass = [ordered]@{\r\n    A = 'Common'\r\n    B   = 'Seed'\r\n}\r\n$other = @{ C = 'Legacy' }\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]string{"A": "Common", "B": "Seed"}) {
		t.Fatalf("got %v", got)
	}
}

func TestKeyListDiff(t *testing.T) {
	script := ExpectedKeyClasses()
	delete(script, "Hostname")
	script["Users"] = "Common"
	script["Zzz"] = "Seed"
	missing, wrong, extra := KeyListDiff(script)
	sort.Strings(missing)
	if !reflect.DeepEqual(missing, []string{"Hostname"}) || !reflect.DeepEqual(wrong, []string{"Users"}) || !reflect.DeepEqual(extra, []string{"Zzz"}) {
		t.Fatalf("missing %v wrong %v extra %v", missing, wrong, extra)
	}
}
