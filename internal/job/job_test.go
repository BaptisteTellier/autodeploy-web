package job

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
)

type lockedMutex struct{ sync.Mutex }

// newTestManager returns a Manager whose "pwsh" is this test binary running
// helperMain in the given mode.
func newTestManager(t *testing.T, mode string) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	ad := filepath.Join(dir, "ad")
	if err := os.MkdirAll(ad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ad, "autodeploy.ps1"), []byte("# fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := config.EnsureDataLayout(dir); err != nil {
		t.Fatal(err)
	}
	m := NewManager(Options{
		DataDir:       dir,
		AutodeployDir: ad,
		PSScript:      "autodeploy.ps1",
		MaxConcurrent: 1,
		Command:       os.Args[0],
		ExtraEnv:      []string{"GO_WANT_HELPER_PROCESS=1", "HELPER_MODE=" + mode},
	})
	return m, dir
}

func testConfig() config.Config {
	c := config.Defaults()
	c.SourceISO = "src.iso"
	c.Hostname = "vsa01"
	return c
}

func waitDone(t *testing.T, j *Job, d time.Duration) {
	t.Helper()
	select {
	case <-j.Done():
	case <-time.After(d):
		t.Fatalf("job %s not done after %s (state %s)", j.ID, d, j.StateString())
	}
}

func TestJobLongLineTruncatedAndContinues(t *testing.T) {
	m, dir := newTestManager(t, "long")
	j, err := m.Submit(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, j, 30*time.Second)
	v := j.View()
	if v.State != StateDone {
		t.Fatalf("state %s err %q", v.State, v.ErrorMessage)
	}
	all := strings.Join(j.Snapshot(), "\n")
	if !strings.Contains(all, "[line truncated]") || !strings.Contains(all, "\nafter") {
		t.Fatalf("missing truncation marker or later line")
	}
	// job-config.json snapshot exists and the .jobs input is gone.
	if _, err := os.Stat(filepath.Join(dir, "output", j.ID, "job-config.json")); err != nil {
		t.Fatalf("job-config.json: %v", err)
	}
	if _, err := os.Stat(j.ConfigPath); !os.IsNotExist(err) {
		t.Fatalf(".jobs file should be removed, stat err=%v", err)
	}
}

func TestJobSecretsScrubbed(t *testing.T) {
	m, _ := newTestManager(t, "secret")
	c := testConfig()
	c.VeeamAdminPassword = "S3cret!Value"
	j, err := m.Submit(c)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, j, 30*time.Second)
	if all := strings.Join(j.Snapshot(), "\n"); strings.Contains(all, "S3cret!Value") {
		t.Fatalf("secret leaked in log:\n%s", all)
	}
}

func TestJobExitCode(t *testing.T) {
	m, _ := newTestManager(t, "exit7")
	j, _ := m.Submit(testConfig())
	waitDone(t, j, 30*time.Second)
	if v := j.View(); v.State != StateFailed || v.ExitCode != 7 {
		t.Fatalf("state %s exit %d", v.State, v.ExitCode)
	}
}

func TestJobGrandchildHoldingOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for WaitDelay")
	}
	m, _ := newTestManager(t, "holdopen")
	start := time.Now()
	// The grandchild outlives the job by design; let it exit before the
	// temp dir and test binary are removed (Windows keeps them locked).
	t.Cleanup(func() { time.Sleep(time.Until(start.Add(waitDelay + 4*time.Second))) })
	j, _ := m.Submit(testConfig())
	waitDone(t, j, waitDelay+15*time.Second)
	if el := time.Since(start); el > waitDelay+10*time.Second {
		t.Fatalf("took %s", el)
	}
	if v := j.View(); v.State != StateDone {
		t.Fatalf("state %s err %q", v.State, v.ErrorMessage)
	}
}

func TestCancelRunningAndPending(t *testing.T) {
	m, _ := newTestManager(t, "sleep")
	a, _ := m.Submit(testConfig())
	b, _ := m.Submit(testConfig())
	// Wait until a is running.
	deadline := time.Now().Add(20 * time.Second)
	for a.StateString() != string(StateRunning) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if err := m.Cancel(b.ID); err != nil {
		t.Fatal(err)
	}
	waitDone(t, b, 10*time.Second)
	if v := b.View(); v.State != StateCanceled || !v.StartedAt.IsZero() {
		t.Fatalf("pending b: state %s started %v", v.State, v.StartedAt)
	}
	if _, err := os.Stat(b.ConfigPath); !os.IsNotExist(err) {
		t.Fatalf("pending cancel must delete .jobs file")
	}
	if err := m.Cancel(a.ID); err != nil {
		t.Fatal(err)
	}
	waitDone(t, a, 20*time.Second)
	if v := a.View(); v.State != StateCanceled {
		t.Fatalf("running a: state %s", v.State)
	}
	if err := m.Cancel(a.ID); !errors.Is(err, ErrFinished) {
		t.Fatalf("cancel finished: %v", err)
	}
	if err := m.Cancel("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel unknown: %v", err)
	}
}

func TestJobSubscribeAfterFinish(t *testing.T) {
	m, _ := newTestManager(t, "")
	j, _ := m.Submit(testConfig())
	waitDone(t, j, 30*time.Second)
	hist, ch, cancel := j.Subscribe(0)
	defer cancel()
	if len(hist) == 0 {
		t.Fatal("expected history")
	}
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed after finish")
	}
}

func TestSeedJobWritesConfigurationDisk(t *testing.T) {
	m, dir := newTestManager(t, "seed")
	c := config.SeedDefaults()
	c.Hostname = "vsa01"
	c.VeeamAdminPassword = "Adm1n!Passw0rd#xyz"
	c.SourceISO = "ignored.iso" // a seed job never uses the source ISO
	c.OutputISO = "ignored-out.iso"
	c.UseDHCP = false
	c.StaticIP, c.Subnet, c.Gateway = "10.0.0.5", "255.255.255.0", "10.0.0.1"
	c.MacAddress = "00:50:56:01:02:03"

	j, err := m.Submit(c)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, j, 30*time.Second)
	v := j.View()
	if v.State != StateDone {
		t.Fatalf("state %s err %q log:\n%s", v.State, v.ErrorMessage, strings.Join(j.Snapshot(), "\n"))
	}
	if v.Method != config.MethodSeed {
		t.Fatalf("Method = %v, want seed", v.Method)
	}
	if v.OutputISO != "vsa01_seed.iso" || v.SourceISO != "" {
		t.Fatalf("OutputISO %q SourceISO %q", v.OutputISO, v.SourceISO)
	}
	if _, err := os.Stat(filepath.Join(dir, "output", j.ID, "vsa01_seed.iso")); err != nil {
		t.Fatalf("seed ISO not in the job output: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "output", j.ID, "job-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{`"LegacyISOPatch": false`, `"SeedISO": "vsa01_seed.iso"`, `"MacAddress"`} {
		if !strings.Contains(s, want) {
			t.Errorf("job-config.json lacks %s:\n%s", want, s)
		}
	}
	for _, bad := range []string{"SourceISO", "OutputISO", "InPlace", "GrubTimeout"} {
		if strings.Contains(s, bad) {
			t.Errorf("job-config.json holds legacy key %s", bad)
		}
	}
}

func TestLegacyJobViewMethod(t *testing.T) {
	m, _ := newTestManager(t, "long")
	j, err := m.Submit(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, j, 30*time.Second)
	if got := j.View().Method; got != config.MethodLegacy {
		t.Fatalf("Method = %v, want legacy", got)
	}
}
