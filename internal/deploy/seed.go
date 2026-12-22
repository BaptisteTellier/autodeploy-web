package deploy

// Seed deploy (cloud-init configuration disk). A seed node boots the ORIGINAL
// Veeam installer ISO (CD slot 0) with the configuration disk built beforehand
// (CD slot 1). After the install the disk is detached and deleted from the
// hypervisor storage because it holds clear-text secrets.
//
// Flow per node (design "Seed deploy (S3, S4)"):
//
//	deployNode (sequential, per node): upload installer, copy + upload seed,
//	  create VM, attach both CDs, boot order, power on.
//	runSeedReadiness (parallel, one WireTimeout): installed -> configured ->
//	  detach seed then installer -> delete seed.
//	run's deferred clean-up: the same detach + delete for every node whose seed
//	  is still pending (failure, STOP).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BaptisteTellier/autodeploy-web/internal/hypervisor"
)

// seedUpPorts are probed (accepted connections only) for the "installed" signal:
// the Veeam installer service, the web UI and SSH.
var seedUpPorts = []int{6160, 443, 22}

// hasSeedNodes reports whether any node deploys from a configuration disk.
func hasSeedNodes(nodes []NodeDeploy) bool {
	for _, n := range nodes {
		if n.seed() {
			return true
		}
	}
	return false
}

// setSeed mutates a node's seed bookkeeping and persists the deployment, so a
// crash still leaves a record of what may be on the hypervisor storage.
func (m *Manager) setSeed(d *Deployment, i int, mutate func(*NodeStatus)) {
	d.mu.Lock()
	mutate(&d.Nodes[i])
	d.mu.Unlock()
	m.persist(d)
}

// seedName is the unique name the seed is uploaded under. It is never looked up
// with FindISO for reuse, so a stale seed is never attached.
func seedName(deploymentID string, node int) string {
	return fmt.Sprintf("adw-%s-%d-seed.iso", short8(deploymentID), node)
}

// copySeed copies src to dst (mode 0600, directory 0700): the seed holds secrets.
func copySeed(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// removeSeedCopies deletes the deployment's local seed copies (run end).
func (m *Manager) removeSeedCopies(d *Deployment) {
	d.mu.Lock()
	seed := hasSeedStatus(d.Nodes)
	d.mu.Unlock()
	if seed {
		_ = os.RemoveAll(m.deployWorkDir(d.ID))
	}
}

// deploySeedNode runs the per-node sequence of a seed node up to power-on. The
// node is then "installing"; runSeedReadiness takes it from there.
func (m *Manager) deploySeedNode(ctx context.Context, d *Deployment, i int, node NodeDeploy, spec Spec) (hypervisor.VMRef, error) {
	var zero hypervisor.VMRef
	host := node.Name
	sc, ok := spec.HV.(hypervisor.SeedCapable)
	if !ok {
		return zero, errors.New("this hypervisor cannot deploy configuration disks")
	}

	// 1. Installer ISO: the original Veeam ISO, reused from the library when present.
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "uploading"; ns.Progress = 0; ns.IP = node.IP })
	name := filepath.Base(node.BaseISOPath)
	installerRef, err := spec.HV.FindISO(ctx, name)
	if err != nil {
		return zero, fmt.Errorf("find base ISO: %w", err)
	}
	if installerRef == "" {
		d.AppendLine(fmt.Sprintf("[%s] base ISO %s not in library — uploading…", host, name))
		installerRef, err = spec.HV.UploadISO(ctx, node.BaseISOPath, d.uploadProgress(i, host))
		if err != nil {
			return zero, baseISOUploadError(node.BaseISOPath, err)
		}
	} else {
		d.AppendLine(fmt.Sprintf("[%s] base ISO already in library: %s", host, installerRef))
	}

	// 2. Seed: copy to the work directory under a unique name.
	seedFile := seedName(d.ID, i)
	local := filepath.Join(m.deployWorkDir(d.ID), seedFile)
	if err := copySeed(node.SeedPath, local); err != nil {
		return zero, fmt.Errorf("copy seed: %w", err)
	}
	// 3. Record it as pending BEFORE the upload, so a crash during the upload
	// still leaves a trace (the clean-up resolves a bare name through FindISO).
	m.setSeed(d, i, func(ns *NodeStatus) { ns.SeedRef = seedFile; ns.SeedState = SeedPending })
	// 4. Upload it, then record the returned reference.
	d.AppendLine(fmt.Sprintf("[%s] uploading configuration disk %s…", host, seedFile))
	seedRef, err := spec.HV.UploadISO(ctx, local, d.uploadProgress(i, host))
	if err != nil {
		return zero, fmt.Errorf("upload configuration disk: %w", err)
	}
	m.setSeed(d, i, func(ns *NodeStatus) { ns.SeedRef = seedRef })

	// 5. VM. The MAC is written to the first card for a "generated MAC" seed; an
	// interface-name seed leaves it empty and the hypervisor picks one.
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "creating-vm" })
	d.AppendLine(fmt.Sprintf("[%s] creating VM (%d disk(s))…", host, len(node.Disks)))
	vmSpec := spec.VM
	vmSpec.Name = host
	vmSpec.Disks = node.Disks
	vmSpec.MAC = node.MAC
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
	m.persist(d) // Remove must find the VM even after a crash

	// 6-7. Both CDs, then disk first / CD second (as in the classic path).
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "attaching" })
	d.AppendLine(fmt.Sprintf("[%s] attaching installer %s and configuration disk %s to VM %s…", host, installerRef, seedRef, vm.ID))
	if err := sc.AttachISOToSlot(ctx, vm, hypervisor.SlotInstaller, installerRef); err != nil {
		return zero, fmt.Errorf("attach installer ISO: %w", err)
	}
	if err := sc.AttachISOToSlot(ctx, vm, hypervisor.SlotSeed, seedRef); err != nil {
		return zero, fmt.Errorf("attach configuration disk: %w", err)
	}
	if err := spec.HV.SetBootDiskThenCD(ctx, vm); err != nil {
		return zero, fmt.Errorf("set boot order: %w", err)
	}

	// 8. Always powered on: the seed must be removed after the install, whatever
	// the "Power on" box says.
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "booting" })
	d.AppendLine(fmt.Sprintf("[%s] powering on VM %s…", host, vm.ID))
	if err := spec.HV.PowerOn(ctx, vm); err != nil {
		return zero, fmt.Errorf("power on: %w", err)
	}
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "installing" })
	d.AppendLine(fmt.Sprintf("[%s] booted — OS installing (VM %s).", host, vm.ID))
	return vm, nil
}

// runSeedReadiness waits for every seed node, in parallel, under one shared
// WireTimeout: the first failure cancels the others. It returns false (after
// setting the deployment state) when the run must stop. On success each node has
// had its CDs detached and its seed deleted, and spec.Nodes carries the IPs.
func (m *Manager) runSeedReadiness(ctx context.Context, d *Deployment, spec *Spec) bool {
	wireTimeout := spec.WireTimeout
	if wireTimeout <= 0 {
		wireTimeout = DefaultWireTimeout
	}
	rctx, rcancel := context.WithTimeout(ctx, wireTimeout)
	defer rcancel()
	d.AppendLine(fmt.Sprintf("Waiting for the configuration disk nodes to install and apply their configuration (timeout %s)…", wireTimeout))

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		failed   bool
		firstErr error
		firstIdx int
	)
	for i := range spec.Nodes {
		if !spec.Nodes[i].seed() {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			node := spec.Nodes[i]
			ip, err := m.seedNodeReady(rctx, d, i, node, *spec, wireTimeout)
			if err == nil {
				// Distinct elements: no two goroutines write the same node.
				spec.Nodes[i].IP = ip
				d.mu.Lock()
				d.spec.Nodes[i].IP = ip
				d.mu.Unlock()
				return
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case d.isCanceled():
				d.setNode(i, func(ns *NodeStatus) { ns.Step = "canceled" })
			case failed && errors.Is(err, context.Canceled):
				// Stopped because another node failed first.
				d.setNode(i, func(ns *NodeStatus) { ns.Step = "canceled"; ns.Error = "stopped: another node failed" })
			default:
				if !failed {
					failed, firstErr, firstIdx = true, err, i
				}
				d.setNode(i, func(ns *NodeStatus) { ns.Step = "failed"; ns.Error = err.Error() })
				d.AppendLine(fmt.Sprintf("[%s] FAILED: %v", node.Name, err))
				rcancel() // the first failure cancels the others
			}
		}(i)
	}
	wg.Wait()

	if d.isCanceled() {
		d.AppendLine("Deployment stopped by user.")
		d.setState(StateCanceled)
		return false
	}
	if firstErr != nil {
		d.mu.Lock()
		d.Error = fmt.Sprintf("node %s: %v", spec.Nodes[firstIdx].Name, firstErr)
		d.mu.Unlock()
		d.setState(StateFailed)
		return false
	}
	d.AppendLine("Configuration disk nodes are configured; seeds detached.")
	return true
}

// seedIdentity says what names the adapter in the seed, for messages. It is ""
// for a DHCP seed.
func seedIdentity(n NodeDeploy) string {
	switch {
	case n.MAC != "":
		return fmt.Sprintf("MAC %s was written in the seed", n.MAC)
	case n.IfName != "":
		return fmt.Sprintf("interface %s was written in the seed; a wrong interface name makes the appliance fall back to DHCP", n.IfName)
	}
	return ""
}

// seedNodeReady runs steps 6-8 of the flow for one node and returns the IP the
// appliance answers on. Its errors are final for the node.
func (m *Manager) seedNodeReady(ctx context.Context, d *Deployment, i int, node NodeDeploy, spec Spec, wireTimeout time.Duration) (string, error) {
	host := node.Name
	static := node.IP != ""
	expected := node.IP // a DHCP node learns it from the first address the hypervisor reports
	lastReported := ""  // last non-empty address reported by the hypervisor
	otherIP, otherSince := "", time.Time{}
	var lastLog time.Time

	// fail turns a ctx error into the message the user needs.
	fail := func(err error) error {
		if ctx.Err() == nil {
			return err
		}
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ctx.Err() // canceled: STOP, shutdown or a failed sibling
		}
		return m.seedTimeoutErr(node, expected, lastReported, wireTimeout)
	}

	// 6a. Installed: an accepted connection on 6160, 443 or 22 at the expected address.
	for {
		if expected == "" {
			ip, err := spec.HV.GetVMIP(ctx, node.Ref)
			if err != nil {
				return "", fail(fmt.Errorf("GetVMIP: %w", err))
			}
			if ip != "" {
				expected, lastReported = ip, ip
				d.AppendLine(fmt.Sprintf("[%s] guest IP resolved: %s", host, ip))
				d.setNode(i, func(ns *NodeStatus) { ns.IP = ip })
			}
		}
		if expected != "" {
			if spec.Installed != nil {
				if spec.Installed(ctx, expected) {
					break
				}
			} else if accepted, _ := ProbePorts(ctx, m.dial, expected, seedUpPorts); len(accepted) > 0 {
				break
			}
			if static {
				ip, err := spec.HV.GetVMIP(ctx, node.Ref)
				if err != nil {
					return "", fail(fmt.Errorf("GetVMIP: %w", err))
				}
				switch {
				case ip == "" || ip == expected:
					otherIP = ""
				case ip == otherIP:
					lastReported = ip
					if time.Since(otherSince) >= m.mismatchWindow {
						return "", fmt.Errorf("ip-mismatch: expected %s, the hypervisor reports %s; %s", expected, ip, seedIdentity(node))
					}
				default:
					lastReported, otherIP, otherSince = ip, ip, time.Now()
				}
			}
		}
		if time.Since(lastLog) >= time.Minute {
			lastLog = time.Now()
			if expected == "" {
				d.AppendLine(fmt.Sprintf("[%s] waiting for the hypervisor to report an IP…", host))
			} else {
				d.AppendLine(fmt.Sprintf("[%s] waiting for %s to accept connections (still installing)…", host, expected))
			}
		}
		select {
		case <-ctx.Done():
			return "", fail(ctx.Err())
		case <-time.After(m.seedPoll):
		}
	}
	d.AppendLine(fmt.Sprintf("[%s] installed: %s answers.", host, expected))

	// 6b. Configured. The hook probes a VSA over REST; VIA nodes and temporary
	// admin passwords have no probe, so they settle for a fixed delay.
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "configuring" })
	err := error(ErrSettle)
	if spec.Ready != nil {
		n := node
		n.IP = expected
		err = spec.Ready(ctx, n, expected, d.AppendLine)
	}
	if errors.Is(err, ErrSettle) {
		d.AppendLine(fmt.Sprintf("[%s] no configuration probe: waiting %s for the configuration to be applied…", host, m.seedSettle))
		select {
		case <-ctx.Done():
			return "", fail(ctx.Err())
		case <-time.After(m.seedSettle):
		}
	} else if err != nil {
		return "", fail(fmt.Errorf("configuration not confirmed: %w", err))
	}
	d.AppendLine(fmt.Sprintf("[%s] configured.", host))

	// 7-8. Detach seed then installer, delete the seed. Its own context: the
	// shared one may be about to expire, and the secrets must go anyway.
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "cleaning" })
	m.cleanupSeedNode(d, spec.HV, i)
	d.setNode(i, func(ns *NodeStatus) { ns.Step = "ready" })
	return expected, nil
}

// seedTimeoutErr is the WireTimeout message of a node that never came up, with
// the hint that matches what the hypervisor reported.
func (m *Manager) seedTimeoutErr(node NodeDeploy, expected, lastReported string, wireTimeout time.Duration) error {
	prefix := fmt.Sprintf("timed out after %s", wireTimeout)
	id := seedIdentity(node)
	switch {
	case expected == "":
		return fmt.Errorf("%s waiting for the hypervisor to report an IP (is the QEMU guest agent running in the appliance?)", prefix)
	case node.IP == "": // DHCP: the address was reported but never answered
		return fmt.Errorf("%s waiting for %s to accept connections on 6160, 443 or 22", prefix, expected)
	case lastReported != "" && lastReported != expected:
		return fmt.Errorf("%s waiting for %s: possible IP mismatch: expected %s, the hypervisor reports %s; %s", prefix, expected, expected, lastReported, id)
	default:
		return fmt.Errorf("%s waiting for %s: possible IP mismatch: no address reported; %s", prefix, expected, id)
	}
}

// cleanupSeeds runs steps 7-8 for every node whose seed is still on the
// hypervisor storage. It is called when a run ends and by Remove.
func (m *Manager) cleanupSeeds(d *Deployment, hv hypervisor.Hypervisor) {
	if hv == nil {
		return
	}
	var wg sync.WaitGroup
	d.mu.Lock()
	n := len(d.Nodes)
	d.mu.Unlock()
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m.cleanupSeedNode(d, hv, i)
		}(i)
	}
	wg.Wait()
}

// cleanupSeedNode detaches the seed then the installer from the node's VM and
// deletes the seed, when its state is pending or delete-failed. Detaching an
// empty slot is harmless. It uses its own context (cleanupTimeout, derived from
// context.Background()): STOP and Shutdown cancel the run's context.
func (m *Manager) cleanupSeedNode(d *Deployment, hv hypervisor.Hypervisor, i int) {
	sc, ok := hv.(hypervisor.SeedCapable)
	if !ok {
		return
	}
	d.mu.Lock()
	ns := d.Nodes[i]
	var ref hypervisor.VMRef
	if i < len(d.spec.Nodes) && d.spec.Nodes[i].Ref.ID == ns.VMID {
		ref = d.spec.Nodes[i].Ref
	} else {
		ref = hypervisor.VMRef{ID: ns.VMID}
	}
	d.mu.Unlock()
	if !ns.seedLeft() {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), m.cleanupTimeout)
	defer cancel()
	host := ns.Hostname

	if ns.VMID != "" {
		for _, slot := range []int{hypervisor.SlotSeed, hypervisor.SlotInstaller} { // seed first: it carries the autoinstall
			if err := sc.DetachISOFromSlot(ctx, ref, slot); err != nil {
				d.AppendLine(fmt.Sprintf("[%s] detach CD slot %d: %v", host, slot, err))
			}
		}
	}

	seedRef := ns.SeedRef
	if seedRef != "" && !strings.Contains(seedRef, ":") {
		// A crash before the upload returned left the bare file name: resolve it.
		found, err := hv.FindISO(ctx, seedRef)
		if err != nil {
			d.AppendLine(fmt.Sprintf("[%s] cannot look up the configuration disk %s: %v", host, seedRef, err))
			m.setSeed(d, i, func(ns *NodeStatus) { ns.SeedState = SeedDeleteFailed })
			return
		}
		seedRef = found
	}
	if seedRef == "" {
		// Nothing was uploaded.
		m.setSeed(d, i, func(ns *NodeStatus) { ns.SeedState = SeedDeleted })
		return
	}
	if err := sc.DeleteISO(ctx, seedRef); err != nil {
		d.AppendLine(fmt.Sprintf("[%s] DELETE FAILED: configuration disk %s is still on the hypervisor storage and holds secrets; delete it there: %v", host, seedRef, err))
		m.setSeed(d, i, func(ns *NodeStatus) { ns.SeedRef = seedRef; ns.SeedState = SeedDeleteFailed })
		return
	}
	d.AppendLine(fmt.Sprintf("[%s] configuration disk %s deleted from the hypervisor storage.", host, seedRef))
	m.setSeed(d, i, func(ns *NodeStatus) { ns.SeedRef = seedRef; ns.SeedState = SeedDeleted })
}

// MarkSeedCleared records that the user deleted the leftover seed(s) of a
// deployment by hand ("I deleted it"). It refuses while the deployment runs.
func (m *Manager) MarkSeedCleared(id string) error {
	d, ok := m.Get(id)
	if !ok {
		return fmt.Errorf("deploy: deployment %q not found", id)
	}
	d.mu.Lock()
	if d.State == StateRunning || d.State == StatePending {
		d.mu.Unlock()
		return fmt.Errorf("deploy: deployment %q is still running", id)
	}
	for i := range d.Nodes {
		if d.Nodes[i].seedLeft() {
			d.Nodes[i].SeedState = SeedDeleted
		}
	}
	d.mu.Unlock()
	d.AppendLine("Seed marked as deleted by the user.")
	m.persist(d)
	return nil
}

// baseISOUploadError explains a failed upload of the original Veeam ISO: when
// the local copy is missing, the ISO is neither on the hypervisor (checked
// before) nor in the media.
func baseISOUploadError(local string, err error) error {
	if _, statErr := os.Stat(local); statErr != nil {
		return fmt.Errorf("base ISO %s is not on the hypervisor and not in the autodeploy-web media: put it in either", filepath.Base(local))
	}
	return fmt.Errorf("upload base ISO: %w", err)
}
