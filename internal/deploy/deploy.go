// Package deploy orchestrates a multi-VM Veeam topology deployment (Layer 2):
// for each node it uploads an already-built ISO to the target hypervisor,
// creates the VM (with role-derived disks), attaches the ISO and sets the boot
// order. It deliberately stops short of powering on / wiring by default — those
// are gated by Spec.PowerOn and a later Veeam-REST wiring step.
//
// The ISOs are produced beforehand by the Wizard/job pipeline and selected as
// output folders in the UI — deploy never (re)builds an ISO. The orchestrator
// depends only on hypervisor.Hypervisor, so it is unit-testable with a mock.
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
	"github.com/BaptisteTellier/autodeploy-web/internal/logbus"
	"github.com/google/uuid"
)

// ErrSeedLeft is returned by Delete while a configuration disk may still be on
// the hypervisor storage (it holds clear-text secrets).
var ErrSeedLeft = errors.New("Seed still on hypervisor storage: clear it first")

// ErrRemoved is returned for operations that need live VMs (wiring retry,
// console, target lookup) on a deployment whose VMs were removed.
var ErrRemoved = errors.New("deploy: deployment was removed")

// ErrHasClient is returned by AttachHV and AttachSpec when the deployment still
// has its live hypervisor client (it was not reloaded after a restart).
var ErrHasClient = errors.New("deploy: the deployment already has a hypervisor connection")

// PreflightPorts are probed on every static node IP before any VM is created
// (VBR REST, web UI, SSH, Veeam installer service).
var PreflightPorts = []int{9419, 443, 22, 6160}

// State is the coarse lifecycle of a deployment.
type State string

const (
	StatePending  State = "pending"
	StateRunning  State = "running"
	StateDone     State = "done"
	StateFailed   State = "failed"
	StateCanceled State = "canceled"
	StateRemoved  State = "removed" // VMs destroyed; record kept so it can be retried
)

const maxBufferedLines = 5000

// NodeDeploy is one VM to create from a prebuilt ISO — or, in remote-kickstart
// mode, from an original Veeam ISO plus a kickstart URL injected into GRUB.
type NodeDeploy struct {
	Name        string // VM name (the appliance hostname baked into the ISO/cfg)
	Role        string // display label (VSA / VIA-Proxy / VIA-HR)
	CPUs        int    // per-node vCPU count; 0 = use Spec.VM.CPUs
	MemoryMiB   int    // per-node RAM in MiB; 0 = use Spec.VM.MemoryMiB
	SingleDisk  bool   // VIA only: adds inst.vsingledisk to the generated GRUB boot line
	ISOPath     string // absolute path to the already-built customised ISO ("" in kickstart mode)
	Disks       []int  // disk sizes in GiB (role/config-derived)
	IP          string // static IP baked into the ISO; "" = DHCP (wiring resolves it via GetVMIP)
	Gateway     string // static default gateway (set only when IP is static; "" for DHCP)
	Netmask     string // static subnet mask, dotted-decimal (set only when IP is static)
	PairingCode string // appliance pairing/handshake code (default "000000")
	// DHCP marks a node whose IP comes from DHCP (IP is then only known after
	// GetVMIP). In memory only: Spec is never persisted.
	DHCP bool

	// Remote kickstart (both set => kickstart mode for this node):
	KSUrl       string // kickstart URL (…/media/output/<job>/<file>.cfg/content)
	BaseISOPath string // local path of the ORIGINAL Veeam ISO (uploaded only if absent from the library)
	BootCommand string // optional override of the GRUB boot command (one line per row); "" = role default

	// Cloud-init seed (Seed set => seed mode for this node). The installer is the
	// ORIGINAL Veeam ISO (BaseISOPath, as in kickstart mode) and SeedPath is the
	// configuration disk built beforehand (output/<job>/<Hostname>_seed.iso).
	Seed     bool
	SeedPath string // absolute path of the seed ISO in the output folder
	// MAC is written to the VM's first network card (static seed with a
	// generated or typed MAC). Empty for an interface-name or DHCP seed.
	MAC string
	// IfName is the adapter name written in the seed (interface-name seed). It
	// is only used in messages; the VM's MAC is then picked by the hypervisor.
	IfName string
	// OutputID is the id of the output folder the seed comes from. A static seed
	// fixes the appliance identity, so one output may be live in one deployment
	// only (design D16).
	OutputID string

	// Ref is populated by the orchestrator after VM creation. Used by the
	// DHCP IP-resolution step to query the hypervisor guest agent.
	Ref hypervisor.VMRef
}

// kickstart reports whether this node deploys via remote kickstart.
func (n NodeDeploy) kickstart() bool { return n.KSUrl != "" }

// seed reports whether this node deploys from a cloud-init configuration disk.
func (n NodeDeploy) seed() bool { return n.Seed }

// SeedState values of NodeStatus.SeedState.
const (
	SeedPending      = "pending"       // from before the upload until the seed is deleted
	SeedDeleted      = "deleted"       // gone from the hypervisor storage
	SeedDeleteFailed = "delete-failed" // the app could not delete it: the user must
)

// ErrSettle is returned by a Spec.Ready hook for a node it cannot probe (VIA
// nodes, or a VSA whose admin password is temporary): the orchestrator then
// applies the fixed settle delay after "installed".
var ErrSettle = errors.New("deploy: no readiness probe for this node, settle instead")

// SeedInUseError is returned by Start and Retry while another deployment of the
// same seed output is not removed (design D16).
type SeedInUseError struct{ DeploymentID string }

func (e *SeedInUseError) Error() string {
	return fmt.Sprintf("Remove deployment %s first", short8(e.DeploymentID))
}

func short8(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// ReadyFunc reports whether the seed node n, reachable at ip, has applied its
// configuration. It is built by the server (it holds the Veeam client and the
// admin password), so this package stays free of the Veeam REST client. It may
// return ErrSettle.
type ReadyFunc func(ctx context.Context, n NodeDeploy, ip string, log func(string)) error

// Wirer registers the booted appliances into the VSA after deployment (the
// Veeam-REST "wiring" step). Implemented by internal/wiring; nil = skip wiring.
type Wirer interface {
	Wire(ctx context.Context, nodes []NodeDeploy, log func(string)) error
}

// StepVMKept marks a node of a removed deployment whose VM is still on the
// hypervisor (no connection after a restart, or Destroy failed). Its VMID is
// kept so the user can delete the VM by hand.
const StepVMKept = "vm-kept"

// NodeStatus is the per-node progress within a deployment.
type NodeStatus struct {
	Hostname string `json:"hostname"`
	Role     string `json:"role"`
	Step     string `json:"step"` // uploading | creating-vm | attaching | booting | ready | failed
	// StepSince is when Step last changed (zero for records written before it
	// existed). The page shows "installing · 12 min" from it.
	StepSince time.Time `json:"step_since,omitempty"`
	VMID      string    `json:"vm_id"`    // populated once the VM is created
	Progress  int       `json:"progress"` // 0–100: ISO upload percent (only meaningful during "uploading")
	IP        string    `json:"ip,omitempty"`
	Error     string    `json:"error,omitempty"`

	// Seed deploy. None of these is secret. SeedRef is the seed's reference on
	// the hypervisor storage (the bare file name until the upload returns).
	OutputID  string `json:"output_id,omitempty"` // seed output the node comes from (D16)
	SeedRef   string `json:"seed_ref,omitempty"`
	SeedState string `json:"seed_state,omitempty"` // pending | deleted | delete-failed

	// HostSetup holds the results of the Finish step (HMC host settings),
	// keyed by setting name. Assigned as a whole map, never mutated in place,
	// so View copies stay race-free.
	HostSetup map[string]HostResult `json:"host_setup,omitempty"`
}

// HostResult is the outcome of one host setting on one node.
type HostResult struct {
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// HostSetup is the optional Finish step: it applies host settings over the
// appliances' Host Management API after seed readiness and before wiring.
// It never fails the deployment: results are stored per node (by index).
type HostSetup interface {
	Run(ctx context.Context, deployID string, nodes []NodeDeploy, log func(string)) map[int][]HostResult
}

// seedLeft reports whether the seed may still be on the hypervisor storage.
func (ns NodeStatus) seedLeft() bool {
	return ns.SeedState == SeedPending || ns.SeedState == SeedDeleteFailed
}

// progressPrefix marks a log line as a structured upload-progress event rather
// than human-readable text. The SSE handler routes these to a "progress" event
// (and the client renders a bar) instead of printing them to the log. Riding
// the existing log channel avoids a second fan-out path.
const progressPrefix = "\x00progress\x00"

// ProgressLine formats a progress event for a node index and percent.
func ProgressLine(node, pct int) string {
	return fmt.Sprintf("%s%d %d", progressPrefix, node, pct)
}

// nodeStatusPrefix marks a log line as a structured per-node status change
// (step / VM id / error) rather than human-readable text. The SSE handler
// routes these to a "node" event so the detail page updates the step badge and
// VM id live, without a full page reload. Like progress events, these ride the
// log channel but are emitted ephemerally (never buffered).
const nodeStatusPrefix = "\x00node\x00"

// NodeStatusLine encodes a node's current status as a structured event line.
func NodeStatusLine(idx int, ns NodeStatus) string {
	var since string
	if !ns.StepSince.IsZero() {
		since = ns.StepSince.Format(time.RFC3339)
	}
	b, _ := json.Marshal(struct {
		Idx       int    `json:"i"`
		Step      string `json:"step"`
		VMID      string `json:"vm_id"`
		IP        string `json:"ip,omitempty"`
		Error     string `json:"error,omitempty"`
		StepSince string `json:"step_since,omitempty"`
	}{idx, ns.Step, ns.VMID, ns.IP, ns.Error, since})
	return nodeStatusPrefix + string(b)
}

// stagePrefix marks a wiring log line as a stage change (proxies, licence,
// HA...). Like the node and progress markers it rides the log channel, is never
// buffered and is not printed: the page shows it as the wiring sub-steps.
const stagePrefix = "\x00stage\x00"

// StageLine encodes a wiring stage change.
func StageLine(name string) string { return stagePrefix + name }

// ParseStageLine reports whether line is a stage marker and, if so, its name.
func ParseStageLine(line string) (name string, ok bool) {
	if !strings.HasPrefix(line, stagePrefix) {
		return "", false
	}
	return line[len(stagePrefix):], true
}

// ParseNodeStatusLine reports whether line is a node-status event and, if so,
// returns its JSON payload (forwarded verbatim as the SSE event data).
func ParseNodeStatusLine(line string) (payload string, ok bool) {
	if !strings.HasPrefix(line, nodeStatusPrefix) {
		return "", false
	}
	return line[len(nodeStatusPrefix):], true
}

// ParseProgressLine reports whether line is a progress event and, if so, the
// node index and percent it carries.
func ParseProgressLine(line string) (node, pct int, ok bool) {
	if !strings.HasPrefix(line, progressPrefix) {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(line[len(progressPrefix):], "%d %d", &node, &pct); err != nil {
		return 0, 0, false
	}
	return node, pct, true
}

// FormSnapshot captures the non-secret deploy-form inputs so a finished
// deployment can be copied back into the form ("Copy to deploy"). Passwords and
// token secrets are deliberately NOT captured.
type FormSnapshot struct {
	Kind        string            `json:"kind"`
	Provider    string            `json:"provider"`
	RemoteKS    bool              `json:"remote_ks"`
	Wire        bool              `json:"wire"`
	PowerOn     bool              `json:"power_on"`
	NodeOutputs []string          `json:"node_outputs"`         // per slot: chosen output job id
	NodeBoots   []string          `json:"node_boots,omitempty"` // per slot: edited GRUB bootcmd ("" if default)
	Text        map[string]string `json:"text"`                 // text/number/select inputs by form name
	Checks      map[string]bool   `json:"checks"`               // checkbox inputs by form name (e.g. *_insecure, hv_https)
}

// Spec is everything needed to run one deployment.
type Spec struct {
	Label   string       // topology label, for display (e.g. "vsa+proxy")
	Nodes   []NodeDeploy // ordered nodes (VSA first)
	HV      hypervisor.Hypervisor
	VM      hypervisor.VMSpec // base sizing (CPUs/MemoryMiB/Bridge/VLAN); Name+Disks set per node
	PowerOn bool              // power VMs on after attaching the ISO (default: false)
	Wirer   Wirer             // optional: wire the topology into the VSA after boot (nil = skip)

	// WireTimeout bounds the whole wiring step (waiting for the appliances to
	// install/boot + the REST registrations). 0 = DefaultWireTimeout.
	WireTimeout time.Duration

	// BootWait is how long to wait after power-on before typing the GRUB boot
	// command (kickstart mode). 0 = DefaultBootWait.
	BootWait time.Duration

	// Form is the form snapshot captured at submission time; stored on the
	// Deployment so a finished run can be copied back into the deploy form.
	Form FormSnapshot

	// RetriedFrom is the source deployment id when this spec is a retry.
	RetriedFrom string

	// SkipIPCheck disables the static-IP "in use" pre-flight (intentional
	// IP reuse). The pre-flight never runs on retries.
	SkipIPCheck bool

	// Ready is the "configured" probe of seed nodes, built by the server. It runs
	// whether or not wiring is on. nil (or ErrSettle) = "installed" plus the
	// fixed settle delay.
	Ready ReadyFunc

	// Installed, when set, replaces the TCP probe that says a seed node is installed.
	// Used when this server cannot reach the network of the node, but the backup
	// server the node is added to can.
	Installed func(ctx context.Context, ip string) bool

	// HostSetup is the optional Finish step (nil = skip). It runs on powered-on
	// deployments after seed readiness and IP resolution, before wiring.
	HostSetup HostSetup
}

// DefaultWireTimeout caps the wiring step so it never waits forever.
const DefaultWireTimeout = 45 * time.Minute

// DefaultBootWait gives GRUB time to appear before keystrokes are sent.
const DefaultBootWait = 8 * time.Second

// Deployment is the tracked state of one running/finished deployment.
type Deployment struct {
	ID         string       `json:"id"`
	Kind       string       `json:"kind"`
	State      State        `json:"state"`
	Nodes      []NodeStatus `json:"nodes"`
	CreatedAt  time.Time    `json:"created_at"`
	FinishedAt time.Time    `json:"finished_at,omitempty"`
	Error      string       `json:"error,omitempty"`

	mu          sync.Mutex
	log         *logbus.Bus[string] // replayable log + live fan-out (emit: live only)
	done        chan struct{}
	hv          hypervisor.Hypervisor // retained so Remove can destroy the created VMs
	spec        Spec                  // retained so a removed deployment can be retried
	form        FormSnapshot          // non-secret form snapshot for "Copy to deploy"
	retriedFrom string                // source deployment id when this is a retry
	cancel      context.CancelFunc    // cancels the run goroutine (set once running)
	canceled    bool                  // true when a STOP was requested (vs. a real failure)
	lastLineAt  time.Time             // memory only: time of the last log line
	wireStages  []string              // memory only: wiring stages reached, in order
	hadWirer    bool                  // reloaded after a restart: the run had wiring configured
}

// View is a race-free snapshot of a Deployment's public fields.
type View struct {
	ID          string       `json:"id"`
	Kind        string       `json:"kind"`
	State       State        `json:"state"`
	Nodes       []NodeStatus `json:"nodes"`
	CreatedAt   time.Time    `json:"created_at"`
	FinishedAt  time.Time    `json:"finished_at,omitempty"`
	Error       string       `json:"error,omitempty"`
	HasWirer    bool         `json:"has_wirer"`              // true when the deployment had wiring configured
	Form        FormSnapshot `json:"form"`                   // non-secret form snapshot for "Copy to deploy"
	RetriedFrom string       `json:"retried_from,omitempty"` // source deployment id when this is a retry

	// Seed is true for a configuration-disk deployment; HasHV is false for a
	// deployment reloaded after a restart (its hypervisor client is gone). Both
	// are computed, not persisted.
	Seed  bool `json:"-"`
	HasHV bool `json:"-"`

	// LastLineAt and WireStages live in memory only (zero / empty after a
	// restart): the time of the last log line and the wiring stages reached.
	LastLineAt time.Time `json:"-"`
	WireStages []string  `json:"-"`
}

// View returns a snapshot safe to hand to HTTP handlers / templates.
func (d *Deployment) View() View {
	d.mu.Lock()
	defer d.mu.Unlock()
	nodes := make([]NodeStatus, len(d.Nodes))
	copy(nodes, d.Nodes)
	return View{
		ID:          d.ID,
		Kind:        d.Kind,
		State:       d.State,
		Nodes:       nodes,
		CreatedAt:   d.CreatedAt,
		FinishedAt:  d.FinishedAt,
		Error:       d.Error,
		HasWirer:    d.spec.Wirer != nil || d.hadWirer,
		Form:        d.form,
		RetriedFrom: d.retriedFrom,
		Seed:        hasSeedStatus(nodes),
		HasHV:       d.hv != nil,
		LastLineAt:  d.lastLineAt,
		WireStages:  append([]string(nil), d.wireStages...),
	}
}

// SeedLeft returns the nodes whose configuration disk may still be on the
// hypervisor storage (pending or delete-failed). The deployment page shows them
// in a banner once the run is over.
func (v View) SeedLeft() []NodeStatus {
	var out []NodeStatus
	for _, n := range v.Nodes {
		if n.seedLeft() {
			out = append(out, n)
		}
	}
	return out
}

// hasSeedStatus reports whether any node of a deployment came from a seed output.
func hasSeedStatus(nodes []NodeStatus) bool {
	for _, n := range nodes {
		if n.OutputID != "" {
			return true
		}
	}
	return false
}

// anySeedLeft reports whether a seed of the deployment may still be on the
// hypervisor storage. MUST be called with d.mu held.
func (d *Deployment) anySeedLeft() bool {
	for _, n := range d.Nodes {
		if n.seedLeft() {
			return true
		}
	}
	return false
}

// Done is closed when the deployment finishes (done/failed/canceled).
func (d *Deployment) Done() <-chan struct{} { return d.done }

// AppendLine records a log line and fans it out to live subscribers.
// The timestamp is prepended here — at the single choke point shared by both
// the buffered history (replayed on page reload) and the live SSE stream —
// so every viewer always sees the same wall-clock prefix regardless of when
// they (re)connect. Structured sentinel events (progress, node-status) travel
// through emit, never through AppendLine, so they are never timestamped.
// Sends happen under the bus lock (non-blocking), so a send can never race
// a subscriber's channel being closed.
func (d *Deployment) AppendLine(line string) {
	now := time.Now()
	d.mu.Lock()
	d.lastLineAt = now
	d.mu.Unlock()
	// Append, not Publish: lines written after the run ended (Remove, seed
	// clean-up) must still reach the stored log.
	d.log.Append(now.Format("15:04:05") + " " + line)
}

// wireLog is the log function given to the Wirer: stage markers update the
// wiring sub-steps and are emitted live only; other lines are logged.
func (d *Deployment) wireLog(line string) {
	if name, ok := ParseStageLine(line); ok {
		d.mu.Lock()
		d.wireStages = append(d.wireStages, name)
		d.mu.Unlock()
		d.emit(line)
		return
	}
	d.AppendLine(line)
}

// emit fans a line out to live subscribers WITHOUT buffering it. Used for
// ephemeral progress events: they drive the live upload bar but must not enter
// the replayable log (otherwise the static render on page reload dumps the raw
// sentinel lines into the log view).
func (d *Deployment) emit(line string) { d.log.Emit(line) }

// Snapshot returns a copy of the buffered log lines.
func (d *Deployment) Snapshot() []string { return d.log.Snapshot() }

// Subscribe registers a live line channel and returns the buffered history plus
// a cancel func. The channel is closed when the deployment finishes; after
// that, Subscribe returns the history and an already-closed channel.
func (d *Deployment) Subscribe(buf int) (history []string, ch <-chan string, cancel func()) {
	return d.log.Subscribe(buf)
}

func (d *Deployment) closeSubs() { d.log.Close() }

func (d *Deployment) setState(s State) {
	d.mu.Lock()
	d.State = s
	d.mu.Unlock()
}

// isCanceled reports whether a STOP was requested for this deployment.
func (d *Deployment) isCanceled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.canceled
}

func (d *Deployment) setNode(i int, mutate func(*NodeStatus)) {
	d.mu.Lock()
	before := d.Nodes[i].Step
	mutate(&d.Nodes[i])
	if d.Nodes[i].Step != before {
		d.Nodes[i].StepSince = time.Now()
	}
	ns := d.Nodes[i]
	d.mu.Unlock()
	// Stream the new status so the detail page updates the step badge / VM id
	// live (ephemeral: the authoritative state is re-rendered on reload).
	d.emit(NodeStatusLine(i, ns))
}

// uploadProgress returns a hypervisor.ProgressFunc that records the node's
// upload percent (for the live bar) and emits a human log line every 25%. The
// percent rides the log channel as a structured progress event (see
// ProgressLine); it is throttled upstream by the hypervisor's progressReader.
func (d *Deployment) uploadProgress(i int, host string) hypervisor.ProgressFunc {
	lastPct, lastMilestone := -1, -1
	return func(done, total int64) {
		pct := 0
		if total > 0 {
			pct = int(done * 100 / total)
		}
		if pct == lastPct {
			return
		}
		lastPct = pct
		d.setNode(i, func(ns *NodeStatus) { ns.Progress = pct })
		d.emit(ProgressLine(i, pct)) // ephemeral: live bar only, never buffered
		if m := pct / 25; m > lastMilestone {
			lastMilestone = m
			d.AppendLine(fmt.Sprintf("[%s] uploading… %d%% (%s / %s)", host, pct, humanGiB(done), humanGiB(total)))
		}
	}
}

// humanGiB renders a byte count as a compact GiB string (e.g. "6.4 GB").
func humanGiB(b int64) string {
	return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
}

// Manager owns the in-memory deployment registry.
type Manager struct {
	// dial opens the TCP probes of the static-IP pre-flight (tests stub it).
	dial func(ctx context.Context, network, addr string) (net.Conn, error)

	mu            sync.RWMutex
	deployments   map[string]*Deployment
	wg            sync.WaitGroup
	stopCh        chan struct{}
	store         *Store // nil when persistence is disabled
	keepCompleted int    // 0 = unlimited; set via SetKeepCompleted

	persistMu sync.Mutex // serialises store writes (seed nodes persist mid-run, concurrently)
	workDir   string     // base of the per-deployment seed copies (SetWorkDir)

	// Seed-deploy timings. Tests shorten them to milliseconds.
	seedPoll       time.Duration // GetVMIP / port probe cadence while waiting for a seed node
	mismatchWindow time.Duration // the same other address reported this long = ip-mismatch
	cleanupTimeout time.Duration // own context of the seed clean-up
	seedSettle     time.Duration // settle delay when a node has no readiness probe
}

// Default seed-deploy timings.
const (
	defaultSeedPoll       = 15 * time.Second
	defaultMismatchWindow = 3 * time.Minute
	defaultCleanupTimeout = 2 * time.Minute
	// DefaultSeedSettle is the wait after "installed" for a node that has no
	// readiness probe (VIA, or a VSA with a temporary admin password). LAB-
	// DEPENDENT (open question 1): it is also the fallback if a REST login does
	// not prove the configuration was applied.
	DefaultSeedSettle = 5 * time.Minute
	// removeSeedWait is how long Remove waits for a seed deployment's run to
	// unwind (and run its clean-up) before it destroys the VMs.
	removeSeedWait = 3 * time.Minute
)

// NewManager returns a deployment manager. store may be nil (disables persistence).
func NewManager(store *Store) *Manager {
	m := &Manager{
		dial:        (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
		deployments: make(map[string]*Deployment),
		stopCh:      make(chan struct{}),
		store:       store,

		seedPoll:       defaultSeedPoll,
		mismatchWindow: defaultMismatchWindow,
		cleanupTimeout: defaultCleanupTimeout,
		seedSettle:     DefaultSeedSettle,
	}
	if m.store != nil {
		m.loadFromStore()
	}
	return m
}

// SetWorkDir sets the directory under which seed deployments keep their
// temporary copy of the seed ISO (<dir>/deploy-<id>/). Empty = the OS temp dir.
func (m *Manager) SetWorkDir(dir string) { m.workDir = dir }

func (m *Manager) deployWorkDir(id string) string {
	base := m.workDir
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "deploy-"+id)
}

// SetKeepCompleted sets the cap on finished deployments kept in the registry
// and immediately prunes any excess. n <= 0 is silently ignored.
func (m *Manager) SetKeepCompleted(n int) {
	if n <= 0 {
		return
	}
	m.mu.Lock()
	m.keepCompleted = n
	m.pruneCompleted()
	m.mu.Unlock()
}

// pruneCompleted drops the oldest finished deployments above keepCompleted.
// Finished states are: done, failed, canceled, removed.
// MUST be called with m.mu held (write lock).
// keepCompleted == 0 means unlimited — no-op.
func (m *Manager) pruneCompleted() {
	if m.keepCompleted <= 0 {
		return
	}
	type finishedEntry struct {
		d         *Deployment
		createdAt time.Time
	}
	finished := make([]finishedEntry, 0)
	for _, d := range m.deployments {
		d.mu.Lock()
		st := d.State
		ca := d.CreatedAt
		seedLeft := d.anySeedLeft()
		d.mu.Unlock()
		if seedLeft {
			continue // its seed may still be on the hypervisor: keep the record and its banner
		}
		switch st {
		case StateDone, StateFailed, StateCanceled, StateRemoved:
			finished = append(finished, finishedEntry{d: d, createdAt: ca})
		}
	}
	if len(finished) <= m.keepCompleted {
		return
	}
	sort.Slice(finished, func(i, j int) bool {
		return finished[i].createdAt.Before(finished[j].createdAt)
	})
	drop := len(finished) - m.keepCompleted
	for i := 0; i < drop; i++ {
		pruned := finished[i].d
		delete(m.deployments, pruned.ID)
		if m.store != nil {
			if err := m.store.Delete(pruned.ID); err != nil {
				log.Printf("deploy store: prune delete %s: %v", pruned.ID, err)
			}
		}
	}
}

// loadFromStore hydrates the in-memory deployment registry from persisted records.
// Running or pending states from a previous crash are normalised to failed.
func (m *Manager) loadFromStore() {
	records, err := m.store.LoadAll()
	if err != nil {
		log.Printf("deploy store: load failed: %v", err)
		return
	}
	for _, p := range records {
		st := p.View.State
		if st == StatePending || st == StateRunning {
			// Worker is gone — mark as failed and re-persist the normalised record.
			p.View.State = StateFailed
			if p.View.FinishedAt.IsZero() {
				p.View.FinishedAt = time.Now()
			}
			p.View.Error = "interrupted by a restart"
			p.Lines = append(p.Lines, time.Now().Format("15:04:05")+" interrupted by a restart")
			if serr := m.store.Save(p); serr != nil {
				log.Printf("deploy store: normalise %s: %v", p.View.ID, serr)
			}
		}
		// Reconstruct an inert Deployment: done channel pre-closed, hv nil, spec zero.
		done := make(chan struct{})
		close(done)
		bus := logbus.New(maxBufferedLines, p.Lines)
		bus.Close()
		d := &Deployment{
			ID:          p.View.ID,
			Kind:        p.View.Kind,
			State:       p.View.State,
			Nodes:       p.View.Nodes,
			CreatedAt:   p.View.CreatedAt,
			FinishedAt:  p.View.FinishedAt,
			Error:       p.View.Error,
			done:        done,
			form:        p.View.Form,
			retriedFrom: p.View.RetriedFrom,
			log:         bus,
			hadWirer:    p.View.HasWirer,
		}
		m.deployments[d.ID] = d
	}
	log.Printf("deploy store: loaded %d deployment(s)", len(records))
	// Prune excess finished entries from the store on startup (applies the cap
	// immediately when a lower MaxHistory is set after a crash/restart).
	m.mu.Lock()
	m.pruneCompleted()
	m.mu.Unlock()
}

// AppendAudit appends one line to a deployment's log and persists the record
// at once. Used for actions taken on a finished deployment (host management
// cards), whose log is otherwise only saved at fixed points of a run.
func (m *Manager) AppendAudit(id, line string) error {
	d, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("deployment %s not found", id)
	}
	d.AppendLine(line)
	m.persist(d)
	return nil
}

// persist saves the current snapshot of d to the store, logging on error.
// It is a no-op when the store is nil.
func (m *Manager) persist(d *Deployment) {
	if m.store == nil {
		return
	}
	m.persistMu.Lock()
	defer m.persistMu.Unlock()
	rec := PersistedDeployment{
		View:  d.View(),
		Lines: d.Snapshot(),
	}
	if err := m.store.Save(rec); err != nil {
		log.Printf("deploy store: save %s: %v", d.ID, err)
	}
}

// Start validates the spec and launches the deployment asynchronously.
func (m *Manager) Start(spec Spec) (*Deployment, error) {
	if len(spec.Nodes) == 0 {
		return nil, fmt.Errorf("deploy: no nodes to deploy")
	}
	if spec.HV == nil {
		return nil, fmt.Errorf("deploy: hypervisor is required")
	}
	seedOutputs := map[string]bool{}
	for i, n := range spec.Nodes {
		switch {
		case n.seed():
			if n.kickstart() {
				return nil, fmt.Errorf("deploy: node %d (%s) is both seed and kickstart", i, n.Name)
			}
			if n.BaseISOPath == "" || n.SeedPath == "" {
				return nil, fmt.Errorf("deploy: node %d (%s) is a seed node but has no base ISO or seed file", i, n.Name)
			}
			if n.OutputID == "" {
				return nil, fmt.Errorf("deploy: node %d (%s) is a seed node but has no output id", i, n.Name)
			}
			if seedOutputs[n.OutputID] {
				return nil, fmt.Errorf("deploy: node %d (%s): one configuration disk cannot be used by two nodes", i, n.Name)
			}
			seedOutputs[n.OutputID] = true
			// Safety net: the form already hides seed outputs for providers
			// without SupportsSeed.
			if _, ok := spec.HV.(hypervisor.SeedCapable); !ok {
				return nil, fmt.Errorf("deploy: node %d (%s): this hypervisor cannot deploy configuration disks", i, n.Name)
			}
		case n.kickstart():
			if n.BaseISOPath == "" {
				return nil, fmt.Errorf("deploy: node %d (%s) is kickstart but has no base ISO", i, n.Name)
			}
		case n.ISOPath == "":
			return nil, fmt.Errorf("deploy: node %d (%s) has no ISO selected", i, n.Name)
		}
	}
	if len(seedOutputs) > 0 && len(seedOutputs) != len(spec.Nodes) {
		return nil, fmt.Errorf("deploy: a deployment uses either configuration disks or customised ISOs, not both")
	}

	// d.spec and the run goroutine get separate copies of the node list: the
	// run writes Ref/IP into its own copy and mirrors them into d.spec under
	// d.mu, so a concurrent Retry/RetryWire never shares a backing array.
	stored := spec
	stored.Nodes = cloneNodes(spec.Nodes)
	spec.Nodes = cloneNodes(spec.Nodes)
	d := &Deployment{
		ID:          uuid.NewString(),
		Kind:        spec.Label,
		State:       StatePending,
		CreatedAt:   time.Now(),
		log:         logbus.New[string](maxBufferedLines, nil),
		done:        make(chan struct{}),
		hv:          spec.HV,
		spec:        stored,
		form:        spec.Form,
		retriedFrom: spec.RetriedFrom,
	}
	d.Nodes = make([]NodeStatus, len(spec.Nodes))
	for i, n := range spec.Nodes {
		// Seed IP from the node's static address when known (DHCP nodes have ""
		// and get filled by GetVMIP later). Without this, a static-IP node shows
		// no IP in the UI / console / standalone-target picker.
		d.Nodes[i] = NodeStatus{Hostname: n.Name, Role: n.Role, Step: "queued", IP: n.IP}
		if n.seed() {
			d.Nodes[i].OutputID = n.OutputID
		}
	}

	// D16 is advisory for a new launch: the same seed build may run in several
	// deployments (a DHCP build has no fixed address; a static one is caught by
	// the IP-in-use check). The form warns through SeedOutputUsers. Only Retry
	// still refuses while the run's own VMs exist.
	m.mu.Lock()
	m.deployments[d.ID] = d
	m.mu.Unlock()

	m.persist(d) // initial pending record

	m.wg.Add(1)
	go m.run(d, spec)
	return d, nil
}

// SeedOutputUsers maps each seed output still live somewhere (a deployment
// running, or one whose VM or seed still exists on its hypervisor) to the id of
// one such deployment. The deploy form shows it as a warning.
func (m *Manager) SeedOutputUsers() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]string{}
	for id, d := range m.deployments {
		d.mu.Lock()
		for _, n := range d.Nodes {
			if n.OutputID != "" && out[n.OutputID] == "" && m.holdsLocked(d, n) {
				out[n.OutputID] = id
			}
		}
		d.mu.Unlock()
	}
	return out
}

// holdsLocked reports whether node n of d still uses its seed output. d.mu held.
func (m *Manager) holdsLocked(d *Deployment, n NodeStatus) bool {
	if d.State == StateRemoved {
		return false
	}
	finished := d.State == StateDone || d.State == StateFailed || d.State == StateCanceled
	return !finished || n.VMID != "" || n.seedLeft()
}

// run executes the deployment sequence node by node.
func (m *Manager) run(d *Deployment, spec Spec) {
	defer m.wg.Done()
	defer func() {
		// Seed clean-up first, on every path that ends the run (failure, STOP,
		// success): detach the CDs and delete the seed from the hypervisor
		// storage while it is still pending. It uses its own context because STOP
		// and Shutdown cancel the run's context.
		m.cleanupSeeds(d, spec.HV)
		m.removeSeedCopies(d)
		d.mu.Lock()
		d.FinishedAt = time.Now()
		d.mu.Unlock()
		m.persist(d) // final state + complete log
		// Prune excess finished entries now that one more has finished.
		// m.mu is NOT held here — pruneCompleted acquires it internally.
		m.mu.Lock()
		m.pruneCompleted()
		m.mu.Unlock()
		d.closeSubs()
		close(d.done)
	}()

	d.setState(StateRunning)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.mu.Lock()
	d.cancel = cancel
	d.mu.Unlock()
	go func() {
		select {
		case <-m.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	// Static-IP pre-flight: refuse to create VMs on addresses that already
	// answer (or actively refuse) on the appliance ports. Skipped on retries
	// (the previous VMs may still hold their IPs) and when the admin opted out.
	if spec.RetriedFrom == "" && !spec.SkipIPCheck {
		if inUse := preflightIPs(ctx, m.dial, spec.Nodes); len(inUse) > 0 {
			msg := "IP in use: " + strings.Join(inUse, ", ")
			d.AppendLine("PRE-FLIGHT FAILED: " + msg + " (tick \"Skip IP-in-use check\" to deploy anyway)")
			d.mu.Lock()
			d.Error = msg
			d.mu.Unlock()
			d.setState(StateFailed)
			return
		}
	}

	for i, node := range spec.Nodes {
		ref, err := m.deployNode(ctx, d, i, node, spec)
		if err != nil {
			if d.isCanceled() {
				d.setNode(i, func(ns *NodeStatus) { ns.Step = "canceled" })
				d.AppendLine("Deployment stopped by user.")
				d.setState(StateCanceled)
				return
			}
			d.setNode(i, func(ns *NodeStatus) { ns.Step = "failed"; ns.Error = err.Error() })
			d.AppendLine(fmt.Sprintf("[%s] FAILED: %v", node.Name, err))
			d.mu.Lock()
			d.Error = fmt.Sprintf("node %s: %v", node.Name, err)
			d.mu.Unlock()
			d.setState(StateFailed)
			return
		}
		spec.Nodes[i].Ref = ref
		// Persist VMRef in d.spec so a wire-only retry can query GetVMIP.
		d.mu.Lock()
		d.spec.Nodes[i].Ref = ref
		d.mu.Unlock()
	}
	d.AppendLine("All nodes deployed.")

	// Seed nodes: wait (in parallel, under one WireTimeout) until every node is
	// installed and configured, then detach the CDs and delete the seed. This runs
	// whether or not wiring is on. A failure leaves the rest to the deferred
	// clean-up above.
	if hasSeedNodes(spec.Nodes) {
		if !m.runSeedReadiness(ctx, d, &spec) {
			return
		}
	}

	// DHCP IP resolution: if wiring is requested and any node has no static IP,
	// poll the hypervisor guest agent until all IPs are known. Bounded by
	// WireTimeout so it can never wait forever.
	if spec.Wirer != nil && spec.PowerOn {
		for i := range spec.Nodes {
			if spec.Nodes[i].IP == "" && spec.Nodes[i].Ref.ID != "" {
				d.AppendLine(fmt.Sprintf("[%s] DHCP — polling hypervisor for IP…", spec.Nodes[i].Name))
			}
		}
		ipTimeout := spec.WireTimeout
		if ipTimeout <= 0 {
			ipTimeout = DefaultWireTimeout
		}
		ipCtx, ipCancel := context.WithTimeout(ctx, ipTimeout)
		err := m.resolveNodeIPs(ipCtx, d, spec)
		ipCancel()
		if err != nil {
			if d.isCanceled() {
				d.AppendLine("Deployment stopped by user.")
				d.setState(StateCanceled)
				return
			}
			d.AppendLine(fmt.Sprintf("IP RESOLUTION FAILED: %v", err))
			d.mu.Lock()
			d.Error = "ip resolution: " + err.Error()
			d.mu.Unlock()
			d.setState(StateFailed)
			return
		}
		// Persist resolved IPs in d.spec so a wire-only retry uses fresh values.
		d.mu.Lock()
		for i, n := range spec.Nodes {
			if n.IP != "" {
				d.spec.Nodes[i].IP = n.IP
			}
		}
		d.mu.Unlock()
	}

	// Finish: host settings over the HMC API. Non-fatal by design: failures are
	// stored on the nodes and shown as warnings; only a Stop ends the run here.
	if spec.HostSetup != nil && spec.PowerOn {
		d.AppendLine("Applying host settings (Host Management API)…")
		results := spec.HostSetup.Run(ctx, d.ID, spec.Nodes, d.AppendLine)
		for i, rs := range results {
			if i < 0 || i >= len(spec.Nodes) || len(rs) == 0 {
				continue
			}
			m := make(map[string]HostResult, len(rs))
			for _, r := range rs {
				m[r.Action] = r
			}
			d.setNode(i, func(ns *NodeStatus) { ns.HostSetup = m })
		}
		m.persist(d)
		if d.isCanceled() {
			d.AppendLine("Deployment stopped by user.")
			d.setState(StateCanceled)
			return
		}
	}

	// Optional wiring step: register the booted appliances into the VSA. Only
	// meaningful once the VMs are actually powered on. Bounded by WireTimeout
	// so it can never wait forever.
	if spec.Wirer != nil && spec.PowerOn {
		wireTimeout := spec.WireTimeout
		if wireTimeout <= 0 {
			wireTimeout = DefaultWireTimeout
		}
		wctx, wcancel := context.WithTimeout(ctx, wireTimeout)
		defer wcancel()
		d.AppendLine(fmt.Sprintf("Wiring topology into the VSA (Veeam REST, timeout %s)…", wireTimeout))
		if err := spec.Wirer.Wire(wctx, spec.Nodes, d.wireLog); err != nil {
			if d.isCanceled() {
				d.AppendLine("Deployment stopped by user.")
				d.setState(StateCanceled)
				return
			}
			d.AppendLine(fmt.Sprintf("WIRING FAILED: %v", err))
			d.mu.Lock()
			d.Error = "wiring: " + err.Error()
			d.mu.Unlock()
			d.setState(StateFailed)
			return
		}
		d.AppendLine("Topology wired.")
		// Wiring success means the appliances are registered and operational —
		// promote nodes left at "installing" (after kickstart) to "ready".
		for i := range spec.Nodes {
			d.setNode(i, func(ns *NodeStatus) {
				if ns.Step == "installing" {
					ns.Step = "ready"
				}
			})
		}
	}
	d.setState(StateDone)
}

// deployNode runs the per-node sequence: resolve/upload the ISO → create VM →
// attach ISO → set boot order → (optionally) power on → (kickstart mode) type
// the GRUB boot command pointing at the node's kickstart URL.
// It returns the VMRef of the created VM so the caller can store it for later
// DHCP IP resolution via GetVMIP.
func (m *Manager) deployNode(ctx context.Context, d *Deployment, i int, node NodeDeploy, spec Spec) (hypervisor.VMRef, error) {
	if node.seed() {
		return m.deploySeedNode(ctx, d, i, node, spec)
	}
	host := node.Name

	d.setNode(i, func(ns *NodeStatus) { ns.Step = "uploading"; ns.Progress = 0; ns.IP = node.IP })
	onProgress := d.uploadProgress(i, host)
	var isoRef string
	var err error
	var zero hypervisor.VMRef
	if node.kickstart() {
		// Original Veeam ISO: reuse the library copy when present, upload once
		// otherwise (shared by every node of the same role).
		name := filepath.Base(node.BaseISOPath)
		isoRef, err = spec.HV.FindISO(ctx, name)
		if err != nil {
			return zero, fmt.Errorf("find base ISO: %w", err)
		}
		if isoRef == "" {
			d.AppendLine(fmt.Sprintf("[%s] base ISO %s not in library — uploading…", host, name))
			isoRef, err = spec.HV.UploadISO(ctx, node.BaseISOPath, onProgress)
			if err != nil {
				return zero, baseISOUploadError(node.BaseISOPath, err)
			}
		} else {
			d.AppendLine(fmt.Sprintf("[%s] base ISO already in library: %s", host, isoRef))
		}
	} else {
		d.AppendLine(fmt.Sprintf("[%s] uploading ISO %s…", host, node.ISOPath))
		isoRef, err = spec.HV.UploadISO(ctx, node.ISOPath, onProgress)
		if err != nil {
			return zero, fmt.Errorf("upload ISO: %w", err)
		}
	}

	d.setNode(i, func(ns *NodeStatus) { ns.Step = "creating-vm" })
	d.AppendLine(fmt.Sprintf("[%s] creating VM (%d disk(s))…", host, len(node.Disks)))
	vmSpec := spec.VM
	vmSpec.Name = host
	vmSpec.Disks = node.Disks
	if node.CPUs > 0 {
		vmSpec.CPUs = node.CPUs
	}
	if node.MemoryMiB > 0 {
		vmSpec.MemoryMiB = node.MemoryMiB
	}
	vm, err := spec.HV.CreateVM(ctx, vmSpec)
	if err != nil {
		return zero, fmt.Errorf("create VM: %w", err)
	}
	d.setNode(i, func(ns *NodeStatus) { ns.VMID = vm.ID })

	d.setNode(i, func(ns *NodeStatus) { ns.Step = "attaching" })
	d.AppendLine(fmt.Sprintf("[%s] attaching ISO %s to VM %s…", host, isoRef, vm.ID))
	if err := spec.HV.AttachISO(ctx, vm, isoRef); err != nil {
		return zero, fmt.Errorf("attach ISO: %w", err)
	}
	// Disk first, CD second: on a blank disk the firmware falls through to the
	// CD installer automatically. After install the disk has an OS and boots
	// directly — no runtime boot-order change is needed after PowerOn.
	// DetachISO is intentionally NOT called — QEMU reads the ISO on demand
	// throughout the Anaconda installation; ejecting mid-install aborts it.
	if err := spec.HV.SetBootDiskThenCD(ctx, vm); err != nil {
		return zero, fmt.Errorf("set boot order: %w", err)
	}

	if spec.PowerOn || node.kickstart() {
		d.setNode(i, func(ns *NodeStatus) { ns.Step = "booting" })
		d.AppendLine(fmt.Sprintf("[%s] powering on VM %s…", host, vm.ID))
		if err := spec.HV.PowerOn(ctx, vm); err != nil {
			return zero, fmt.Errorf("power on: %w", err)
		}
	}

	if node.kickstart() {
		bootWait := spec.BootWait
		if bootWait <= 0 {
			bootWait = DefaultBootWait
		}
		d.setNode(i, func(ns *NodeStatus) { ns.Step = "kickstarting" })
		d.AppendLine(fmt.Sprintf("[%s] waiting %s for GRUB, then typing the boot command (inst.ks=%s)…", host, bootWait, node.KSUrl))
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(bootWait):
		}
		keys := BootCommandKeys(node.Role, node.KSUrl, ipKernelArg(node.DHCP, node.IP, node.Gateway, node.Netmask, node.Name), node.SingleDisk)
		if node.BootCommand != "" {
			keys = BootCommandKeysFromText(node.BootCommand) // user-edited override
		}
		if err := spec.HV.SendKeys(ctx, vm, keys); err != nil {
			return zero, fmt.Errorf("type boot command: %w", err)
		}
	}

	// Honest final state: a powered-on node is still INSTALLING (the unattended
	// install runs after boot); only a node left off is merely "created". We
	// never claim "ready" here — readiness is what the wiring step waits for.
	final, msg := "created", "created (powered off)"
	if spec.PowerOn || node.kickstart() {
		final, msg = "installing", "booted — OS installing"
	}
	d.setNode(i, func(ns *NodeStatus) { ns.Step = final })
	d.AppendLine(fmt.Sprintf("[%s] %s (VM %s).", host, msg, vm.ID))
	return vm, nil
}

// resolveNodeIPs resolves DHCP IPs for every node in spec whose IP is "".
// It polls spec.HV.GetVMIP in parallel (one goroutine per node) until all IPs
// are known or ctx is done. On success the IPs are written back into spec.Nodes.
func (m *Manager) resolveNodeIPs(ctx context.Context, d *Deployment, spec Spec) error {
	type result struct {
		idx int
		ip  string
	}
	// Collect nodes that need resolution.
	var pending []int
	for i, n := range spec.Nodes {
		if n.IP == "" && n.Ref.ID != "" {
			pending = append(pending, i)
		}
	}
	if len(pending) == 0 {
		return nil
	}

	resultCh := make(chan result, len(pending))
	errCh := make(chan error, 1)

	for _, idx := range pending {
		idx := idx
		node := spec.Nodes[idx]
		go func() {
			for {
				ip, err := spec.HV.GetVMIP(ctx, node.Ref)
				if err != nil {
					select {
					case errCh <- fmt.Errorf("node %s: GetVMIP: %w", node.Name, err):
					default:
					}
					return
				}
				if ip != "" {
					resultCh <- result{idx: idx, ip: ip}
					return
				}
				select {
				case <-ctx.Done():
					select {
					case errCh <- fmt.Errorf("node %s: waiting for IP: %w", node.Name, ctx.Err()):
					default:
					}
					return
				case <-time.After(15 * time.Second):
					d.AppendLine(fmt.Sprintf("[%s] waiting for guest agent to report IP…", node.Name))
				}
			}
		}()
	}

	resolved := 0
	for resolved < len(pending) {
		select {
		case r := <-resultCh:
			spec.Nodes[r.idx].IP = r.ip
			d.AppendLine(fmt.Sprintf("[%s] guest IP resolved: %s", spec.Nodes[r.idx].Name, r.ip))
			d.setNode(r.idx, func(ns *NodeStatus) { ns.IP = r.ip })
			resolved++
		case err := <-errCh:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Get returns a deployment by ID.
func (m *Manager) Get(id string) (*Deployment, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.deployments[id]
	return d, ok
}

// Cancel requests a running deployment to stop. It cancels the run context so
// the orchestration goroutine unwinds at the next cancellation point and the
// deployment lands in StateCanceled. No-op for an unknown or finished
// deployment. Created VMs are left in place — use Remove to also destroy them.
func (m *Manager) Cancel(id string) bool {
	d, ok := m.Get(id)
	if !ok {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.canceled {
		return true
	}
	d.canceled = true
	if d.cancel != nil {
		d.cancel()
	}
	return true
}

// Remove stops the deployment (if still running) and destroys every VM it
// created on the target hypervisor (Destroy powers the VM off first). It returns
// the number of VMs destroyed. The work is bounded by ctx.
//
// The deployment record is KEPT (state → "removed", VM ids cleared) rather than
// dropped, so it can be retried (Retry) or copied back into the deploy form. A
// partially-failed destroy still marks the record removed; leftover VMs can be
// cleaned up manually on the hypervisor.
func (m *Manager) Remove(ctx context.Context, id string) (int, error) {
	d, ok := m.Get(id)
	if !ok {
		return 0, fmt.Errorf("deploy: deployment %q not found", id)
	}

	// Stop the run first and wait (bounded) for the goroutine to unwind so we
	// don't race against in-flight VM creation.
	m.Cancel(id)
	wait := 30 * time.Second
	if d.View().Seed {
		wait = removeSeedWait // the run's own clean-up may need its 2 minutes
	}
	select {
	case <-d.Done():
	case <-ctx.Done():
	case <-time.After(wait):
	}

	v := d.View()
	var errs []string
	removed := 0
	// kept holds the VM ids that are still on the hypervisor after this call
	// (no connection, or Destroy failed): the record keeps them so the user can
	// find and delete those VMs by hand.
	kept := map[string]bool{}
	if d.hv != nil {
		// A seed still on the hypervisor storage (pending or delete-failed) is
		// cleared before the VMs go: detach, then delete.
		m.cleanupSeeds(d, d.hv)
		for _, n := range v.Nodes {
			if n.VMID == "" {
				continue // never got created
			}
			if err := d.hv.Destroy(ctx, hypervisor.VMRef{ID: n.VMID}); err != nil {
				errs = append(errs, fmt.Sprintf("VM %s: %v", n.VMID, err))
				kept[n.VMID] = true
				continue
			}
			removed++
		}
	} else {
		// d.hv is nil when this deployment was reloaded from the store after a
		// restart (loadFromStore sets hv=nil): its VMs cannot be destroyed here.
		// Name each one in the log and keep its id in the record.
		var left []string
		for _, n := range v.Nodes {
			if n.VMID != "" {
				kept[n.VMID] = true
				left = append(left, fmt.Sprintf("%s (VM id %s)", n.Hostname, n.VMID))
			}
		}
		if len(left) > 0 {
			d.AppendLine("No live hypervisor connection (deployment was reloaded after a restart): these VMs were NOT destroyed, delete them on the hypervisor yourself: " + strings.Join(left, ", "))
		}
	}

	// Keep the record so it stays listed and can be retried.
	d.mu.Lock()
	d.State = StateRemoved
	for i := range d.Nodes {
		if d.Nodes[i].VMID != "" && kept[d.Nodes[i].VMID] {
			d.Nodes[i].Step = StepVMKept
			continue
		}
		d.Nodes[i].Step = "removed"
		d.Nodes[i].VMID = ""
	}
	// The VMs are gone: forget their refs, and the DHCP addresses they held,
	// so nothing later talks to a recycled address.
	for i := range d.spec.Nodes {
		d.spec.Nodes[i].Ref = hypervisor.VMRef{}
		if d.spec.Nodes[i].DHCP {
			d.spec.Nodes[i].IP = ""
			if i < len(d.Nodes) && d.Nodes[i].Step != StepVMKept {
				d.Nodes[i].IP = ""
			}
		}
	}
	d.mu.Unlock()
	if len(kept) > 0 {
		d.AppendLine(fmt.Sprintf("Removed deployment: destroyed %d VM(s), %d VM(s) left on the hypervisor.", removed, len(kept)))
	} else {
		d.AppendLine(fmt.Sprintf("Removed deployment: destroyed %d VM(s).", removed))
	}
	m.persist(d) // state=removed

	if len(errs) > 0 {
		return removed, fmt.Errorf("destroyed %d VM(s); errors: %s", removed, strings.Join(errs, "; "))
	}
	return removed, nil
}

// AttachHV gives a deployment reloaded after a restart a hypervisor client
// again (rebuilt by the server from the form snapshot and a password), so
// Remove can destroy its VMs. It returns ErrHasClient when the deployment has
// one, and does nothing for a removed deployment.
func (m *Manager) AttachHV(id string, hv hypervisor.Hypervisor) error {
	d, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("deploy: deployment %q not found", id)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hv != nil {
		return ErrHasClient
	}
	if d.State == StateRemoved || hv == nil {
		return nil
	}
	d.hv = hv
	return nil
}

// AttachSpec gives a deployment reloaded after a restart the spec rebuilt from
// its form snapshot (hypervisor client and wirer included), so Retry and
// RetryWire work again. The node refs and IPs of the spec are the caller's:
// RetryWire needs the recorded VM ids. A removed deployment gets the spec (for
// Retry) but no client, since its VMs are gone.
func (m *Manager) AttachSpec(id string, spec Spec) error {
	d, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("deploy: deployment %q not found", id)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hv != nil {
		return ErrHasClient
	}
	d.spec = spec
	d.spec.Nodes = cloneNodes(spec.Nodes)
	if d.State != StateRemoved {
		d.hv = spec.HV
	}
	return nil
}

// Retry re-launches a finished/removed deployment with the same spec, returning
// the new deployment. The original record is left untouched. The stored spec
// reuses the same hypervisor client (its credentials live in memory), so no
// re-entry of connection details is needed.
func (m *Manager) Retry(id string) (*Deployment, error) {
	d, ok := m.Get(id)
	if !ok {
		return nil, fmt.Errorf("deploy: deployment %q not found", id)
	}
	d.mu.Lock()
	spec := d.spec
	spec.Nodes = cloneNodes(d.spec.Nodes)
	notRemoved := d.State != StateRemoved
	leftovers := false // a VM or a seed of this run still exists on the hypervisor
	for _, n := range d.Nodes {
		if n.VMID != "" || n.seedLeft() {
			leftovers = true
			break
		}
	}
	d.mu.Unlock()
	if spec.HV == nil || len(spec.Nodes) == 0 {
		return nil, fmt.Errorf("deploy: deployment %q cannot be retried (no stored spec)", id)
	}
	// A seed deployment fixes the appliance identity (D16): its VMs must be gone first.
	if hasSeedNodes(spec.Nodes) && notRemoved && leftovers {
		return nil, &SeedInUseError{DeploymentID: id}
	}
	// A retry creates new VMs: drop the old refs and any DHCP address the old
	// VMs held, so the new run resolves fresh ones and types ip=dhcp.
	for i := range spec.Nodes {
		spec.Nodes[i].Ref = hypervisor.VMRef{}
		if spec.Nodes[i].DHCP {
			spec.Nodes[i].IP = ""
		}
	}
	spec.RetriedFrom = id
	return m.Start(spec)
}

// RetryWire creates a new deployment that runs only the wiring step against the
// VMs from an existing (failed) deployment. wireTimeout overrides the original
// WireTimeout when > 0.
func (m *Manager) RetryWire(id string, wireTimeout time.Duration) (*Deployment, error) {
	orig, ok := m.Get(id)
	if !ok {
		return nil, fmt.Errorf("deploy: deployment %q not found", id)
	}
	orig.mu.Lock()
	if orig.State == StateRunning {
		orig.mu.Unlock()
		return nil, fmt.Errorf("deploy: deployment %q is still running", id)
	}
	if orig.State == StateRemoved {
		orig.mu.Unlock()
		return nil, ErrRemoved
	}
	spec := orig.spec
	spec.Nodes = cloneNodes(orig.spec.Nodes)
	orig.mu.Unlock()

	if spec.Wirer == nil {
		return nil, fmt.Errorf("deploy: deployment %q has no wirer configured", id)
	}
	hasRefs := false
	for _, n := range spec.Nodes {
		if n.Ref.ID != "" {
			hasRefs = true
			break
		}
	}
	if !hasRefs {
		return nil, fmt.Errorf("deploy: no VMs were created in deployment %q — cannot retry wiring only", id)
	}
	if wireTimeout > 0 {
		spec.WireTimeout = wireTimeout
	} else if spec.WireTimeout <= 0 {
		spec.WireTimeout = DefaultWireTimeout
	}
	spec.RetriedFrom = id
	return m.startWireOnly(spec)
}

// startWireOnly registers a wire-only deployment (no VM creation) and launches
// its goroutine.
func (m *Manager) startWireOnly(spec Spec) (*Deployment, error) {
	d := &Deployment{
		ID:          uuid.NewString(),
		Kind:        spec.Label + " — wire retry",
		State:       StatePending,
		CreatedAt:   time.Now(),
		log:         logbus.New[string](maxBufferedLines, nil),
		done:        make(chan struct{}),
		hv:          spec.HV,
		form:        spec.Form,
		retriedFrom: spec.RetriedFrom,
	}
	d.spec = spec
	d.spec.Nodes = cloneNodes(spec.Nodes)
	spec.Nodes = cloneNodes(spec.Nodes)
	d.Nodes = make([]NodeStatus, len(spec.Nodes))
	for i, n := range spec.Nodes {
		// Carry the known IP (static address, or one resolved on a prior run) so a
		// retried/rewired deployment still shows it and can be used as a console /
		// standalone-target source.
		d.Nodes[i] = NodeStatus{Hostname: n.Name, Role: n.Role, VMID: n.Ref.ID, Step: "ready", IP: n.IP}
	}

	m.mu.Lock()
	m.deployments[d.ID] = d
	m.mu.Unlock()

	m.persist(d) // initial pending record

	m.wg.Add(1)
	go m.runWireOnly(d, spec)
	return d, nil
}

// runWireOnly resolves any outstanding DHCP IPs and runs the wiring step.
func (m *Manager) runWireOnly(d *Deployment, spec Spec) {
	defer m.wg.Done()
	defer func() {
		d.mu.Lock()
		d.FinishedAt = time.Now()
		d.mu.Unlock()
		m.persist(d) // final state + complete log
		// Prune excess finished entries now that one more has finished.
		// m.mu is NOT held here — pruneCompleted acquires it internally.
		m.mu.Lock()
		m.pruneCompleted()
		m.mu.Unlock()
		d.closeSubs()
		close(d.done)
	}()

	d.setState(StateRunning)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.mu.Lock()
	d.cancel = cancel
	d.mu.Unlock()
	go func() {
		select {
		case <-m.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()

	// Re-resolve IPs for any DHCP node (IP="" but Ref.ID set from the original run).
	ipTimeout := spec.WireTimeout
	if ipTimeout <= 0 {
		ipTimeout = DefaultWireTimeout
	}
	ipCtx, ipCancel := context.WithTimeout(ctx, ipTimeout)
	err := m.resolveNodeIPs(ipCtx, d, spec)
	ipCancel()
	if err != nil {
		if d.isCanceled() {
			d.AppendLine("Wiring retry stopped by user.")
			d.setState(StateCanceled)
			return
		}
		d.AppendLine(fmt.Sprintf("IP RESOLUTION FAILED: %v", err))
		d.mu.Lock()
		d.Error = "ip resolution: " + err.Error()
		d.mu.Unlock()
		d.setState(StateFailed)
		return
	}

	wireTimeout := spec.WireTimeout
	if wireTimeout <= 0 {
		wireTimeout = DefaultWireTimeout
	}
	wctx, wcancel := context.WithTimeout(ctx, wireTimeout)
	defer wcancel()
	d.AppendLine(fmt.Sprintf("Wiring topology into the VSA (Veeam REST, timeout %s)…", wireTimeout))
	if err := spec.Wirer.Wire(wctx, spec.Nodes, d.wireLog); err != nil {
		if d.isCanceled() {
			d.AppendLine("Wiring retry stopped by user.")
			d.setState(StateCanceled)
			return
		}
		d.AppendLine(fmt.Sprintf("WIRING FAILED: %v", err))
		d.mu.Lock()
		d.Error = "wiring: " + err.Error()
		d.mu.Unlock()
		d.setState(StateFailed)
		return
	}
	d.AppendLine("Topology wired.")
	d.setState(StateDone)
}

// List returns snapshots of all deployments, sorted by creation time
// (newest first).
func (m *Manager) List() []View {
	m.mu.RLock()
	ds := make([]*Deployment, 0, len(m.deployments))
	for _, d := range m.deployments {
		ds = append(ds, d)
	}
	m.mu.RUnlock()
	sort.Slice(ds, func(i, j int) bool { return ds[i].CreatedAt.After(ds[j].CreatedAt) })
	out := make([]View, len(ds))
	for i, d := range ds {
		out[i] = d.View()
	}
	return out
}

// Delete removes a deployment record from the registry and the store without
// touching any VMs. It returns an error if the deployment is not found or is
// still running/pending (use Remove to destroy VMs first, or Cancel to stop it).
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	d, ok := m.deployments[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("deploy: deployment %q not found", id)
	}
	d.mu.Lock()
	st := d.State
	d.mu.Unlock()
	if st == StateRunning || st == StatePending {
		m.mu.Unlock()
		return fmt.Errorf("cannot delete a running deployment")
	}
	d.mu.Lock()
	seedLeft := d.anySeedLeft()
	d.mu.Unlock()
	if seedLeft {
		m.mu.Unlock()
		return ErrSeedLeft
	}
	delete(m.deployments, id)
	m.mu.Unlock()
	if m.store != nil {
		if err := m.store.Delete(id); err != nil {
			return err
		}
	}
	return nil
}

// Shutdown signals running deployments to cancel and waits (bounded by ctx).
func (m *Manager) Shutdown(ctx context.Context) {
	close(m.stopCh)
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// cloneNodes returns a copy of nodes with its own backing array (the inner
// slices are never mutated after construction, so a shallow copy suffices).
func cloneNodes(nodes []NodeDeploy) []NodeDeploy {
	if nodes == nil {
		return nil
	}
	return append([]NodeDeploy(nil), nodes...)
}

// ProbePorts dials ip on each port and classifies the result: a successful
// connection goes in accepted, an active refusal (RST, ECONNREFUSED) in
// refused. Any other error (timeout, unreachable) counts as free. Ports are
// probed in parallel; the result keeps the order of ports.
func ProbePorts(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error), ip string, ports []int) (accepted, refused []int) {
	type res struct {
		idx  int
		kind int // 0 free, 1 accepted, 2 refused
	}
	ch := make(chan res, len(ports))
	for i, p := range ports {
		go func(i, p int) {
			c, err := dial(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(p)))
			switch {
			case err == nil:
				_ = c.Close()
				ch <- res{i, 1}
			case errors.Is(err, syscall.ECONNREFUSED):
				ch <- res{i, 2}
			default:
				ch <- res{i, 0}
			}
		}(i, p)
	}
	kinds := make([]int, len(ports))
	for range ports {
		r := <-ch
		kinds[r.idx] = r.kind
	}
	for i, k := range kinds {
		switch k {
		case 1:
			accepted = append(accepted, ports[i])
		case 2:
			refused = append(refused, ports[i])
		}
	}
	return accepted, refused
}

// preflightIPs probes every static node (not DHCP, IP known) on
// PreflightPorts and returns "ip:port" for each port that accepted or
// actively refused the connection.
func preflightIPs(ctx context.Context, dial func(context.Context, string, string) (net.Conn, error), nodes []NodeDeploy) []string {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var inUse []string
	for _, n := range nodes {
		if n.DHCP || n.IP == "" {
			continue
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			acc, ref := ProbePorts(ctx, dial, ip, PreflightPorts)
			mu.Lock()
			defer mu.Unlock()
			for _, p := range append(acc, ref...) {
				inUse = append(inUse, net.JoinHostPort(ip, strconv.Itoa(p)))
			}
		}(n.IP)
	}
	wg.Wait()
	sort.Strings(inUse)
	return inUse
}
