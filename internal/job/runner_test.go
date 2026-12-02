package job

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestMain doubles as the fake "pwsh" used by the runner tests: when
// GO_WANT_HELPER_PROCESS=1 the test binary runs helperMain instead of the
// tests (before flag parsing, because the runner passes pwsh-style flags).
func TestMain(m *testing.M) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") == "1" {
		os.Exit(helperMain())
	}
	os.Exit(m.Run())
}

func helperMain() int {
	switch os.Getenv("HELPER_MODE") {
	case "long":
		fmt.Println("before")
		fmt.Println(strings.Repeat("x", 2<<20))
		fmt.Println("after")
		return 0
	case "secret":
		fmt.Println(`"VeeamAdminPassword": "S3cret!Value"`)
		fmt.Println("token is S3cret!Value here")
		return 0
	case "sleep":
		fmt.Println("sleeping")
		time.Sleep(2 * time.Minute)
		return 0
	case "holdopen":
		// Start a grandchild that inherits stdout and outlives us.
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "HELPER_MODE=sleepchild")
		c.Dir = os.TempDir() // don't pin the per-job staging dir (Windows)
		c.Stdout = os.Stdout
		c.Stderr = os.Stderr
		if err := c.Start(); err != nil {
			fmt.Println("start child:", err)
			return 3
		}
		fmt.Println("parent done")
		return 0
	case "sleepchild":
		time.Sleep(waitDelay + 2*time.Second)
		return 0
	case "seed":
		// Like autodeploy.ps1 v2.10 in seed mode: write the SeedISO named in the
		// staged config (-ConfigFile <name>) into the working directory.
		var cfgName string
		for i, a := range os.Args {
			if a == "-ConfigFile" && i+1 < len(os.Args) {
				cfgName = os.Args[i+1]
			}
		}
		raw, err := os.ReadFile(cfgName)
		if err != nil {
			fmt.Println("read config:", err)
			return 4
		}
		var c struct{ SeedISO string }
		if err := json.Unmarshal(raw, &c); err != nil || c.SeedISO == "" {
			fmt.Println("no SeedISO in config")
			return 5
		}
		if err := os.WriteFile(c.SeedISO, []byte("seed-iso"), 0o600); err != nil {
			fmt.Println("write seed:", err)
			return 6
		}
		fmt.Println("seed written", c.SeedISO)
		return 0
	case "exit7":
		return 7
	}
	fmt.Println("hello")
	return 0
}

func TestScrubPatterns(t *testing.T) {
	r := &Runner{Secrets: []string{"Bare$ecret123"}}
	cases := map[string]string{
		`VeeamAdminPassword: hunter2`:                        `VeeamAdminPassword: ***`,
		`"VeeamAdminPassword": "hunter2"`:                    `"VeeamAdminPassword": ***"`,
		`VeeamSoPassword: x1`:                                `VeeamSoPassword: ***`,
		`"VeeamSoMfaSecretKey": "JBSWY3DPEHPK3PXP"`:          `"VeeamSoMfaSecretKey": ***"`,
		`recoverytoken=12345678-90ab-cdef-1234-567890abcdef`: `recoverytoken=***`,
		`echo Bare$ecret123 done`:                            `echo *** done`,
		`nothing secret here`:                                `nothing secret here`,
	}
	for in, want := range cases {
		if got := r.scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLineWriterTruncatesAndContinues(t *testing.T) {
	var lines []string
	var mu = new(lockedMutex)
	w := newLineWriter(&mu.Mutex, func(s string) { lines = append(lines, s) })
	big := strings.Repeat("y", maxLineBytes+500)
	// Write in odd chunks to exercise the buffering.
	payload := "a\r\n" + big + "\nb\npartial"
	for len(payload) > 0 {
		n := 7777
		if n > len(payload) {
			n = len(payload)
		}
		if _, err := w.Write([]byte(payload[:n])); err != nil {
			t.Fatal(err)
		}
		payload = payload[n:]
	}
	w.Flush()
	if len(lines) != 4 || lines[0] != "a" || !strings.HasSuffix(lines[1], "[line truncated]") || lines[2] != "b" || lines[3] != "partial" {
		t.Fatalf("lines: %d %q %q", len(lines), first(lines, 0), first(lines, 2))
	}
	if len(lines[1]) > maxLineBytes+len(" [line truncated]") {
		t.Fatalf("truncated line too long: %d", len(lines[1]))
	}
}

func TestChildEnvStripsAdminCredentials(t *testing.T) {
	got := childEnv([]string{"A=1", "ADMIN_PASSWORD=x", "admin_password_hash=y", "ADMIN_PASSWORDS=keep"})
	if strings.Join(got, ",") != "A=1,ADMIN_PASSWORDS=keep" {
		t.Fatalf("got %v", got)
	}
}

func first(s []string, i int) string {
	if i < len(s) {
		if len(s[i]) > 40 {
			return s[i][:40] + "…"
		}
		return s[i]
	}
	return "<none>"
}
