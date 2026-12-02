package job

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/config"
	"github.com/BaptisteTellier/autodeploy-web/internal/logbus"
)

type State string

const (
	StatePending  State = "pending"
	StateRunning  State = "running"
	StateDone     State = "done"
	StateFailed   State = "failed"
	StateCanceled State = "canceled"
)

// Job represents one PS1 invocation.
type Job struct {
	ID           string    `json:"id"`
	State        State     `json:"state"`
	Hostname     string    `json:"hostname"`  // from config, for display
	Appliance    string    `json:"appliance"` // VSA/VIA/...
	SourceISO    string    `json:"source_iso"`
	OutputISO    string    `json:"output_iso"`
	ConfigPath   string    `json:"-"` // internal path under /data/configs/.jobs — never expose in API
	CreatedAt    time.Time `json:"created_at"`
	StartedAt    time.Time `json:"started_at,omitempty"`
	FinishedAt   time.Time `json:"finished_at,omitempty"`
	ExitCode     int       `json:"exit_code"`
	ErrorMessage string    `json:"error,omitempty"`

	mu   sync.Mutex
	log  *logbus.Bus[string] // captured stdout/stderr lines + live fan-out
	done chan struct{}

	// secrets holds the non-empty secret values of the job config, so the
	// runner can mask them verbatim in the output. Never exposed.
	secrets []string

	// Cancellation (all under mu). cancelCh is closed to pull a pending job
	// out of the queue; cancel stops a running one.
	cancelCh        chan struct{}
	cancel          context.CancelFunc
	cancelRequested bool
}

const maxBufferedLines = 5000

// SeedISOSuffix ends the file name of a configuration disk (<Hostname>_seed.iso).
// A job whose output ends with it is a seed job.
const SeedISOSuffix = "_seed.iso"

// methodOfOutput derives the install method of a job from its output file.
func methodOfOutput(out string) config.Method {
	if strings.HasSuffix(out, SeedISOSuffix) {
		return config.MethodSeed
	}
	return config.MethodLegacy
}

func newJob(id, hostname, appliance, src, out, cfgPath string) *Job {
	return &Job{
		ID:         id,
		State:      StatePending,
		Hostname:   hostname,
		Appliance:  appliance,
		SourceISO:  src,
		OutputISO:  out,
		ConfigPath: cfgPath,
		CreatedAt:  time.Now(),
		log:        logbus.New[string](maxBufferedLines, nil),
		done:       make(chan struct{}),
		cancelCh:   make(chan struct{}),
	}
}

// newPersistedJob reconstructs a finished, inert Job from a PersistedJob
// loaded out of the database. The done channel is already closed so Done()
// and Subscribe() behave correctly. No goroutine is started.
func newPersistedJob(p PersistedJob) *Job {
	done := make(chan struct{})
	close(done)
	bus := logbus.New[string](maxBufferedLines, nil)
	bus.Close()
	return &Job{
		ID:           p.View.ID,
		State:        p.View.State,
		Hostname:     p.View.Hostname,
		Appliance:    p.View.Appliance,
		SourceISO:    p.View.SourceISO,
		OutputISO:    p.View.OutputISO,
		ConfigPath:   p.ConfigPath,
		CreatedAt:    p.View.CreatedAt,
		StartedAt:    p.View.StartedAt,
		FinishedAt:   p.View.FinishedAt,
		ExitCode:     p.View.ExitCode,
		ErrorMessage: p.View.ErrorMessage,
		log:          bus,
		done:         done,
		cancelCh:     make(chan struct{}),
	}
}

// AppendLine stores one log line and fans it out to live subscribers.
// Sends happen under the bus lock with a non-blocking send, so a slow
// subscriber loses lines but a send can never hit a closed channel.
func (j *Job) AppendLine(line string) { j.log.Publish(line) }

// Snapshot returns the buffered lines (copy) for late subscribers.
func (j *Job) Snapshot() []string { return j.log.Snapshot() }

// Subscribe registers a live channel and returns the buffered history plus
// a cancel function. The channel is closed when the job finishes; after
// that, Subscribe returns the history and an already-closed channel.
func (j *Job) Subscribe(buf int) (history []string, ch <-chan string, cancel func()) {
	return j.log.Subscribe(buf)
}

func (j *Job) closeSubs() { j.log.Close() }

func (j *Job) Done() <-chan struct{} { return j.done }

// markRunning sets State=StateRunning and StartedAt=now under the mutex.
func (j *Job) markRunning() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.State = StateRunning
	j.StartedAt = time.Now()
}

// markResult sets FinishedAt, ExitCode, State, and ErrorMessage under the mutex.
func (j *Job) markResult(state State, exit int, errMsg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.FinishedAt = time.Now()
	j.ExitCode = exit
	j.State = state
	j.ErrorMessage = errMsg
}

// markCanceled sets State=StateCanceled and FinishedAt=now under the mutex.
func (j *Job) markCanceled() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.State = StateCanceled
	j.FinishedAt = time.Now()
}

// StateString returns the current state as a string, safely under the mutex.
func (j *Job) StateString() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return string(j.State)
}

// statusSnapshot returns State and FinishedAt under the mutex. Used by the
// manager's prune/delete bookkeeping so those reads don't race the worker's
// markRunning/markResult writes.
func (j *Job) statusSnapshot() (State, time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.State, j.FinishedAt
}

// JobView is a race-free snapshot of a Job's public fields, safe to pass to
// HTTP handlers and templates without holding the job mutex.
type JobView struct {
	ID           string    `json:"id"`
	State        State     `json:"state"`
	Hostname     string    `json:"hostname"`
	Appliance    string    `json:"appliance"`
	SourceISO    string    `json:"source_iso"`
	OutputISO    string    `json:"output_iso"`
	ConfigPath   string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
	StartedAt    time.Time `json:"started_at,omitempty"`
	FinishedAt   time.Time `json:"finished_at,omitempty"`
	ExitCode     int       `json:"exit_code"`
	ErrorMessage string    `json:"error,omitempty"`

	// Method is derived from the output file name (seed when it ends in
	// _seed.iso). Not serialised: it adds no column and no JSON key.
	Method config.Method `json:"-"`
}

// View returns a race-free snapshot of the job's public fields.
func (j *Job) View() JobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	return JobView{
		ID:           j.ID,
		State:        j.State,
		Hostname:     j.Hostname,
		Appliance:    j.Appliance,
		SourceISO:    j.SourceISO,
		OutputISO:    j.OutputISO,
		ConfigPath:   j.ConfigPath,
		CreatedAt:    j.CreatedAt,
		StartedAt:    j.StartedAt,
		FinishedAt:   j.FinishedAt,
		ExitCode:     j.ExitCode,
		ErrorMessage: j.ErrorMessage,
		Method:       methodOfOutput(j.OutputISO),
	}
}
