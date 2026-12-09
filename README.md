# autodeploy-web

> 🐳 A containerised web UI for deploying Veeam Software Appliances with the **cloud-init configuration disk** (Veeam 13.2+): build the configuration in a guided form, provision a full multi-VM topology on your hypervisor, and wire it over the Veeam REST API. Docker is the only dependency.

[![CI](https://github.com/BaptisteTellier/autodeploy-web/actions/workflows/ci.yml/badge.svg)](https://github.com/BaptisteTellier/autodeploy-web/actions/workflows/ci.yml)
[![GHCR](https://img.shields.io/badge/ghcr.io-autodeploy--web-blue?logo=docker)](https://github.com/BaptisteTellier/autodeploy-web/pkgs/container/autodeploy-web)
[![Veeam](https://img.shields.io/badge/Veeam-13.2-00B336.svg)](https://www.veeam.com/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

---

> [!WARNING]
> **Credential-bearing admin tool — protect access.**
>
> The login is mandatory (see [Security](#security)). Once in, an operator can create builds, download the configuration disks (which hold **secrets**), manage media, and trigger deployments with hypervisor and appliance credentials.
>
> **Do NOT expose this service directly to the internet.** Serve it behind a TLS-terminating reverse proxy (Caddy, Traefik, Nginx) and ideally a VPN — plain HTTP means the session cookie travels unencrypted.

---

## What it does

autodeploy-web bundles three Veeam deployment workflows behind one web UI:

1. **🛠️ Build a configuration disk** — a browser front-end for the [BaptisteTellier/autodeploy](https://github.com/BaptisteTellier/autodeploy) PowerShell script. A guided wizard collects the answers (appliance type, hostname, network, accounts, MFA, extra users with API keys, domain join, NTP, license) and builds a small cloud-init disk (`<hostname>_seed.iso`, a few KB, built in seconds). The VM boots the **stock** Veeam ISO with this disk attached next to it, and installs and configures itself without a prompt — **no PowerShell or WSL on your host**, just Docker.

2. **🚀 Deploy a topology** — provision a whole multi-VM Veeam architecture (VSA + VIA proxies + hardened repositories, optionally HA) onto **Proxmox, Hyper-V, vSphere, VMware Workstation, Nutanix AHV or XCP-ng**, then **wire it over the Veeam REST API** (proxies, repositories, S3, license, syslog, node exporter, HA cluster) — no Terraform, no Packer.

3. **🔌 Craft the REST API** — describe a topology in a form and get the exact, **runnable Veeam REST wiring sequence as PowerShell or curl**. Render-only: copy/paste and run it yourself against appliances you deployed by hand. Same call sequence the Deploy page uses.

> **Veeam before 13.2?** The legacy **patched ISO** method (and its remote-kickstart boot) is still available: answer *before 13.2* to the first question of the wizard. See [docs/legacy.md](docs/legacy.md).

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

**Timezone and /etc/hosts entries in configuration-disk builds (experimental, needs autodeploy.ps1 2.11)** — the wizard and the form now offer **Timezone** and **Extra /etc/hosts entries** for seed builds too, so one configuration works with both install methods.
- The seed writes the timezone as the cloud-init `timezone` key and appends the hosts lines to `/etc/hosts` with cloud-init `write_files`, between autodeploy markers. Both are outside Veeam's documented cloud-init format. Leave them empty to keep the factory values: the seed is then unchanged.
- **Deploy:** for nodes built with the automation account, the host settings timezone now defaults to each build's value, then reads it back and corrects it if cloud-init did not apply it. A timezone picked in the deploy form still replaces it on every node, with a warning when it differs.
- The hosts entries cannot be checked remotely (no Host Management endpoint): use a support bundle.
- **Update both:** seed builds need autodeploy.ps1 **2.11** or later; an older script shows the "too old" banner. Update the script in Settings, or use an image that bundles 2.11.

**Host Management API (Veeam 13.2+)** — autodeploy-web now talks to the appliance's Host Management API (port 10443), from build to day-2 operations. See [Host management](#host-management-veeam-132-configuration-disk-builds).
- **Build:** an optional automation account (`autodeploy-api`, Host Administrator) with an API key valid 1 to 365 days; **Allow reboot and shutdown** adds the `power` scope.
- **Deploy:** timezone and password maximum age are applied after boot, before wiring, and read back. A failure is a warning on the node, never a failed deployment.
- **Operate:** a **Host management** block under each node on the deployment page shows the appliance version, time and NTP, resources, volumes, services, syslog and Node Exporter status, support bundles, hardware report and recent events. Actions: NTP servers and sync, timezone, password maximum age, storage rescan, support bundles and hardware report (create, refresh, download), reboot and shutdown.
- **Keys:** paste a key created in the appliance's Host Management UI when the build key expires or for a node built without it. Pasted keys are checked first, stored encrypted, and can be revoked with **Forget key**. Appliance errors stay inside the block and never log you out.
- **Configuration-disk deployments wait for the appliance:** the Host Management step waits for the service to start, and the wiring installs the build's license over REST before node_exporter when the appliance has not applied it yet.

**Cloud-init configuration disk (Veeam 13.2.0.193+)** — the new default install method, following [autodeploy v2.10](https://github.com/BaptisteTellier/autodeploy):
- The first question of every build is the Veeam version. For 13.2 and later the app builds a **configuration disk** (`<hostname>_seed.iso`, volume `cidata`) instead of rewriting the 15–20 GB Veeam ISO: the build takes seconds and the same **stock** Veeam ISO serves every appliance.
- A guided wizard (*Appliance → System → Network → Accounts → Options → Review*) with the options the cloud-init answer file adds: **install mode** (install, reinstall, configuration only for an OVA), **extra users** with roles, MFA and **API keys**, **domain join** (VSA, one-time password or Kerberos ticket), **temporary passwords**, strict NTP, license.
- **Static IP** matched by MAC address, or (experimental) by interface name when the MAC is unknown.
- **Passwords are hashed** (SHA-512 crypt) in the configuration disk; the app checks them against the Veeam password policy before building.
- **Deploy on every back-end**: the VM gets the stock Veeam ISO and the configuration disk on two CD drives. The installer ISO can be picked from those already on the hypervisor storage, or uploaded once. When the appliance is installed, the deployment **detaches both drives and deletes the configuration disk** from the hypervisor storage.
- The same build can be deployed several times (DHCP builds): the deploy form only warns when its configuration disk is still in use by another deployment.
- Node exporter and syslog, which the answer file cannot set, are applied **after boot over the REST API** from the Deploy page.

**Guided journey** — the UI is organised around *Create → Deploy → Wire*:
- The sidebar groups pages as **Create** (Build media, Deploy, Wiring script), **Inventory** (Deployments, Builds, Media) and **Library** (Licences, Templates). One name per concept: *build*, *built media*, *source ISOs*, *template*, *configuration disk*.
- A first-run checklist on the dashboard, help bubbles on the terms (VSA, VIA, topology, kickstart, wiring), and a **Prepare the host** panel with the WinRM commands for Hyper-V and Workstation.
- **Deploy this** on a finished build opens the deploy form with that build already placed in the right slot.
- The deploy form has a **review panel**: the VMs it will create, the totals, the hypervisor connection test, and the problems that block the launch (wrong media for a slot, the same static IP twice).
- The deployment page shows, per node, how long it has been in its current step, the age of the last log line, the wiring sub-steps live, and marks the browser tab with ✓ / ✗ when the run ends. Logs can be filtered, copied and downloaded.
- A finished deployment shows a **result card**: the appliance address, the admin user and the password behind a **Show** button. A failed one shows a **possible cause** for the known errors (configuration-disk install timeout, refused appliance credentials, IP already in use).
- Browser `alert` / `confirm` pop-ups are replaced by the app's dialogs; uploads show their progress.

**Security** — the login is mandatory, passwords are hashed and saved secrets are encrypted: see the dedicated [Security](#security) section.

---

## Quick start — only requirement: Docker

```bash
# 1. Download the compose file
curl -O https://raw.githubusercontent.com/BaptisteTellier/autodeploy-web/main/docker-compose.yml

# 2. (Optional) drop the stock Veeam ISO into ./data/iso/
#    (or pick one already on the hypervisor storage when you deploy)
mkdir -p ./data/iso && cp /path/to/VeeamSoftwareAppliance_*.iso ./data/iso/

# 3. Start
docker compose up -d

# 4. Open http://localhost:8080
```

> **That's it.** Set the admin password, run the **Build media** wizard, then **Deploy this** on the finished build.

**Optional drop-in files:**

| Folder | What to put there |
|---|---|
| `./data/license/` | Veeam `.lic` file — added to the configuration disk, or installed over REST during Deploy / Wiring script |

Change the host port or build concurrency by copying `.env.example` → `.env`:

| Variable | Default | Description |
|---|---|---|
| `PORT` | `8080` | Host port |
| `WORKER_CONCURRENCY` | `1` | Parallel builds |
| `ADMIN_PASSWORD_HASH` | — | Pre-provision the admin login with a bcrypt hash (skips the first-run setup screen) |
| `ADMIN_PASSWORD` | — | Pre-provision with a plaintext password (hashed at startup, at most 72 bytes; prefer `ADMIN_PASSWORD_HASH`) |

To pull a new version later: `docker compose pull && docker compose up -d`.

---

## Security

autodeploy-web is a **single-operator infrastructure tool**: by design it runs PowerShell, builds bootable media and drives hypervisors. Treat it like the credential-bearing admin console it is.

### Mandatory authentication

- **The login is always on.** On first load you are taken to a one-time **setup** page (`/setup`) to create the admin password; after that you sign in at `/login`. `AUTH_DISABLED` was removed: if it is still set, the app logs a warning and keeps the login, and it refuses to start if it is set with no password configured (`/setup` would then be open to the first visitor).
- **What it protects.** Without a login, anyone who can reach the web UI — or a malicious web page you visit while the app is reachable (a "drive-by" / CSRF) — could upload and run an arbitrary `autodeploy.ps1` (**remote code execution on the server**), start builds and deployments, and read the saved credentials.
- **Sessions.** A signed cookie (`SameSite=Strict`, HMAC-signed with a random secret) that lasts **30 days** and survives restarts. State-changing requests are checked by Go's cross-origin protection, logout is POST-only, and login attempts are serialised with a body size limit.
- **Access is decided from the route the server actually serves**: unknown paths return 404, so a crafted URL cannot reach a page without a session.
- **Security headers** on every response: `X-Frame-Options: DENY`, `Content-Security-Policy: frame-ancestors 'none'`, `Referrer-Policy: same-origin`.
- **Change password** from the profile menu (current password required; every other session is signed out).

### How passwords and secrets are stored

| What | Where | How |
|---|---|---|
| Admin password | `./data/auth.json` (`0600`) | **bcrypt** hash (cost 12) + the random session-signing secret. Never in the image, never leaves the box. |
| Saved hypervisor / Veeam connection passwords | `./data/connections/` | Only if you tick **Save password**. Encrypted with **AES-256-GCM** using `./data/secrets.key` (created on first use), bound to the host and user: a value copied to another connection does not decrypt. Never sent back to the browser. **Forget password** removes it. |
| Deployment passwords (hypervisor, wiring) | memory only | Never written to disk. After a restart, Remove / Retry / Re-wire ask for them again, or use the saved connection. |
| Veeam account passwords in a configuration disk | `./data/output/<id>/<hostname>_seed.iso` | **SHA-512 crypt** hashes, checked against the Veeam password policy before the build. |
| Host management automation user (`autodeploy-api`): password and API key | configuration disk and `./data/output/<id>/job-config.json`; then `./data/hmc-keys/<deployment>/<node>.json` | Drawn fresh at every build, never saved in a template, never shown in a page. Clear text in the build output like the other build secrets below. Once a deployment uses the key it is copied to `hmc-keys/`, encrypted with `secrets.key` and bound to the deployment and node. A pasted key is stored the same way. Only the last 4 characters are ever shown. |
| MFA keys, recovery token, API keys, domain one-time password, license | configuration disk and `./data/configs/*.json`, `./data/output/<id>/job-config.json` | Clear text, because the appliance needs the values themselves. Files `0600`, folders `0700` (tightened at start-up). The job-config snapshot is never listed nor downloadable. |

- **The configuration disk is deleted from the hypervisor storage** once the appliance is installed. The copy under `./data/output/` stays downloadable after login: delete the build when the deployment is done.
- **New build forms get random secrets** (Veeam passwords, MFA keys, recovery token) instead of public examples; building with a known example value needs an explicit confirmation. Secret fields are masked (eye button to show them).
- **Keep `./data` on a protected volume**, and back up `secrets.key` together with `connections/` and `hmc-keys/`.

### Network and threat model

**What it is built for.** One admin, on a LAN. It defends against a host on that LAN that does not know the admin password and can only connect to ports. It does **not** defend against someone who can intercept traffic between other machines (ARP/DHCP spoofing, taking over an IP, sniffing): the web UI and WinRM travel over plain HTTP unless you add TLS. Restrict port 8080 to the admin workstation and the appliance subnet.

- **The `autodeploy.ps1` override (Settings → upload/update) is remote code
  execution by design** — an uploaded script runs on the server for every build.
- **VMware Workstation VNC has no password.** Restrict the host firewall rule for
  the VNC ports to the Docker host and the admin workstation (see below).
- **Hypervisor / VBR TLS.** Connections verify TLS unless you tick *Skip TLS
  verification* (default on for self-signed lab certs). Connections to a freshly
  deployed VSA always skip verification. Hyper-V/Workstation WinRM over HTTP sends
  the Windows password with Basic auth in clear.
- **Host Management API (port 10443).** With *Let autodeploy-web manage these
  appliances*, the server calls each appliance's Host Management API on port
  10443 with a bearer key, without TLS verification (self-signed certificates).
  The key belongs to a Host Administrator: anyone who reads it can change host
  settings, and reboot or shut down the appliance when the key has the `power`
  scope. Deleting a deployment does not revoke its keys; they stay valid on the
  appliance until they expire.
- **Web fonts are self-hosted** (`static/fonts/`, no external CDN), so the UI works
  fully offline / air-gapped.

### Signing everyone out

Changing `ADMIN_PASSWORD` or `ADMIN_PASSWORD_HASH` and restarting invalidates every session. Without an environment password, clear the `"secret"` value in `auth.json` and restart: a new signing secret is generated.

### Headless / air-gapped provisioning

Pre-set the password with `ADMIN_PASSWORD_HASH` (a bcrypt hash — generate with
`docker run --rm httpd:alpine htpasswd -nbBC 12 x 'yourpassword' | cut -d: -f2`) or,
less securely, `ADMIN_PASSWORD` (plaintext, hashed at startup). Either skips the
setup screen.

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

- **Configuration disk build** is delegated to **[`autodeploy`](https://github.com/BaptisteTellier/autodeploy)** — the PowerShell script is the authoritative source of all build logic (answer files, validation, password hashing). The Go server just renders the form, writes the JSON config, and spawns `pwsh autodeploy.ps1`, streaming its output to the browser over SSE. A tiny `/usr/local/bin/wsl` shim forwards the script's `wsl xorriso …` calls to the native `xorriso`. The PS1 is **never modified**, and the form's JSON export is **100 % compatible** with running the script directly on Windows.
- **Deploy & Craft API** are pure-Go: the hypervisor drivers (`internal/hypervisor`) and the Veeam REST client (`internal/veeam`) + wiring orchestration (`internal/wiring`) talk directly to your infrastructure — no PowerShell involved.
- **Auto-updated** — a daily workflow watches for new releases of `autodeploy.ps1` and opens a bump PR, which rebuilds the image automatically.

### Persistence — one bind mount

Everything lives under a single `./data:/data` mount, so all state survives a container recreate / image upgrade:

| Path under `./data/` | Purpose |
|---|---|
| `iso/` | **Source ISOs** — the stock Veeam ISO (15–20 GB), uploaded to the hypervisor when it is not there yet |
| `output/` | **Built media**: configuration disks (`<hostname>_seed.iso`) and per-build files, downloadable after login |
| `license/` | Veeam `.lic` files |
| `configs/` | Saved ISO-build JSON presets (drop PS1-compatible JSONs here too) |
| `deploy-presets/` | Saved Deploy / Craft templates |
| `connections/` | Saved hypervisor and Veeam connections (passwords only if you tick *Save password*, encrypted) |
| `secrets.key` | Key that encrypts the saved passwords and Host Management keys (created on first use; back it up with `connections/` and `hmc-keys/`) |
| `hmc-keys/` | Host Management API keys per deployment node, encrypted |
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

### 🧙 Build media — guided wizard (`/wizard`)

A **guided, step-by-step** form with inline help on every field. The first question is the Veeam version: 13.2 and later builds a configuration disk.

- **Appliance** — type (VSA, VIA proxy, VIA iSCSI, hardened repository) and install mode (install, reinstall, configuration only).
- **System** — hostname and, for a VSA, domain join.
- **Network** — DHCP, or a static IP matched by MAC address (or interface name).
- **Accounts** — veeamadmin and veeamso with **password generators**, policy validation, **MFA** keys, recovery token, temporary passwords.
- **Options** — NTP, license, High Availability, single disk, and **additional users** (roles, MFA, API keys).
- **Review** — saves the answers as a template (optional) and starts the build.

**All fields** (`/new`, *Expert*) shows the same configuration on one page, with **Import / Export JSON** that round-trips with the PowerShell script.

### 📁 Source ISOs (`/media/workspace`)

**Upload the stock Veeam ISO** into `./data/iso` (with a progress percentage) and see what is present. For a 15–20 GB ISO, copying it into `./data/iso` on the host is faster than a browser upload. You can also skip it and pick an ISO already on the hypervisor storage when you deploy.

### 📦 Built media (`/media/output`)

One folder per build, listed with its appliance type, hostname and network, and a **Deploy this** button. Download the configuration disk and the build files through the authenticated `/media/output/<jobid>/<filename>/content` route.

### 🔑 Licenses (`/media/license`)

Upload and manage Veeam `.lic` files. They're added to a configuration disk at build time, or picked from a dropdown for **license install over REST** during Deploy and Craft API.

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

**Hypervisor support** (a dropdown selects the back-end; the configuration disk works on all of them):

| Back-end | Status |
|---|---|
| **Proxmox VE** | ✅ validated |
| **Microsoft Hyper-V** (WinRM) | ✅ validated |
| **VMware vSphere / vCenter** | ✅ validated |
| **VMware Workstation** (WinRM + vmrun) | ✅ validated |
| **Nutanix AHV** | 🧪 experimental |
| **XCP-ng** | 🧪 experimental |

> The experimental back-ends implement the full lifecycle but haven't been validated on real infrastructure.

**Flow:**
1. **Pick a topology** — VSA · VSA+Proxy · VSA+HR · VSA+Proxy+HR · VSA-HA+HR · VSA-HA+Proxy+HR. Click **＋** on any VIA slot to add more proxy/HR nodes.
2. **Connection** — hypervisor host/credentials, typed in the form or picked from a **saved connection** (nothing is stored unless you save one). **Connect** checks them and fills the dropdowns (nodes, datastores, networks, switches, ISO storage) on Proxmox, vSphere, Hyper-V and Workstation. VMs are created UEFI/OVMF (Secure Boot off for the unsigned ISO), with role-derived disks (VSA 2×256 GiB, VIA 2×128 GiB; single-disk 1×128 GiB) and editable CPU/RAM.
3. **Per-node build** — choose which build each VM uses; a summary card verifies the plan. Each node needs a distinct fixed IP (or DHCP) — the form blocks launch on duplicate IPs.
4. **Installer ISO** — pick the stock Veeam ISO already on the hypervisor storage, or let the app upload it once. Each VM gets it plus its configuration disk on two CD drives, boots, installs and configures itself. When it is done, the drives are detached and the configuration disk is deleted.
5. **Post-boot wiring (Veeam REST)** — registers every proxy & hardened repo, installs the license, and builds the HA cluster, waiting for each node to answer; bounded by a configurable timeout. VSA credentials come from the chosen build.

The **review panel** next to the form lists the VMs to create, the totals, the connection status and the problems found. Blocking problems (media of the wrong type for a slot, a static IP used twice, no media chosen) disable **Launch**; the others are warnings.

**Pre-flight checks** warn before launch when the build and options don't match (e.g. a VSA build without HA on an HA topology, wiring that would run unlicensed, a configuration disk still in use by another deployment).

**Advanced options & behaviour:**

| Feature | Behaviour |
|---|---|
| **Configuration disk** | Stock Veeam ISO + `<hostname>_seed.iso` on two CD drives; detached and deleted from the hypervisor storage once the appliance is installed. |
| **Static IP vs DHCP** | Fixed IP from the build. DHCP → IP resolved from the guest agent before wiring. |
| **Post-boot wiring** | Registers proxies & hardened repos over REST (`:9419`), waits per node, bounded timeout, re-auths on token expiry, parallelised across nodes. |
| **"Customize & Wire" options** | Syslog, node_exporter and the S3 repository are applied **only** when ticked — the state is read server-side. They are skipped on add-to-existing deploys, since they are global VBR settings. |
| **License install (REST)** | Installs a `/data/license/*.lic` after boot; warns if a license is already in the build. |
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

The VMware Workstation back-end drives a **Windows host** over **WinRM** (same transport as Hyper-V — see the WinRM setup steps above). The container authors a `.vmx`, calls `vmrun.exe` and `vmware-vdiskmanager.exe` to create and start VMs. The VM console is exposed over **VNC** (`RemoteDisplay.vnc`).

**Prerequisites on the Windows host:**

- **VMware Workstation 17 / "26H1"** installed. Default path: `C:\Program Files\VMware\VMware Workstation` (older installs may be under `C:\Program Files (x86)\...`). The form's **Install directory** field drives both `vmrun.exe` and `vmware-vdiskmanager.exe` — adjust it if your install is non-standard.
- **WinRM enabled** — follow the same elevated-PowerShell steps as the Hyper-V section.
- A **bridged** virtual network (e.g. `VMnet0`). On hosts with multiple NICs (Wi-Fi, Ethernet, other VMware/Hyper-V virtual adapters) **do not** leave VMnet0 on *Automatic* bridging — open **Virtual Network Editor** and pin VMnet0 to the physical NIC on your deploy LAN. Auto-bridging frequently picks the wrong adapter.

**Deploy-form fields** (the `ws_*` panel, shown when *Provider = VMware Workstation*): WinRM host / port / user / password, HTTPS + skip-TLS toggles, install directory, VM base directory, ISO directory, virtual network (vmnet), VNC host, VNC base port.

**Two settings that matter most:**

- **VNC host** — must be the host's **LAN IP** (reachable from outside Docker), *not* `localhost` / `127.0.0.1`. The container connects to VMware's VNC listener from a different network namespace. Open the host firewall for the VNC port range (base port **5910**, +1 per VM) **only from the Docker host and your admin workstation** — the console has no password: `New-NetFirewallRule -DisplayName "Workstation VNC" -Direction Inbound -Protocol TCP -LocalPort 5910-5930 -RemoteAddress 192.168.1.50,192.168.1.20 -Action Allow` (Docker host, admin workstation).

**Black screen in the Workstation GUI (expected behaviour):** VMs are started headless via WMI so they survive the WinRM session — they run in Windows **session 0**, which has no interactive desktop. If you open the VM through *"Open all background virtual machines"* in the Workstation tray, the console window renders **black**. This does not mean the install failed. To watch the real console, point a VNC viewer at `<host-LAN-IP>:5910` (base 5910 + VM index).

<img width="296" height="181" alt="image" src="https://github.com/user-attachments/assets/dfe6ed8c-8f73-4af5-8af3-ef7d875034d0" />

<img width="1498" height="921" alt="image" src="https://github.com/user-attachments/assets/10094904-650a-4aec-9589-b63d73e4ee04" />

#### REST API console — talk to a deployed VSA

On a deployment's **detail page** (`/deploy/{id}`), the header button **Open REST API** opens an interactive REPL against that deployment's primary VSA: pick a method (**GET / POST / PUT / DELETE**), type a path (e.g. `/api/v1/serverInfo`) and an optional JSON body, hit **Send**, and see the status code + pretty-printed response. The button toggles to **Close REST API session**.

- **No credentials to re-enter** — the container authenticates to the VSA using the admin password already baked into the deployment's output config (same source as the wiring).
- **Server-side proxy** — your browser never talks to the VSA directly (it has a self-signed cert and may be on a different network); every call is proxied through the container, which already reaches the VSA.
- **Persistent** — the request/response history is kept in `localStorage` and the session survives closing the modal, reloading the page, and a container restart (it silently re-authenticates).
- **Self-cleaning** — sessions live in memory, expire after 30 min idle, and are dropped automatically when the deployment is removed or deleted.

> ⚠️ This is a power/debug tool: it issues **authenticated** calls against the **live** VSA with **all** HTTP methods (including `DELETE`). Use with care.

#### Host management (Veeam 13.2+, configuration-disk builds)

Veeam 13.2 appliances serve a **Host Management API** on port 10443. autodeploy-web uses it in three places:

1. **Build.** Tick **Let autodeploy-web manage these appliances** (form: seed options; wizard: *Options → Host management*). The build adds a Host Administrator named `autodeploy-api` with an API key valid 1 to 365 days (30 by default). A new key and password are drawn at every build; templates keep only the choice. **Allow reboot and shutdown** adds the `power` scope. This option is experimental: check on your appliance that the key works on first boot.
2. **Deploy.** When a selected build has the option, the deploy form shows **Host settings applied after boot**: timezone and password maximum age (-1 = never, or 1 to 365 days; it applies to every account of the appliance). They are applied after the appliance is configured and before wiring, and read back. A failure is a warning on the node; it never fails the deployment.
3. **Operate.** On the deployment page, each node built with the option has a **Host management** block. Opening it reads the appliance: version, time and NTP (with a note when the servers differ from the build), resources, volumes, password maximum age, syslog and Node Exporter status, services, support bundles, hardware report and recent events. Actions: NTP servers and sync, timezone, password maximum age, storage rescan, support bundle (created without the configuration database; refresh, download, delete), hardware report (create, refresh, download), and reboot or shutdown when the key allows it. Password maximum age, reboot and shutdown ask you to type the node's hostname.

**Keys.** The block uses the build's key. When it expires, or for a node built without the option, create a key in the appliance's Host Management UI (**API keys**) and paste it in the block: it is checked before it is saved. **Forget key** revokes a pasted key on the appliance and deletes it. Each action and key change writes one line to the deployment log.

### 🔌 Wiring script (`/craft-api`)

The same wiring as the Deploy page, but **render-only** — for appliances you deployed by hand. Fill a Deploy-style form (pick a topology, ＋ add proxy/HR nodes, enter each node's IP/hostname/pairing code, connection, and the advanced options), click **Generate**, and get the **exact REST call sequence as a runnable PowerShell or curl script** (toggle, copy, download `wire.ps1` / `wire.sh`).

The generated script is genuinely runnable: OAuth token capture, wait-for-session loops, per-host `connectionCertificate` → computed SSH fingerprint → add-host, license install (paste base64 — normalised automatically; the field explains how to produce it), node_exporter / syslog / S3 / HA. It mirrors the live `internal/veeam` client call-for-call (guarded by tests). **Save/load templates** (secrets excluded) are stored in `/data/deploy-presets`.

> Craft API never makes live requests itself — it only generates a script you run yourself. The script is one-shot (no idempotent re-runs); generate it against freshly deployed appliances.

### ⚙️ Settings (`/admin`)

App-wide settings: the **history limit** (max finished ISO jobs *and* deployments kept, default **20**, auto-pruned), updating the bundled `autodeploy.ps1` from GitHub, and language (EN / FR).

## Limitations

- 🔐 **Single admin login** — one shared password, no multi-user accounts or roles. Serve it over HTTPS (reverse proxy) for any exposure beyond localhost.
- 🧪 **Deploy:** Nutanix AHV and XCP-ng are implemented but untested on live infrastructure.
- ⚠️ **Hyper-V / Workstation ISO upload over WinRM is slow** (base64) — pre-stage the ISO so `FindISO` skips the upload.
- 🔌 **Craft API scripts are one-shot** — they don't include the live wiring's find-before-add idempotency, so run them against fresh appliances.
- The configuration disk needs **Veeam 13.2.0.193 or later**; for older builds use the [legacy patched ISO](docs/legacy.md).
- The PS1's hard-coded behaviours (e.g. NTP failure aborts the configuration when strict NTP is on) apply unchanged.

## Legacy mode (Veeam before 13.2)

The patched ISO method, the remote-kickstart boot and the kickstart server (`/ks/…`) are still available for older Veeam builds: see **[docs/legacy.md](docs/legacy.md)**.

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

All configuration-disk and ISO build logic is done by **[BaptisteTellier/autodeploy](https://github.com/BaptisteTellier/autodeploy)**. This project provides the Docker packaging, web UI, and the Deploy / Wiring script layers.

## License

MIT — see [LICENSE](LICENSE).

*Made by Baptiste TELLIER for the Veeam community.*
