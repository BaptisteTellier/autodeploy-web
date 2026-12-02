package config

// InterfaceNameRow is one row of the help table shown next to the InterfaceName
// field. The names come from the script README ("Static IP without the MAC");
// the script calls the key experimental and does not verify them on every
// platform, so the appliance console remains the reference.
type InterfaceNameRow struct {
	Platform string
	Adapter  string
	Name     string
	Note     string // optional
}

// InterfaceNameHelp lists the typical Linux adapter names per platform.
// Proxmox shows the q35 name because autodeploy-web always creates Proxmox VMs
// as UEFI with q35 (still to be checked on a 13.2 VSA).
var InterfaceNameHelp = []InterfaceNameRow{
	{"VMware vSphere / ESXi", "vmxnet3", "ens192", "ens160 on some VM versions"},
	{"VMware Workstation", "e1000 / e1000e", "ens33", "vmxnet3: ens160"},
	{"Microsoft Hyper-V", "synthetic", "eth0", ""},
	{"Nutanix AHV", "virtio", "ens3", ""},
	{"Proxmox VE", "virtio", "enp6s18", "q35, as created by autodeploy-web"},
	{"XCP-ng", "Xen netfront", "eth0", "enX0 with newer systemd"},
}
