# autodeploy-web

> 🐳 A containerised web UI for deploying Veeam — from customising a Software Appliance ISO, to provisioning a full multi-VM topology on a hypervisor, to generating the exact REST wiring script. Docker is the only dependency.

[![CI](https://github.com/BaptisteTellier/autodeploy-web/actions/workflows/ci.yml/badge.svg)](https://github.com/BaptisteTellier/autodeploy-web/actions/workflows/ci.yml)
[![GHCR](https://img.shields.io/badge/ghcr.io-autodeploy--web-blue?logo=docker)](https://github.com/BaptisteTellier/autodeploy-web/pkgs/container/autodeploy-web)
[![Veeam](https://img.shields.io/badge/Veeam-13.1%20%7C%2013.2-00B336.svg)](https://www.veeam.com/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

---

> [!WARNING]
> **Credential-bearing admin tool — protect access.**
>
> autodeploy-web now ships with a **built-in admin login** (single-password, bcrypt-hashed, signed session cookie + CSRF; see [Authentication](#authentication)). It is on by default: first launch sends you to `/setup` to set a password. Once in, an operator can create build jobs, download all output files (including generated kickstart/config files that may contain **passwords**), manage uploaded media, and trigger deployments with hypervisor + appliance credentials.
>
> **Still, do NOT expose this service directly to the internet.** Serve it behind a TLS-terminating reverse proxy (Caddy, Traefik, Nginx) and ideally a VPN — plain HTTP means the session cookie travels unencrypted. The remote-kickstart route `GET /ks/<output-id>/<file>.cfg` is unauthenticated **by design** (Anaconda/GRUB can't log in): it serves only `.cfg` files under an unguessable job UUID and refuses the credential-bearing config snapshot — but it means those kickstart files are readable by anyone who can reach the port and knows the UUID, so keep the service on a trusted network.

---

## What it does

autodeploy-web bundles three Veeam deployment workflows behind one web UI:

1. **🛠️ Customise a Veeam ISO** — a browser front-end for the [BaptisteTellier/autodeploy](https://github.com/BaptisteTellier/autodeploy) PowerShell script. Fill a form (hostname, network, accounts, MFA, license, …) and generate a customised Veeam Software Appliance / VIA ISO with the kickstart and GRUB tweaks baked in — **no PowerShell or WSL on your host**, just Docker.

2. **🚀 Deploy a topology** — provision a whole multi-VM Veeam architecture (VSA + VIA proxies + hardened repositories, optionally HA) onto **Proxmox, Hyper-V, vSphere, Nutanix AHV or XCP-ng**, with optional **remote kickstart** and automatic **Veeam REST wiring** (proxies, repositories, S3, license, HA cluster) — no Terraform, no Packer.

3. **🔌 Craft the REST API** — describe a topology in a form and get the exact, **runnable Veeam REST wiring sequence as PowerShell or curl**. Render-only: copy/paste and run it yourself against appliances you deployed by hand. Same call sequence the Deploy page uses.

### Two install methods

The first question of every build is the Veeam version you will install:

| Method | Veeam version | What is built | What the VM boots |
|---|---|---|---|
| **Configuration disk** | 13.2.0.193 or later | a small cloud-init disk (`<hostname>_seed.iso`) with the answers | the **stock** Veeam ISO, with the configuration disk attached next to it |
| **Patched ISO** (legacy) | before 13.2 | a full Veeam ISO with the kickstart and GRUB changes inside | the patched ISO, or the stock ISO with a typed boot command (remote kickstart) |

The configuration disk is the faster path: nothing is rebuilt, the build takes seconds, and the same stock ISO serves every appliance. Every hypervisor back-end can deploy it. A configuration disk holds clear-text secrets: the deployment removes it from the hypervisor storage once the appliance is installed.

---

## Preview

<img width="2560" height="1275" alt="firefox_ajXjsip9dY" src="https://github.com/user-attachments/assets/2bca7445-1d97-44d2-aa94-c78530c4c76f" />
<img width="2560" height="1277" alt="firefox_uCljO4vKj4" src="https://github.com/user-attachments/assets/f0e7ad88-c66a-4f25-b004-3e1ba30825d3" />
<img width="2560" height="1280" alt="firefox_cS2PejoQav" src="https://github.com/user-attachments/assets/a7f1b28b-4d7c-47cc-bad4-c1409a3cdcfc" />
<img width="2560" height="1281" alt="firefox_yvY6UsnyKg" src="https://github.com/user-attachments/assets/5b970c00-9c0e-467b-afdd-4b9ecb0b8843" />
<img width="2560" height="1275" alt="firefox_DacuSyRLDK" src="https://github.com/user-attachments/assets/9d60493c-0b4e-4b57-a3fb-c0ca8c74d00b" />
<img width="2560" height="1277" alt="firefox_tKPFuooibQ" src="https://github.com/user-attachments/assets/8284b759-e2da-4280-951e-7d4ac326b009" />

---

## What's New

**Guided journey** — the UI is organised around *Create → Deploy → Wire*:
- The sidebar groups pages as **Create** (Build media, Deploy, Wiring script), **Inventory** (Deployments, Builds, Media) and **Library** (Licences, Templates). One name per concept: *build*, *built media*, *source ISOs*, *template*, *configuration disk*.
- A first-run checklist on the dashboard, help bubbles on the terms (VSA, VIA, topology, kickstart, wiring), and a **Prepare the host** panel with the WinRM commands for Hyper-V and Workstation.
- **Deploy this** on a finished build opens the deploy form with that build already placed in the right slot.
- The deploy form has a **review panel**: the VMs it will create, the totals, the hypervisor connection test, and the problems that block the launch (wrong media for a slot, the same static IP twice).
- The deployment page shows, per node, how long it has been in its current step, the age of the last log line, the wiring sub-steps live, and marks the browser tab with ✓ / ✗ when the run ends. Logs can be filtered, copied and downloaded.
- A finished deployment shows a **result card**: the appliance address, the admin user and the password behind a **Show** button. A failed one shows a **possible cause** for the known errors (configuration-disk install timeout, refused appliance credentials, IP already in use).
- Browser `alert` / `confirm` pop-ups are replaced by the app's dialogs; uploads show their progress.

**Change password** — a *Change password* entry in the profile menu (current password required; every other session is signed out). Passwords set through `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH` are still changed there.

**Config restore removed** — the *RestoreConfig* option (and the `./data/conf/` folder) is gone from the build forms, following its removal from autodeploy.ps1.

**Security hardening** — fixes from a vulnerability scan of the web UI:
- A crafted URL (`/static%2Fx`) could reach the dashboard without logging in. Access is now decided from the route the server actually serves; unknown paths return 404.
- Kickstart files (`/ks/...`) hold clear-text secrets. They are now served only while a remote-kickstart deployment of that job is running, for 15 minutes after it succeeds, or for 15 minutes after you click **Open kickstart link** on the job's output page.
- New build forms get random Veeam passwords, MFA seeds and recovery token instead of the public examples; building with a known example value needs an explicit confirmation. Secret fields are masked (eye button to show them).
- `AUTH_DISABLED` is removed: the login is always on. Changing `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH` now signs every session out at restart. Security headers, POST-only logout, a login body limit and serialised login attempts are added.
- Files under `/data` are now `0600` / `0700`; the per-build pwsh input is deleted after the build.
- A build can be cancelled; a pwsh output line over 1 MiB no longer freezes the build queue; the server no longer crashes when a live log stream closes.
- A Retry of a DHCP kickstart node now types `ip=dhcp`; a removed deployment refuses the console and re-wiring (409).
- A new deploy fails early when a static IP already answers on 9419/443/22/6160 (tick **Skip IP-in-use check** to bypass).
- Hyper-V and Workstation: Destroy only deletes inside the configured VM folder, and ISO uploads go through a `.partial` file so an interrupted upload never leaves a truncated ISO.

**Deploy** — pre-flight warns when REST wiring would run unlicensed (Community Edition refuses it); MFA secrets are sanitised as typed (Base32 drops 0/1/8/9); vSphere gains a separate ISO datastore, free-space labels, and alphabetical dropdowns.

**Custom `/etc/hosts` entries** — a new `HostsEntries` key, mirroring [autodeploy v2.9](https://github.com/BaptisteTellier/autodeploy). Add one `<ip> <name> [alias...]` line per entry in the network section of *New job* or the *Guided wizard*; they are **appended** to the appliance's `/etc/hosts`, so the stock `localhost` / `::1` lines are kept. Comment lines (`# ...`) pass through. Leave it empty to change nothing. Import/Export JSON round-trips it as an array, and two inputs are rejected up front because they would corrupt the generated kickstart: an entry containing a line break, and an entry that is exactly `EOF`.

**Fix — the Deploy page's "Advanced options" toggle is now honoured.** Unticking it still applied node_exporter, syslog and the S3 repository: the fields it collapses are only hidden with CSS, so the browser kept submitting their last values, and the server never checked the toggle. It is now read server-side, and the REST preview no longer renders calls the deployment would discard.

---

## Quick start — only requirement: Docker

```bash
# 1. Download the compose file
curl -O https://raw.githubusercontent.com/BaptisteTellier/autodeploy-web/main/docker-compose.yml

# 2. Drop your Veeam source ISO into ./data/iso/
#    (the app creates the other sub-folders on first start)
mkdir -p ./data/iso && cp /path/to/VeeamSoftwareAppliance_*.iso ./data/iso/

# 3. Start
docker compose up -d

# 4. Open http://localhost:8080
```

> **That's it.** Fill the form, click **Generate ISO**, watch the live log, download the result.

**Optional drop-in files:**

| Folder | What to put there |
|---|---|
| `./data/license/` | Veeam `.lic` file — needed for *LicenseVBRTune* and for license install during Deploy / Craft API |

Change the host port or build concurrency by copying `.env.example` → `.env`:

| Variable | Default | Description |
|---|---|---|
| `PORT` | `8080` | Host port |
| `WORKER_CONCURRENCY` | `1` | Parallel ISO builds — raise carefully (disk-bound) |
| `ADMIN_PASSWORD_HASH` | — | Pre-provision the admin login with a bcrypt hash (skips the first-run setup screen) |
| `ADMIN_PASSWORD` | — | Pre-provision with a plaintext password (hashed at startup, at most 72 bytes; prefer `ADMIN_PASSWORD_HASH`) |

### Authentication

A single-admin session login is **always on**. On first load you're taken to a
one-time **setup** page (`/setup`) to create an admin password; after that you sign
in at `/login` and log out from the top-bar menu. Sessions last **30 days with no
idle timeout** (a signed cookie that survives restarts), so you rarely re-enter it.

**What it protects.** Without a login, anyone who can reach the web UI — or a
malicious web page you visit while the app is reachable (a "drive-by" / CSRF) — can
drive the tool: upload and run an arbitrary `autodeploy.ps1` (**remote code
execution on the server**), start ISO builds and hypervisor deployments, and read
the credentials baked into saved configs. The login plus a `SameSite=Strict`
session cookie and Go's cross-origin protection on state-changing requests close
that off.

**Where the credential lives.** A single file, `<data>/auth.json` (with the compose
setup, `./data/auth.json` on the host — mode `0600`). It holds a **bcrypt** hash of
the password and a random HMAC secret used to sign sessions. It is never in the
image and never leaves the box.

**Headless / air-gapped provisioning.** Pre-set the password with
`ADMIN_PASSWORD_HASH` (a bcrypt hash — generate with
`docker run --rm httpd:alpine htpasswd -nbBC 12 x 'yourpassword' | cut -d: -f2`) or,
less securely, `ADMIN_PASSWORD` (plaintext, hashed at startup). Either skips the
setup screen.

**It cannot be turned off.** `AUTH_DISABLED` was removed. If it is still set, the
app logs a warning and keeps the login; it refuses to start if it is set and no
password is configured, because `/setup` would then be open to the first visitor.

**Signing everyone out.** Changing `ADMIN_PASSWORD` or `ADMIN_PASSWORD_HASH` and
restarting invalidates every session. Without an environment password, clear the
`"secret"` value in `auth.json` and restart: a new signing secret is generated.

### Resetting a lost admin password

There is no email recovery (it's a single-operator tool with no mail server) — you
reset it from the host, which you control:

1. **Provision a new password via the environment** and restart (preferred) — put
   `ADMIN_PASSWORD=new-password` (or `ADMIN_PASSWORD_HASH=<bcrypt>`) in your `.env` /
   compose `environment:` and `docker compose up -d`. The environment value takes
   precedence over `auth.json`, and every existing session is signed out.
2. **Or delete the credential file and restart** — the app returns to first-run
   setup. **Only do this with port 8080 firewalled**: until you set the new password,
   `/setup` is open to anyone who reaches the port.
   ```bash
   docker compose down
   rm ./data/auth.json        # the bcrypt hash + session secret
   docker compose up -d
   ```

(If auth is running under a bare `docker run`, do the same against the host path you
mounted at `/data`, e.g. `rm /srv/autodeploy/data/auth.json`.)

To pull a new version later: `docker compose pull && docker compose up -d`.

---

## Security model

autodeploy-web is a **single-operator infrastructure tool**: by design it runs
PowerShell, builds bootable ISOs, and drives hypervisors. Treat it like the
credential-bearing admin console it is.

**What it is built for.** One admin, on a LAN. It defends against a host on that
LAN that does not know the admin password and can only connect to ports. It does
**not** defend against someone who can intercept traffic between other machines
(ARP/DHCP spoofing, taking over an IP, sniffing): the web UI, WinRM and the
kickstart files all travel over plain HTTP. Restrict port 8080 to the admin
workstation and the appliance subnet.

- **Login.** Always on (see Authentication). Sessions last 30 days; logout clears
  the cookie in your browser only. Change `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH`
  (or clear `secret` in `auth.json`) and restart to sign every session out.
- **Never delete `auth.json` on an open network**: until a new password is set,
  `/setup` is open to the first visitor.
- **Secrets are stored in cleartext under `/data`** because the build must bake them
  into the appliance: Veeam admin/SO passwords, MFA secrets, recovery token, VCSP
  and S3 keys live in `./data/configs/*.json` and in each job's
  `./data/output/<id>/job-config.json`. Files are created `0600` and folders `0700`
  (existing ones are tightened at start-up). Keep `./data` on a protected volume.
  The job-config snapshot is never listed nor downloadable through the UI.
- **Secret form fields are masked**, but the page still carries the stored values
  (the browser needs them to build). New forms get random secrets; building with a
  publicly known example value needs an explicit confirmation.
- **The `autodeploy.ps1` override (Settings → upload/update) is remote code
  execution by design** — an uploaded script runs on the server for every build.
- **Kickstart `.cfg` files contain clear-text secrets** and are served without a
  session at `/ks/<output-id>/<file>.cfg` (a netbooting appliance cannot sign in).
  They are only served while a remote-kickstart deployment of that output is
  pending/running, for 15 minutes after it succeeds, or for 15 minutes after an admin
  clicks **Open kickstart link**. Anyone who reads the URL in that window (VM
  console, logs) can fetch the file.
- **Customised ISOs stay on the hypervisor's ISO storage** after a classic deploy,
  and they embed the same clear-text kickstart. Delete
  `<OutputISO>.iso` from the hypervisor's ISO library once the appliance is
  installed, and restrict who can read that library.
- **VMware Workstation VNC has no password.** Restrict the host firewall rule for
  the VNC ports to the Docker host and the admin workstation (see below).
- **Hypervisor / VBR TLS.** Connections verify TLS unless you tick *Skip TLS
  verification* (default on for self-signed lab certs). Connections to a freshly
  deployed VSA always skip verification. Hyper-V/Workstation WinRM over HTTP sends
  the Windows password with Basic auth in clear.
- **Web fonts are self-hosted** (`static/fonts/`, no external CDN), so the UI works
  fully offline / air-gapped.

---

## How the project works

The container packages the Go web server **and** the unmodified `autodeploy.ps1` together, so the PowerShell script runs identically to how it would on Windows + WSL:

```
┌──────────────────────────────────────────────────────────────┐
│   container : ghcr.io/baptistetellier/autodeploy-web:latest  │
│                                                              │
│   ┌──────────┐  HTTP   ┌───────────┐  spawn   ┌────────────┐ │
│   │ browser  │───────▶ │ Go binary │────────▶ │  pwsh +    │ │
│   │  (form)  │  :8080  │  + web UI │  exec    │ autodeploy │ │
│   │          │ ◀───SSE │           │ ◀─stdout │    .ps1    │ │
│   └──────────┘         └───────────┘          └────────────┘ │
│                              │                       │       │
│                              ▼                       ▼       │
│                       /data/configs/         xorriso (native)│
│                       /data/iso/         ──▶ /data/output/   │
└──────────────────────────────────────────────────────────────┘
```

- **ISO customisation** is delegated to **[`autodeploy`](https://github.com/BaptisteTellier/autodeploy)** — the PowerShell script is the authoritative source of all build logic (kickstart, GRUB, MFA, VCSP, license). The Go server just renders the form, writes the JSON config, and spawns `pwsh autodeploy.ps1`, streaming its output to the browser over SSE. A tiny `/usr/local/bin/wsl` shim forwards the script's `wsl xorriso …` calls to the native `xorriso`. The PS1 is **never modified**, and the form's JSON export is **100 % compatible** with running the script directly on Windows.
- **Deploy & Craft API** are pure-Go: the hypervisor drivers (`internal/hypervisor`) and the Veeam REST client (`internal/veeam`) + wiring orchestration (`internal/wiring`) talk directly to your infrastructure — no PowerShell involved.
- **Auto-updated** — a daily workflow watches for new releases of `autodeploy.ps1` and opens a bump PR, which rebuilds the image automatically.

### Persistence — one bind mount

Everything lives under a single `./data:/data` mount, so all state survives a container recreate / image upgrade:

| Path under `./data/` | Purpose |
|---|---|
| `iso/` | **Source ISOs** — drop your Veeam ISO here (15–20 GB each) |
| `output/` | **Generated ISOs** + per-job config/kickstart files, downloadable from the UI |
| `license/` | Veeam `.lic` files |
| `configs/` | Saved ISO-build JSON presets (drop PS1-compatible JSONs here too) |
| `deploy-presets/` | Saved Deploy / Craft templates |
| `connections/` | Saved hypervisor and Veeam connections (passwords only if you tick *Save password*, encrypted) |
| `secrets.key` | Key that encrypts the saved passwords (created on first use; back it up with `connections/`) |
| `jobs.db` | SQLite **ISO-job history** (survives restarts) |
| `deployments.db` | SQLite **deployment history** (survives restarts) |
| `settings.json` | App settings (history limit) |

---

## Pages

The sidebar groups the pages by step:

| Group | Pages |
|---|---|
| — | **Dashboard** (`/`): first-run checklist, recent builds and deployments, launch cards |
| **Create** | **Build media** (guided wizard `/wizard`, or all fields `/new`), **Deploy** (`/deploy`), **Wiring script** (`/craft-api`) |
| **Inventory** | **Deployments** (`/deployments`), **Builds** (`/builds`), **Media** (source ISOs `/media/workspace`, built media `/media/output`) |
| **Library** | **Licences** (`/media/license`), **Templates** (`/library/templates`), **Connections** (`/library/connections`) |
| — | **Settings** (`/admin`) |

Each page is detailed below.

### ✨ Build media — all fields (`/new`)

The main **ISO-build form** (expert mode) — every `autodeploy.ps1` configuration field on one page:

- Appliance type (VSA / VIA-Proxy / VIA-HR / …), hostname, network (DHCP or static IP / subnet / gateway / DNS), **extra `/etc/hosts` entries**, NTP, timezone.
- Veeam accounts (admin / SO) with **password generators** and complexity validation, **MFA**, GUID generator.
- License baking (*LicenseVBRTune*), High-Availability, single-disk, GRUB timeout, and the rest of the PS1 options.
- **Preset save/load**, **⬆️ Import / ⬇️ Export JSON** (round-trips with the PowerShell script), and live field validation.
- Choose **full custom ISO** or **config-only** (just the `.cfg`/kickstart, no ISO rebuild). Click **Generate** → watch the **live build log** (SSE, `xorriso` line-by-line) → download from Output.

### 🧙 Guided wizard (`/wizard`)

A **guided, step-by-step** version of the same configuration, with inline help tips on every field. Its last step, **Build**, saves the answers as a template (optional) and starts the build. It produces the same build as the all-fields form, which stays one click away (**Show all fields**).

### 📁 Source ISOs (`/media/workspace`)

**Upload source ISOs** into `./data/iso` (with a progress percentage) and see what is present. For a 15–20 GB ISO, copying it into `./data/iso` on the host is faster than a browser upload.

### 📦 Built media (`/media/output`)

One folder per build, listed with its hostname and appliance type, and a **Deploy this** button. Browse and **download** every build's results — the generated ISO and all per-job config/kickstart files. Browsing and downloads go through the authenticated `/media/output/<jobid>/<filename>/content` route (requires a session).

It also doubles as a **live kickstart server** (a lightweight Packer alternative). Every `.cfg` file gets a **🔗 Link** button exposing the dedicated **unauthenticated** kickstart URL — a netbooting appliance can't sign in. For manual use, click **Open kickstart link (15 min)** in that dialog first: the URL only answers while a remote-kickstart deployment of this output is running, for 15 minutes after it succeeds, or for 15 minutes after that click. It serves only `.cfg` files and refuses the credential-bearing config snapshot:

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

### 🔑 Licenses (`/media/license`)

Upload and manage Veeam `.lic` files. They're used when *LicenseVBRTune* bakes a license into an ISO, and picked from a dropdown for **license install over REST** during Deploy and Craft API.

### 🗂 Templates (`/library/templates`)

The saved build templates (`./data/configs`) and deploy templates (`./data/deploy-presets`), with their type, ready to load in the forms.

### 🔗 Connections (`/library/connections`)

The hypervisor and Veeam connections saved from the Deploy page (**Save as connection**, under Destination or Target VBR), with their host, user, whether a password is saved, and the last **Test** result. A password is saved only when you tick **Save password**: it is encrypted with `./data/secrets.key`, never sent back to the browser, and used only for the same host and user. **Forget password** keeps the connection without it.

### 📋 Builds (`/builds`) and Deployments (`/deployments`)

Two histories, both persisted in SQLite and survive restarts (the former `/jobs` page redirects to Deployments):

- **Builds** — every build with state, timestamps, duration, and a per-row delete. The *Exit* column (exit code of `autodeploy.ps1`) shows only when a build failed with a non-zero code.
- **Deployments** — every deploy run, with **Created** / **Finished** / **Duration** columns, a **↻ retry of …** link when a run is a retry of another, and per-row actions: **retry** (re-run end-to-end), **re-wire** (re-run only the REST wiring against existing VMs — the wiring is **idempotent** (find-before-add), so it effectively *resumes*: already-registered hosts, repositories and proxies are detected and skipped, and only the failed/remaining steps are redone), and **Remove from history** (removes the *record* only — does not touch the VMs). A run interrupted by a restart is reloaded as *failed ("interrupted by a restart")*. Passwords are never written to disk, so after a restart **Remove**, **Retry** and **Re-wire** ask for the hypervisor password (and the wiring secrets) in a dialog, or use the password of the saved connection when the host and user are unchanged, then reconnect and act on the recorded VMs.

Opening a deployment shows its **live log** (filter, copy, download), a **node table with each machine's IP** (static IPs immediately; DHCP IPs stream in as they resolve) and the time spent in the current step, the wiring sub-steps, and once it is done, the **result card** (address, admin user, password behind **Show**, Swagger link).

### 🚀 Deploy (`/deploy`)

Provision and wire a complete topology in one shot.

**Hypervisor support** (a dropdown selects the back-end):

| Back-end | Status | Remote kickstart |
|---|---|---|
| **Proxmox VE** | ✅ validated | ✅ QEMU `sendkey` |
| **Microsoft Hyper-V** (WinRM) | ✅ validated | ✅ `Msvm_Keyboard` |
| **VMware vSphere / vCenter** | ✅ validated| ✅ USB scan codes |
| **Nutanix AHV** | 🧪 experimental | ❌ no key-injection API |
| **XCP-ng** | 🧪 experimental | ❌ no key-injection API |
| **VMware Workstation** (WinRM + vmrun) | ✅ validated | ✅ VNC |

> The experimental back-ends implement the full lifecycle but haven't been validated on real infrastructure. On AHV / XCP-ng (no console key-injection) you must deploy a **pre-customised ISO** rather than remote kickstart.

**Flow:**
1. **Pick a topology** — VSA · VSA+Proxy · VSA+HR · VSA+Proxy+HR · VSA-HA+HR · VSA-HA+Proxy+HR. Click **＋** on any VIA slot to add more proxy/HR nodes.
2. **Connection** — hypervisor host/credentials, typed in the form or picked from a **saved connection** (nothing is stored unless you save one). **Test** checks them before the launch (Proxmox, vSphere, Hyper-V, Workstation). VMs are created UEFI/OVMF (Secure Boot off for the unsigned ISO), with role-derived disks (VSA 2×256 GiB, VIA 2×128 GiB; single-disk 1×128 GiB) and editable CPU/RAM.
3. **Per-node output** — choose which build output each VM uses; a summary card verifies the plan. Each node needs a distinct fixed IP (or DHCP) — the form blocks launch on duplicate IPs.
4. **Boot mode** — *Customised ISO* (most robust; embedded kickstart self-runs) or *Remote kickstart* (boots an original ISO and injects the role-aware GRUB command over the console; fixed-IP nodes get a static `ip=` arg automatically).
5. **Post-boot wiring (Veeam REST)** — registers every proxy & hardened repo, installs the license, and builds the HA cluster, waiting for each node to answer; bounded by a configurable timeout. VSA credentials come from the chosen output.

The **review panel** next to the form lists the VMs to create, the totals, the connection status and the problems found. Blocking problems (media of the wrong type for a slot, a static IP used twice, no media chosen) disable **Launch**; the others are warnings.

**Pre-flight checks** warn before launch when config and options don't match (e.g. GRUB timeout ≤ boot-wait under remote kickstart; a VSA output not built with HA on an HA topology).

**Advanced options & behaviour:**

| Feature | Behaviour |
|---|---|
| **Customised-ISO boot** | Per-VM ISO attached & booted; embedded kickstart self-runs; no keystrokes. Most robust. |
| **Remote kickstart** | Injects a role-aware GRUB command over the console to fetch the kickstart over HTTP. `c` halts the GRUB countdown; a boot-wait (default 10 s) lets slow OVMF reach GRUB. Not on AHV/XCP-ng. |
| **Static IP vs DHCP** | Fixed-IP → static `ip=<ip>::<gw>:<mask>:<host>::none` auto-generated (works without DHCP). DHCP → IP resolved from the guest agent before wiring. |
| **Post-boot wiring** | Registers proxies & hardened repos over REST (`:9419`), waits per node, bounded timeout, re-auths on token expiry, parallelised across nodes. |
| **"Advanced options" toggle** | node_exporter, syslog and the S3 repository are applied **only** while the toggle is ticked — the state is read server-side, not inferred from the collapsed fields. They are also skipped entirely on add-to-existing deploys, since they are global VBR settings. |
| **License install (REST)** | Installs a `/data/license/*.lic` after boot (needed under remote kickstart, which boots unlicensed); warns if a license was baked into the output. |
| **HA cluster** | HA topologies only — needs a DNS name + a free VIP. Config backup is redirected to the first hardened repo, the Default repo removed, then the 2-node cluster is formed. |
| **node_exporter** | Enables the Prometheus metrics endpoint (optional TLS + basic auth). |
| **Syslog** | Forwards VBR events to a syslog target (host / port / UDP·TCP·TLS). |
| **S3 / object storage** | Creates the cloud credential then the repo (Amazon S3 or S3-compatible). Endpoint auto-prefixed with `https://`; the bucket folder is created first (idempotent); optional **take-over** of a bucket already used by another server; optional **Linux mount-server pin** (one of the VIA-Proxy nodes). |
| **Copy to deploy / presets** | Prefill the whole form from a past deployment (*Copy*) or a saved deploy template. |

> Adding a Cloud Connect **service provider** is not exposed by the VBR REST API (1.3-rev2) — use `Add-VBRCloudServiceProvider` on the appliance.

The deploy detail page streams a **live log** with a per-node step badge (`created` → `installing` → `ready` / `failed`).

#### Hyper-V — enabling WinRM on the host

The Hyper-V back-end drives the host over **WinRM** (HTTP 5985, Basic auth by default). On the Hyper-V host, in an **elevated PowerShell**:

```powershell
Enable-PSRemoting -Force
# Required — the client uses Basic over 5985 (without these: "401 - invalid content type"):
winrm set winrm/config/service/auth '@{Basic="true"}'
winrm set winrm/config/service '@{AllowUnencrypted="true"}'
```

If the connection **times out**, a NIC is probably on the **Public** profile (WinRM's rule only opens on Domain/Private):

```powershell
Get-NetConnectionProfile                       # NetworkCategory : Public ?
Set-NetConnectionProfile -InterfaceAlias "Ethernet" -NetworkCategory Private
```

Scope the WinRM rule to the **Docker host's LAN IP** (container traffic is NAT-ed to it), and verify:

```powershell
Set-NetFirewallRule -Name "WINRM-HTTP-In-TCP" -RemoteAddress 192.168.1.50   # your Docker host
Test-NetConnection <hyperv-host> -Port 5985                                  # from the Docker host
```

Use a **local administrator** in the Deploy form.

> [!WARNING]
> `AllowUnencrypted="true"` sends WinRM payloads (incl. credentials) in clear text. Acceptable on an isolated lab segment scoped to one source IP; otherwise use **HTTPS (5986)** — tick *Use HTTPS* and configure an HTTPS listener with a certificate.

> [!NOTE]
> WinRM streams the 15–20 GB ISO as base64 (slow). **Pre-stage** the original ISO in the host's ISO path so `FindISO` skips the upload.

#### VMware Workstation — prerequisites & gotchas

The VMware Workstation back-end drives a **Windows host** over **WinRM** (same transport as Hyper-V — see the WinRM setup steps above). The container authors a `.vmx`, calls `vmrun.exe` and `vmware-vdiskmanager.exe` to create and start VMs, then injects the remote-kickstart GRUB command over **VNC** (`RemoteDisplay.vnc`). Status: 🧪 experimental.

**Prerequisites on the Windows host:**

- **VMware Workstation 17 / "26H1"** installed. Default path: `C:\Program Files\VMware\VMware Workstation` (older installs may be under `C:\Program Files (x86)\...`). The form's **Install directory** field drives both `vmrun.exe` and `vmware-vdiskmanager.exe` — adjust it if your install is non-standard.
- **WinRM enabled** — follow the same elevated-PowerShell steps as the Hyper-V section.
- A **bridged** virtual network (e.g. `VMnet0`). On hosts with multiple NICs (Wi-Fi, Ethernet, other VMware/Hyper-V virtual adapters) **do not** leave VMnet0 on *Automatic* bridging — open **Virtual Network Editor** and pin VMnet0 to the physical NIC on your deploy LAN. Auto-bridging frequently picks the wrong adapter, which shows up as the installer failing to reach the kickstart server with `curl: (7) … No route to host`.

**Deploy-form fields** (the `ws_*` panel, shown when *Provider = VMware Workstation*): WinRM host / port / user / password, HTTPS + skip-TLS toggles, install directory, VM base directory, ISO directory, virtual network (vmnet), VNC host, VNC base port.

**Two settings that matter most:**

- **VNC host** — must be the host's **LAN IP** (reachable from outside Docker), *not* `localhost` / `127.0.0.1`. The container connects to VMware's VNC listener from a different network namespace. Open the host firewall for the VNC port range (base port **5910**, +1 per VM) **only from the Docker host and your admin workstation** — the console has no password: `New-NetFirewallRule -DisplayName "Workstation VNC" -Direction Inbound -Protocol TCP -LocalPort 5910-5930 -RemoteAddress 192.168.1.50,192.168.1.20 -Action Allow` (Docker host, admin workstation).
- **Kickstart base URL** (`ks_base_url`) — must be reachable **from the bridged VM** (i.e. the Docker host's LAN IP + the web UI port). Allow inbound on that port in the host firewall.

**Black screen in the Workstation GUI (expected behaviour):** VMs are started headless via WMI so they survive the WinRM session — they run in Windows **session 0**, which has no interactive desktop. If you open the VM through *"Open all background virtual machines"* in the Workstation tray, the console window renders **black**. This does not mean the install failed. To watch the real console, point a VNC viewer at `<host-LAN-IP>:5910` (base 5910 + VM index).

<img width="296" height="181" alt="image" src="https://github.com/user-attachments/assets/dfe6ed8c-8f73-4af5-8af3-ef7d875034d0" />

<img width="1498" height="921" alt="image" src="https://github.com/user-attachments/assets/10094904-650a-4aec-9589-b63d73e4ee04" />


#### REST API console — talk to a deployed VSA

On a deployment's **detail page** (`/deploy/{id}`), the header button **Open REST API** opens an interactive REPL against that deployment's primary VSA: pick a method (**GET / POST / PUT / DELETE**), type a path (e.g. `/api/v1/serverInfo`) and an optional JSON body, hit **Send**, and see the status code + pretty-printed response. The button toggles to **Close REST API session**.

- **No credentials to re-enter** — the container authenticates to the VSA using the admin password already baked into the deployment's output config (same source as the wiring).
- **Server-side proxy** — your browser never talks to the VSA directly (it has a self-signed cert and may be on a different network); every call is proxied through the container, which already reaches the VSA.
- **Persistent** — the request/response history is kept in `localStorage` and the session survives closing the modal, reloading the page, and a container restart (it silently re-authenticates).
- **Self-cleaning** — sessions live in memory, expire after 30 min idle, and are dropped automatically when the deployment is removed or deleted.

> ⚠️ This is a power/debug tool: it issues **authenticated** calls against the **live** VSA with **all** HTTP methods (including `DELETE`). Consistent with the app's LAN-only, no-auth model — use with care.

### 🔌 Wiring script (`/craft-api`)

The same wiring as the Deploy page, but **render-only** — for appliances you deployed by hand. Fill a Deploy-style form (pick a topology, ＋ add proxy/HR nodes, enter each node's IP/hostname/pairing code, connection, and the advanced options), click **Generate**, and get the **exact REST call sequence as a runnable PowerShell or curl script** (toggle, copy, download `wire.ps1` / `wire.sh`).

The generated script is genuinely runnable: OAuth token capture, wait-for-session loops, per-host `connectionCertificate` → computed SSH fingerprint → add-host, license install (paste base64 — normalised automatically; the field explains how to produce it), node_exporter / syslog / S3 / HA. It mirrors the live `internal/veeam` client call-for-call (guarded by tests). **Save/load templates** (secrets excluded) are stored in `/data/deploy-presets`.

> Craft API never makes live requests itself — it only generates a script you run yourself. The script is one-shot (no idempotent re-runs); generate it against freshly deployed appliances.

### ⚙️ Settings (`/admin`)

App-wide settings: the **history limit** (max finished ISO jobs *and* deployments kept, default **20**, auto-pruned), updating the bundled `autodeploy.ps1` from GitHub, and language (EN / FR).

---

## Limitations

- 🔐 **Single admin login** — one shared password, no multi-user accounts or roles. Serve it over HTTPS (reverse proxy) for any exposure beyond localhost; the remote-kickstart `/ks/…` route stays unauthenticated by design.
- 🧪 **Deploy:** only **Proxmox VE** and **Hyper-V** are production-validated. vSphere / Nutanix AHV / XCP-ng are implemented but untested on live infrastructure; AHV/XCP-ng can't do remote kickstart (use a pre-customised ISO).
- ⚠️ **Hyper-V/Workstation Pro ISO upload over WinRM is slow** (base64) — pre-stage the ISO so `FindISO` skips the upload.
- ⚠️ **Remote-kickstart keystroke injection is best-effort** — no console feedback over the hypervisor API; the customised-ISO boot mode is the most reliable.
- 🔌 **Craft API scripts are one-shot** — they don't include the live wiring's find-before-add idempotency, so run them against fresh appliances.
- The PS1's hard-coded behaviours (e.g. NTP failure aborts the build) apply unchanged.

## Migrating from autodeploy (PS1)

Already have JSON configs? **⬆️ Import JSON** in the UI — the schema is identical. See [docs/migration-from-ps1.md](docs/migration-from-ps1.md).

## Development

```bash
make vendor    # download htmx / alpine / tailwind into static/
make build     # go build → bin/autodeploy-web
make test      # go test ./...
make image     # docker build
make dev-up    # docker compose up --build
```

## Running without Docker (native VM install)

Docker is the recommended and supported way to run autodeploy-web. If you must
run it directly on a VM or bare server instead — locked-down host, no-Docker
policy, or you want a `systemd`-managed service — there's a complete,
copy-paste, **no-experience-required** walkthrough for both Linux and Windows:

**➡️ [docs/native-vm-install.md](docs/native-vm-install.md)** — install the Go
binary, PowerShell 7, `xorriso`/`rsync`, the `wsl`/`cmd` shims and
`autodeploy.ps1`, then wire it up as a service.

## Acknowledgements

All ISO customisation logic (kickstart, GRUB, MFA, VCSP, license) is done by **[BaptisteTellier/autodeploy](https://github.com/BaptisteTellier/autodeploy)**. This project provides the Docker packaging, web UI, and the Deploy / Craft API layers.

## License

MIT — see [LICENSE](LICENSE).

*Made by Baptiste TELLIER for the Veeam community.*
