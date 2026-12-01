package job

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// maxLineBytes is the longest output line forwarded as-is; longer lines are
// cut and marked, and reading continues (a long line never stalls pwsh).
const maxLineBytes = 1 << 20

// waitDelay bounds how long Wait keeps reading output after pwsh exits (a
// grandchild holding stdout open can no longer hang the job).
const waitDelay = 10 * time.Second

// Runner executes one invocation of autodeploy.ps1.
type Runner struct {
	AutodeployDir string // where the PS1 lives, e.g. /opt/autodeploy
	PSScript      string // autodeploy.ps1
	IsoDir        string // /data/iso — where source ISOs live
	OutputDir     string // /data/output  (job subfolder created here)
	LicenseDir    string // /data/license
	ConfDir       string // /data/conf
	JobID         string // per-job output subfolder: OutputDir/JobID/
	SourceISO     string // bare filename of the source ISO (e.g. "veeam.iso")
	WorkDir       string // base dir for per-job staging dirs, e.g. /data/work

	// OverrideScript, if non-empty and the file exists, is used instead of
	// AutodeployDir/PSScript. Populated from /data/autodeploy/autodeploy.ps1
	// when the user triggers a runtime update from the admin page.
	OverrideScript string

	// ConfigPath is the absolute path to the JSON the PS1 reads.
	ConfigPath string

	// OnLine receives each captured stdout/stderr line, scrubbed.
	OnLine func(string)

	// Command is the executable to run (default "pwsh").
	Command string
	// ExtraEnv is appended to the child environment.
	ExtraEnv []string
	// Secrets are exact values masked in every output line (in addition to
	// the key=value regexes). Empty strings are ignored.
	Secrets []string
}

// Run launches pwsh and blocks until completion. Returns the process exit
// code (or -1 on spawn failure) and any I/O error.
// Each job gets its own fresh staging dir under WorkDir/<jobID>; the whole
// dir is removed via defer after the run, giving clean per-job isolation.
func (r *Runner) Run(ctx context.Context) (int, error) {
	if r.OnLine == nil {
		r.OnLine = func(string) {}
	}

	scriptPath := filepath.Join(r.AutodeployDir, r.PSScript)
	// Prefer runtime override when it exists.
	if r.OverrideScript != "" {
		if _, err := os.Stat(r.OverrideScript); err == nil {
			scriptPath = r.OverrideScript
		}
	}
	if _, err := os.Stat(scriptPath); err != nil {
		return -1, fmt.Errorf("autodeploy.ps1 not found at %s: %w", scriptPath, err)
	}
	if _, err := os.Stat(r.ConfigPath); err != nil {
		return -1, fmt.Errorf("config file missing: %w", err)
	}

	// Per-job staging directory under /data/work/<jobID> — same filesystem as
	// /data/output so that moving large ISOs is an instant rename, not a copy.
	stageDir := filepath.Join(r.WorkDir, r.JobID)
	if err := os.MkdirAll(stageDir, 0o700); err != nil {
		return -1, fmt.Errorf("create staging dir: %w", err)
	}
	defer os.RemoveAll(stageDir)

	// Symlink the source ISO into the staging dir so the PS1 finds it by bare name.
	// Base the name so a crafted SourceISO can't point the symlink outside IsoDir.
	if r.SourceISO != "" {
		iso := filepath.Base(r.SourceISO)
		src := filepath.Join(r.IsoDir, iso)
		dst := filepath.Join(stageDir, iso)
		if err := os.Symlink(src, dst); err != nil {
			r.OnLine(fmt.Sprintf("[warn] symlink source ISO: %v", err))
		}
	}

	// Symlink companion folders the PS1 may consult.
	for _, m := range []struct{ Name, Source string }{
		{"license", r.LicenseDir},
		{"conf", r.ConfDir},
	} {
		if m.Source == "" {
			continue
		}
		_ = os.Symlink(m.Source, filepath.Join(stageDir, m.Name))
	}

	// Stage the PS1 into cwd so the PS1 can reference files with bare names.
	stagedScript := filepath.Join(stageDir, r.PSScript)
	if err := copyFile(scriptPath, stagedScript); err != nil {
		return -1, fmt.Errorf("stage script: %w", err)
	}

	// Stage the config under a hidden name to avoid collisions.
	stagedConfig := filepath.Join(stageDir, ".job-"+filepath.Base(r.ConfigPath))
	if err := copyFile(r.ConfigPath, stagedConfig); err != nil {
		return -1, fmt.Errorf("stage config: %w", err)
	}

	// These ephemeral files must not be collected as job outputs.
	skipSet := map[string]bool{
		filepath.Base(stagedScript): true,
		filepath.Base(stagedConfig): true,
	}

	args := []string{
		"-NoLogo", "-NoProfile", "-ExecutionPolicy", "Bypass",
		"-File", stagedScript,
		"-ConfigFile", filepath.Base(stagedConfig),
	}

	command := r.Command
	if command == "" {
		command = "pwsh"
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = stageDir
	cmd.Env = append(childEnv(os.Environ()), "POWERSHELL_TELEMETRY_OPTOUT=1")
	cmd.Env = append(cmd.Env, r.ExtraEnv...)

	// Writers instead of pipes: exec copies output in its own goroutines and
	// Wait returns at most WaitDelay after the process exits, even if a
	// grandchild keeps the descriptors open. Lines are split, cut at 1 MiB,
	// scrubbed and forwarded; the shared mutex serialises both streams.
	var outMu sync.Mutex
	stdoutW := newLineWriter(&outMu, r.emit)
	stderrW := newLineWriter(&outMu, r.emit)
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	cmd.WaitDelay = waitDelay

	r.OnLine(fmt.Sprintf("[%s] $ %s %s", time.Now().Format(time.RFC3339), command, strings.Join(args, " ")))
	r.OnLine(fmt.Sprintf("[%s] cwd: %s", time.Now().Format(time.RFC3339), stageDir))

	if err := cmd.Start(); err != nil {
		return -1, err
	}

	err := cmd.Wait()
	stdoutW.Flush()
	stderrW.Flush()
	exit := 0
	if err != nil {
		var ee *exec.ExitError
		switch {
		case errors.Is(err, exec.ErrWaitDelay):
			// The process exited but something kept its output open: its own
			// exit code decides the result.
			if cmd.ProcessState != nil {
				exit = cmd.ProcessState.ExitCode()
			}
			r.OnLine(fmt.Sprintf("[warn] output still open after exit; closed after %s", waitDelay))
			err = nil
		case errors.As(err, &ee):
			exit = ee.ExitCode()
			err = nil // exit code reported separately
		default:
			exit = -1
		}
	}

	// Move all regular files in the staging dir (excluding staged inputs) to
	// OutputDir/JobID/. defer os.RemoveAll(stageDir) cleans the rest.
	if r.JobID != "" {
		r.collectOutputs(stageDir, skipSet)
	}

	return exit, err
}

// collectOutputs moves every regular file in stageDir (not in skip, not a
// symlink, not a directory) into OutputDir/JobID/. Because the staging dir is
// per-job and freshly created, every regular file that wasn't staged by us IS
// a job output. defer os.RemoveAll(stageDir) in the caller handles cleanup.
func (r *Runner) collectOutputs(stageDir string, skip map[string]bool) {
	jobOut := filepath.Join(r.OutputDir, r.JobID)
	if err := os.MkdirAll(jobOut, 0o700); err != nil {
		r.OnLine(fmt.Sprintf("[output-error] mkdir %s: %v", jobOut, err))
		return
	}

	entries, err := os.ReadDir(stageDir)
	if err != nil {
		r.OnLine(fmt.Sprintf("[output-error] readdir %s: %v", stageDir, err))
		return
	}
	for _, e := range entries {
		name := e.Name()
		if skip[name] {
			continue
		}
		// Skip symlinks and directories.
		linfo, lerr := os.Lstat(filepath.Join(stageDir, name))
		if lerr != nil || linfo.Mode()&os.ModeSymlink != 0 || linfo.IsDir() {
			continue
		}

		src := filepath.Join(stageDir, name)
		dst := filepath.Join(jobOut, name)
		if mvErr := os.Rename(src, dst); mvErr != nil {
			// Cross-device fallback (different mount points).
			if cpErr := copyFile(src, dst); cpErr == nil {
				_ = os.Remove(src)
				r.OnLine(fmt.Sprintf("[output] %s", name))
			} else {
				r.OnLine(fmt.Sprintf("[output-error] %s: %v", name, cpErr))
				continue
			}
		} else {
			r.OnLine(fmt.Sprintf("[output] %s", name))
		}
		// The rename keeps whatever mode pwsh gave the file; outputs may
		// embed credentials (kickstart, ISO), so restrict them.
		_ = os.Chmod(dst, 0o600)
	}
}

// emit scrubs one line and forwards it to OnLine.
func (r *Runner) emit(line string) { r.OnLine(r.scrub(line)) }

// lineWriter splits written bytes into lines, cuts lines longer than
// maxLineBytes (marking them) and keeps draining, then calls out per line.
type lineWriter struct {
	mu        *sync.Mutex
	out       func(string)
	buf       []byte
	truncated bool // current line already cut; drop until the next newline
}

func newLineWriter(mu *sync.Mutex, out func(string)) *lineWriter {
	return &lineWriter{mu: mu, out: out}
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		var chunk []byte
		if i < 0 {
			chunk, p = p, nil
		} else {
			chunk, p = p[:i], p[i+1:]
		}
		if !w.truncated {
			room := maxLineBytes - len(w.buf)
			if len(chunk) > room {
				w.buf = append(w.buf, chunk[:room]...)
				w.out(strings.TrimRight(string(w.buf), "\r") + " [line truncated]")
				w.buf = w.buf[:0]
				w.truncated = true
			} else {
				w.buf = append(w.buf, chunk...)
			}
		}
		if i >= 0 { // end of line
			if !w.truncated {
				w.out(strings.TrimRight(string(w.buf), "\r"))
			}
			w.buf = w.buf[:0]
			w.truncated = false
		}
	}
	return n, nil
}

// Flush emits the last partial line, if any.
func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 && !w.truncated {
		w.out(strings.TrimRight(string(w.buf), "\r"))
	}
	w.buf = w.buf[:0]
	w.truncated = false
}

// childEnv drops the admin credentials of autodeploy-web itself: the PS1
// never needs them.
func childEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		switch strings.ToUpper(k) {
		case "ADMIN_PASSWORD", "ADMIN_PASSWORD_HASH":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// scrub masks anything that looks like a Veeam password or MFA secret.
// The key may be followed by a closing quote (JSON: "Key": "value") before
// the separator; "Password" also matches compound keys such as
// ConfigPasswordSo.
var (
	rePwd    = regexp.MustCompile(`(?i)(password[a-z]*"?\s*[:=]\s*)("?[^"\s,;]+)`)
	reMfa    = regexp.MustCompile(`(?i)(mfasecretkey"?\s*[:=]\s*)("?[A-Z2-7]{16,32})`)
	reToken  = regexp.MustCompile(`(?i)(recoverytoken"?\s*[:=]\s*)("?[0-9a-f-]{36})`)
	reVCSPpw = regexp.MustCompile(`(?i)(VCSPPassword"?\s*[:=]\s*)("?[^"\s,;]+)`)
)

// scrub first replaces the exact secret values of this job, then applies
// the key=value regexes as a second layer.
func (r *Runner) scrub(s string) string {
	for _, v := range r.Secrets {
		if v != "" {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	return scrubPatterns(s)
}

func scrubPatterns(s string) string {
	s = rePwd.ReplaceAllString(s, `${1}***`)
	s = reMfa.ReplaceAllString(s, `${1}***`)
	s = reToken.ReplaceAllString(s, `${1}***`)
	s = reVCSPpw.ReplaceAllString(s, `${1}***`)
	return s
}
