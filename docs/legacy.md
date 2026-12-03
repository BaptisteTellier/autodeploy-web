# Legacy mode: patched ISO and remote kickstart

> ⚠️ **Legacy.** This page documents the **patched ISO** install method, for Veeam builds **before 13.2.0.193**. It still works, but new deployments should use the **configuration disk** (cloud-init seed) described in the [main README](../README.md).

## The patched ISO method

The first question of every build is the Veeam version you will install. Answer *before 13.2* to build a patched ISO:

| Method | Veeam version | What is built | What the VM boots |
|---|---|---|---|
| **Patched ISO** (legacy) | before 13.2 | a full Veeam ISO with the kickstart and GRUB changes inside | the patched ISO, or the stock ISO with a typed boot command (remote kickstart) |

Features only available with a patched ISO (they come from [autodeploy's legacy mode](https://github.com/BaptisteTellier/autodeploy/blob/main/legacy/README.md)): node exporter, syslog, custom `/etc/hosts` entries (`HostsEntries`), VCSP connection, keyboard layout, time zone, GRUB timeout, debug mode, config-only builds (just the `.cfg`, no ISO rebuild). It needs the Veeam ISO in **Source ISOs** and takes longer to build (the whole 15–20 GB ISO is rewritten).

### Custom `/etc/hosts` entries

a new `HostsEntries` key, mirroring [autodeploy v2.9](https://github.com/BaptisteTellier/autodeploy). Add one `<ip> <name> [alias...]` line per entry in the network section of *New job* or the *Guided wizard*; they are **appended** to the appliance's `/etc/hosts`, so the stock `localhost` / `::1` lines are kept. Comment lines (`# ...`) pass through. Leave it empty to change nothing. Import/Export JSON round-trips it as an array, and two inputs are rejected up front because they would corrupt the generated kickstart: an entry containing a line break, and an entry that is exactly `EOF`.

## Kickstart server (`/ks/…`)

The **Built media** page (`/media/output`) also doubles as a **live kickstart server** (a lightweight Packer alternative). Every `.cfg` file gets a **🔗 Link** button exposing the dedicated **unauthenticated** kickstart URL — a netbooting appliance can't sign in. For manual use, click **Open kickstart link (15 min)** in that dialog first: the URL only answers while a remote-kickstart deployment of this output is running, for 15 minutes after it succeeds, or for 15 minutes after that click. It serves only `.cfg` files and refuses the credential-bearing config snapshot:

```
http://<server>/ks/<jobid>/<filename>.cfg
```

…which you append to an Anaconda boot to install over the network:

```
# Modern Anaconda (RHEL 8+):  inst.ks=http://<server>/ks/<jobid>/vbr-ks.cfg
# Older Anaconda:             ks=http://<server>/ks/<jobid>/vbr-ks.cfg
```

**Worked example — from the ISO's GRUB shell (UEFI):** boot the appliance ISO, press **`c`**, type three lines (Enter after each):

```
linuxefi /images/pxeboot/vmlinuz inst.stage2=hd:LABEL=VeeamJeOS inst.ks=http://192.168.1.10:8080/ks/<jobid>/proxy-ks.cfg ip=dhcp quiet inst.assumeyes
initrdefi /images/pxeboot/initrd.img
boot
```

- **`boot` (line 3) is mandatory** — the first two lines only load kernel + initrd; nothing starts until `boot`.
- **`ip=dhcp`** brings networking up so Anaconda can fetch the HTTP kickstart. For a static address use `ip=<ip>::<gw>:<mask>:<host>::none`. (The **Deploy** page generates this automatically for fixed-IP nodes.)
- `linuxefi`/`initrdefi` are UEFI; on legacy BIOS use `linux`/`initrd`.
- This endpoint (`/ks/<output-id>/<file>.cfg`) is unauthenticated by design (so Anaconda can read it during boot, before any login is possible) but only answers inside its window (see Security model). The `.cfg` holds clear-text secrets: keep autodeploy-web on a trusted LAN.

### Security of the kickstart route

- The remote-kickstart route `GET /ks/<output-id>/<file>.cfg` is unauthenticated **by design** (Anaconda/GRUB can't log in): it serves only `.cfg` files under an unguessable job UUID and refuses the credential-bearing config snapshot.
- Kickstart `.cfg` files contain clear-text secrets. They are only served while a remote-kickstart deployment of that output is pending/running, for 15 minutes after it succeeds, or for 15 minutes after an admin clicks **Open kickstart link**. Anyone who reads the URL in that window (VM console, logs) can fetch the file: keep the service on a trusted network.
- **Customised ISOs stay on the hypervisor's ISO storage** after a patched-ISO deploy, and they embed the same clear-text kickstart. Delete `<OutputISO>.iso` from the hypervisor's ISO library once the appliance is installed, and restrict who can read that library.

## Deploying a patched ISO

The Deploy page shows the **Remote kickstart** option and the **GRUB boot command** editor only when a legacy (patched ISO) build is selected.

| Back-end | Remote kickstart |
|---|---|
| **Proxmox VE** | ✅ QEMU `sendkey` |
| **Microsoft Hyper-V** (WinRM) | ✅ `Msvm_Keyboard` |
| **VMware vSphere / vCenter** | ✅ USB scan codes |
| **Nutanix AHV** | ❌ no key-injection API |
| **XCP-ng** | ❌ no key-injection API |
| **VMware Workstation** (WinRM + vmrun) | ✅ VNC |

On AHV / XCP-ng (no console key-injection) you must deploy the patched ISO itself rather than remote kickstart.

**Boot mode** — *Customised ISO* (most robust; embedded kickstart self-runs) or *Remote kickstart* (boots an original ISO and injects the role-aware GRUB command over the console; fixed-IP nodes get a static `ip=` arg automatically).

| Feature | Behaviour |
|---|---|
| **Customised-ISO boot** | Per-VM ISO attached & booted; embedded kickstart self-runs; no keystrokes. Most robust. |
| **Remote kickstart** | Injects a role-aware GRUB command over the console to fetch the kickstart over HTTP. `c` halts the GRUB countdown; a boot-wait (default 10 s) lets slow OVMF reach GRUB. Not on AHV/XCP-ng. |
| **Static IP vs DHCP** | Fixed-IP → static `ip=<ip>::<gw>:<mask>:<host>::none` auto-generated (works without DHCP). DHCP → IP resolved from the guest agent before wiring. |
| **License install (REST)** | Installs a `/data/license/*.lic` after boot (needed under remote kickstart, which boots unlicensed); warns if a license was baked into the output. |

**Pre-flight checks** warn when the GRUB timeout is ≤ the boot wait under remote kickstart, and when a license was baked into the output (install it over REST instead).

- ⚠️ **Remote-kickstart keystroke injection is best-effort** — no console feedback over the hypervisor API; the customised-ISO boot mode is the most reliable.
- **VMware Workstation**: the remote-kickstart GRUB command is typed over **VNC**. The **Kickstart base URL** (`ks_base_url`) must be reachable **from the bridged VM** (the Docker host's LAN IP + the web UI port); allow inbound on that port in the host firewall. A wrongly auto-bridged VMnet0 shows up as `curl: (7) … No route to host` in the installer.

