package hypervisor

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

// ISOLister is implemented by the hypervisors that can list the ISO files of
// their ISO library (the storage UploadISO and FindISO use). The deploy form
// offers them as installers, so an ISO already on the hypervisor needs no copy
// in autodeploy-web.
type ISOLister interface {
	ListISOs(ctx context.Context) ([]string, error)
}

// sortedISONames keeps the names ending in .iso, without duplicates, sorted.
func sortedISONames(names []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] || !strings.EqualFold(path.Ext(n), ".iso") {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (p *Proxmox) ListISOs(ctx context.Context) ([]string, error) {
	n, err := p.node(ctx)
	if err != nil {
		return nil, err
	}
	store, err := n.Storage(ctx, p.cfg.isoStorage())
	if err != nil {
		return nil, fmt.Errorf("proxmox: get storage %q: %w", p.cfg.isoStorage(), err)
	}
	content, err := store.GetContent(ctx)
	if err != nil {
		return nil, fmt.Errorf("proxmox: list storage content: %w", err)
	}
	prefix := p.cfg.isoStorage() + ":iso/"
	var names []string
	for _, c := range content {
		if strings.HasPrefix(c.Volid, prefix) {
			names = append(names, strings.TrimPrefix(c.Volid, prefix))
		}
	}
	return sortedISONames(names), nil
}

func (v *VSphere) ListISOs(ctx context.Context) ([]string, error) {
	ds, err := v.isoDatastore(ctx)
	if err != nil {
		return nil, err
	}
	var props mo.Datastore
	if err := ds.Properties(ctx, ds.Reference(), []string{"summary"}, &props); err == nil && !props.Summary.Accessible {
		return nil, fmt.Errorf("vsphere: ISO datastore %q is not accessible from any connected host: pick another ISO datastore", ds.Name())
	}
	b, err := ds.Browser(ctx)
	if err != nil {
		return nil, fmt.Errorf("vsphere: datastore browser: %w", err)
	}
	task, err := b.SearchDatastore(ctx, ds.Path("iso"), &types.HostDatastoreBrowserSearchSpec{MatchPattern: []string{"*.iso"}})
	if err != nil {
		return nil, fmt.Errorf("vsphere: search %s: %w", ds.Path("iso"), err)
	}
	info, err := task.WaitForResult(ctx, nil)
	if err != nil {
		// No iso/ folder yet: nothing uploaded.
		if strings.Contains(err.Error(), "FileNotFound") || strings.Contains(err.Error(), "not found") {
			return nil, nil
		}
		return nil, fmt.Errorf("vsphere: search %s: %w", ds.Path("iso"), err)
	}
	var names []string
	if res, ok := info.Result.(types.HostDatastoreBrowserSearchResults); ok {
		for _, f := range res.File {
			names = append(names, f.GetFileInfo().Path)
		}
	}
	return sortedISONames(names), nil
}

// listISODir lists the .iso files of a Windows folder over PowerShell.
func listISODir(ctx context.Context, run func(context.Context, string) (string, error), dir string) ([]string, error) {
	out, err := run(ctx, fmt.Sprintf(`if (Test-Path '%s') { Get-ChildItem -LiteralPath '%s' -Filter *.iso -File | ForEach-Object { $_.Name } }`, psLit(dir), psLit(dir)))
	if err != nil {
		return nil, err
	}
	return sortedISONames(strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")), nil
}

func (h *HyperV) ListISOs(ctx context.Context) ([]string, error) {
	names, err := listISODir(ctx, h.runPS, h.cfg.ISOPath)
	if err != nil {
		return nil, fmt.Errorf("hyperv: list ISOs in %s: %w", h.cfg.ISOPath, err)
	}
	return names, nil
}

func (w *Workstation) ListISOs(ctx context.Context) ([]string, error) {
	names, err := listISODir(ctx, w.runPS, w.cfg.ISODir)
	if err != nil {
		return nil, fmt.Errorf("workstation: list ISOs in %s: %w", w.cfg.ISODir, err)
	}
	return names, nil
}

func (nx *Nutanix) ListISOs(ctx context.Context) ([]string, error) {
	svc, err := nx.client()
	if err != nil {
		return nil, err
	}
	resp, err := svc.ListAllImage(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("nutanix: list images: %w", err)
	}
	var names []string
	for _, e := range resp.Entities {
		if e.Spec == nil || e.Spec.Name == nil || e.Spec.Resources == nil || e.Spec.Resources.ImageType == nil {
			continue
		}
		if *e.Spec.Resources.ImageType == "ISO_IMAGE" {
			names = append(names, *e.Spec.Name)
		}
	}
	return sortedISONames(names), nil
}

func (x *XCPng) ListISOs(ctx context.Context) ([]string, error) {
	c, sess, err := x.ensureSession()
	if err != nil {
		return nil, err
	}
	isoSR, err := x.resolveSR(c, sess, x.cfg.ISOSR)
	if err != nil {
		return nil, err
	}
	_ = c.SR.Scan(sess, isoSR)
	vdiRefs, err := c.SR.GetVDIs(sess, isoSR)
	if err != nil {
		return nil, fmt.Errorf("xcpng: list ISO SR VDIs: %w", err)
	}
	var names []string
	for _, ref := range vdiRefs {
		if label, err := c.VDI.GetNameLabel(sess, ref); err == nil {
			names = append(names, label)
		}
	}
	return sortedISONames(names), nil
}
