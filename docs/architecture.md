# Architecture

`autodeploy-web` is a thin web layer around the existing PowerShell tool
[BaptisteTellier/autodeploy](https://github.com/BaptisteTellier/autodeploy).
It does **not** re-implement any of the kickstart / GRUB / xorriso logic —
it generates a JSON file and runs the PS1 against it.

## Container layout

```
debian:bookworm-slim  (+ PowerShell 7.4 from the official GitHub tarball)
  ├── /usr/local/bin/autodeploy-web      Go binary (HTTP server + worker)
  ├── /usr/bin/pwsh                      PowerShell 7 (symlink to /opt/microsoft/powershell/7)
  ├── /usr/local/bin/wsl                 shim: `wsl <cmd>` → `<cmd>`  (fallback since autodeploy v2.8 — script calls xorriso natively)
  ├── /usr/local/bin/cmd                 shim: `cmd /c <cmd>` → bash  (fallback, same as above)
  ├── /opt/autodeploy/                   pinned clone of upstream repo
  │     ├── autodeploy.ps1
  │     └── powershell/
  └── /data/                             volume(s) — mount the whole /data
        ├── iso/            source ISOs
        ├── output/         generated ISOs + per-job .cfg/kickstart files
        ├── license/        .lic files
        ├── configs/        saved ISO-form presets
        ├── deploy-presets/ saved Deploy topologies
        ├── craft-presets/  saved Craft-API topologies
        ├── connections/    saved hypervisor / Veeam connections (mode 0600)
        ├── secrets.key     AES-256 key that seals saved passwords (mode 0600)
        ├── work/           transient build staging (cleared on start)
        ├── jobs.db         ISO-build job history (SQLite)
        ├── deployments.db  deployment history (SQLite)
        ├── settings.json   app settings (history limit, language, ...)
        └── auth.json       bcrypt password hash + session secret (mode 0600)
```

> We deliberately do **not** use `mcr.microsoft.com/powershell`: MCR's
> anonymous-pull token endpoint rate-limits CI runners and broke builds. The
> runtime is plain Debian with the PowerShell release tarball unpacked on top.

## Request flow (POST /jobs)

```
browser POST /jobs (form)
       │
       ▼
handlers.handleCreateJob
  │  configFromForm  ────▶ config.Config (Go struct)
  │  config.Validate ────▶ ValidationErrors? → re-render form
  │  jobManager.Submit
  │         │
  │         ▼
  │  job persisted to jobs.db;  config written under /data/work/<id>/
  │         │
  │         ▼  (goroutine, semaphore-gated)
  │  runner.Run
  │     ├── stage autodeploy.ps1 + companion folders into /data/iso/
  │     ├── exec.CommandContext("pwsh", "-File", ..., "-ConfigFile", ...)
  │     ├── stream stdout/stderr → job.AppendLine (scrubbed)
  │     └── move output ISO to /data/output/
       │
       ▼
303 redirect → /jobs/<id>
       │
       ▼
browser opens SSE /jobs/<id>/stream → live log
browser fetches /jobs/<id>/download → ISO (http.ServeContent, sendfile)
```

## Concurrency model

- One job runner per goroutine, gated by a buffered channel sized at
  `WORKER_CONCURRENCY` (default 1).
- Subscribers (SSE clients) receive lines via non-blocking sends — slow
  consumers drop lines rather than stalling the runner.
- **Job and deployment history is persisted to SQLite** (`jobs.db`,
  `deployments.db`, via the pure-Go `modernc.org/sqlite` driver — no cgo). The
  history survives restarts and is pruned to the configured limit. Live log
  buffers for an *in-flight* job are in memory, so a restart mid-build ends that
  build; completed jobs and their output files remain.
- Saved presets and settings on disk survive.

## Why we don't port the PS1 logic to Go

1. The PS1 is the authoritative source of behaviour. Re-implementing it
   means two sources of truth that drift apart.
2. Every release of `autodeploy.ps1` is automatically wrapped by the
   release-watcher workflow — zero porting effort.
3. The PS1 already deals with Veeam-specific quirks (build differences,
   GRUB regex, init wizard timing) that we'd otherwise reverse-engineer.

## Security notes

- **Single-admin authentication is always on.** A bcrypt-hashed password
  and a random HMAC secret live in `/data/auth.json` (mode 0600); sessions are
  stateless signed cookies (`SameSite=Strict`, 30-day absolute lifetime). When
  `ADMIN_PASSWORD` / `ADMIN_PASSWORD_HASH` is set, the signing key is derived from
  the secret and that value, so changing it signs every session out.
- **Saved connections.** `internal/deploy/connections.go` keeps the identity
  fields of a hypervisor or Veeam connection (an allow-list per provider) in
  `/data/connections/<name>.json`. A password is stored only when the user ticks
  *Save password*: `internal/secretbox` seals it with AES-256-GCM and
  `/data/secrets.key` (created on first use, 0600), with the provider, field,
  host and user as additional data. No route returns it: the server fills an
  empty password field itself (`fillSavedSecrets`) when the request names the
  connection and still targets the same host and user, so an edited URL or user
  never receives it. Losing `secrets.key` only loses the saved passwords.
- **Request gate.** Every request goes through: log, recover, `pathGuard` (400 on
  encoded `/`, `\`, NUL or dot segments), security headers (`no-store`,
  `nosniff`, `DENY`, `frame-ancestors 'none'`, `Referrer-Policy: same-origin`), Go's
  `http.CrossOriginProtection` (`Sec-Fetch-Site`, else `Origin` vs `Host`), then
  `requireAuth`, which decides from the route pattern the mux will actually serve.
  Only exact public patterns skip the session check; unknown paths return 404.
- **One route is intentionally unauthenticated:** `GET /ks/<output-id>/<file>.cfg`.
  A netbooting appliance (Anaconda `inst.ks=`) cannot sign in. The `.cfg` holds
  clear-text secrets, so it is only served while a remote-kickstart deployment of
  that output is pending/running, for 15 minutes after it succeeds, or for
  15 minutes after an admin opens it by hand. It never serves the config snapshot.
- Passwords / MFA secrets pass through the PS1 unmodified. The Go runner
  scrubs them from captured log lines (by value, then by regex) before they
  reach SSE or the log buffer.
- Values interpolated into PowerShell single-quoted literals are escaped
  (`psLit`) to prevent command injection via config fields.
- Saved presets and job configs are unencrypted JSON on disk — treat `/data`
  as sensitive (it holds credentials baked for the appliance).
- The container needs no special privileges. xorriso runs in user space
  on the mounted volumes.
