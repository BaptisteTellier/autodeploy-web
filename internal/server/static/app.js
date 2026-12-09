// app.js — small Alpine.js component + form helpers for autodeploy-web.
//
// All helpers run client-side so password / MFA / GUID generation never round-
// trips to the server (and is never logged).

// chipClass maps a state token to a status-chip CSS class. Twin of the Go
// template helper of the same name (embed.go) — keep both in sync so SSE live
// updates recolour badges consistently. State tokens are NOT translated.
window.chipClass = function (state) {
  switch (state) {
    case 'done': case 'ready': case 'success':
      return 'ad-chip-done';
    case 'running': case 'installing': case 'configuring': case 'cleaning':
    case 'uploading': case 'wiring': case 'booting': case 'creating':
      return 'ad-chip-running';
    case 'failed': case 'error': case 'vm-kept':
      return 'ad-chip-failed';
    default:
      return 'ad-chip-pending';
  }
};

// Session-expiry handling: a 401 from the auth middleware bounces to /login.
// Covers fetch() (search, presets, console, deletes) and htmx requests. Other
// endpoints never return 401, so treating 401 as "session expired" is safe.
(function () {
  const origFetch = window.fetch;
  window.fetch = function (...args) {
    return origFetch.apply(this, args).then((res) => {
      if (res.status === 401) window.location.href = '/login';
      return res;
    });
  };
  document.addEventListener('htmx:beforeOnLoad', function (e) {
    const xhr = e.detail && e.detail.xhr;
    if (xhr && xhr.status === 401) {
      window.location.href = xhr.getResponseHeader('HX-Redirect') || '/login';
    }
  });
})();

function formApp() {
  return {
    // Mirror of the server-side Config struct (only the fields we react to).
    cfg: {
      ApplianceType: document.querySelector('[name=ApplianceType]')?.value || 'VSA',
      NodeExporter: document.querySelector('[name=NodeExporter]')?.checked || false,
      VeeamAdminPassword: document.querySelector('[name="VeeamAdminPassword"]')?.value || '',
      VeeamSoPassword: document.querySelector('[name="VeeamSoPassword"]')?.value || '',
    },

    genPassword() { return genCompliantPassword(); },
    genBase32(n)  { return genBase32(n); },
    genGUID()     { return genGUID(); },

    async savePreset() {
      const name = document.getElementById('preset_name').value.trim();
      if (!name) { adwAlert(adwMsg('nameRequired')); return; }
      const form = document.getElementById('config-form');
      const fd = new FormData(form);
      fd.set('preset_name', name);
      const res = await fetch('/configs', { method: 'POST', body: fd });
      if (res.ok) {
        location.href = '/new?preset=' + encodeURIComponent(name);
      } else {
        adwAlert(adwMsg('saveFailed') + ' ' + (await res.text()));
      }
    },

    async deletePreset() {
      const sel = document.getElementById('preset_select');
      const name = sel ? sel.value : '';
      if (!name) { adwAlert(adwMsg('selectFirst')); return; }
      if (!(await adwConfirm(adwMsg('deleteNamed').replace('{name}', name), { danger: true }))) return;
      const res = await fetch('/configs/' + encodeURIComponent(name), { method: 'DELETE' });
      if (res.ok) {
        location.href = '/new'; // reload without the deleted ?preset=
      } else {
        adwAlert(adwMsg('deleteFailed') + ' ' + (await res.text()));
      }
    },

    exportJSON() {
      const form = document.getElementById('config-form');
      const fd = new FormData(form);
      const obj = formToConfigJSON(fd);
      const blob = new Blob([JSON.stringify(obj, null, 2)], { type: 'application/json' });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      const host = (obj.Hostname || 'autodeploy').replace(/[^a-z0-9_-]+/gi, '_');
      a.download = `${host}.json`;
      document.body.appendChild(a); a.click(); a.remove();
    },

    async importJSON(ev) {
      const file = ev.target.files[0];
      if (!file) return;
      try {
        const text = await file.text();
        const data = JSON.parse(text);
        applyConfigToForm(data);
      } catch (e) {
        adwAlert(adwMsg('invalidJSON') + ' ' + e.message);
      }
    },
  };
}

// --- Sortable tables ---------------------------------------------------------
// Click-to-sort headers for any <table class="sortable">, project-wide. A header
// cell is skipped when it is empty (e.g. a checkbox column) or carries
// data-nosort (e.g. an actions column). A body cell may set data-sort-value to
// override its sort key (e.g. a Unix epoch behind a "15:04:05" timestamp, or raw
// bytes behind a human-readable size); otherwise the visible text is used.
// A column sorts numerically when every value is a number, else alphabetically.
function initSortableTables(root) {
  (root || document).querySelectorAll('table.sortable').forEach(function (table) {
    const head = table.tHead;
    if (!head || !head.rows.length) return;
    const headers = Array.from(head.rows[0].cells);

    headers.forEach(function (th, col) {
      if (th.hasAttribute('data-nosort') || th.textContent.trim() === '') return;
      th.classList.add('cursor-pointer', 'select-none');
      const arrow = document.createElement('span');
      arrow.className = 'sort-arrow text-slate-300 ml-1';
      arrow.textContent = '↕';
      th.appendChild(arrow);

      th.addEventListener('click', function () {
        const body = table.tBodies[0];
        if (!body) return;
        // Sorting reveals everything first, so a collapsed table sorts its full set.
        if (table._expandRows) table._expandRows();
        // Rows marked data-nosort (e.g. a "show previous" toggle row) are pinned
        // to the top and excluded from sorting.
        const allRows = Array.from(body.rows);
        const pinned = allRows.filter(function (r) { return r.hasAttribute('data-nosort'); });
        const rows = allRows.filter(function (r) { return !r.hasAttribute('data-nosort'); });
        const asc = th.getAttribute('data-dir') !== 'asc';

        // Reset the indicators on the other headers.
        headers.forEach(function (other) {
          if (other === th) return;
          other.removeAttribute('data-dir');
          const a = other.querySelector('.sort-arrow');
          if (a) { a.textContent = '↕'; a.className = 'sort-arrow text-slate-300 ml-1'; }
        });
        th.setAttribute('data-dir', asc ? 'asc' : 'desc');
        arrow.textContent = asc ? '▲' : '▼';
        arrow.className = 'sort-arrow text-slate-500 ml-1';

        const keyOf = function (row) {
          const cell = row.cells[col];
          if (!cell) return '';
          const dv = cell.getAttribute('data-sort-value');
          return (dv !== null ? dv : cell.textContent).trim();
        };
        const numeric = rows.every(function (r) {
          const v = keyOf(r);
          return v === '' || /^-?\d+(\.\d+)?$/.test(v);
        });
        rows.sort(function (a, b) {
          const x = keyOf(a), y = keyOf(b);
          if (numeric) {
            const nx = parseFloat(x) || 0, ny = parseFloat(y) || 0;
            return asc ? nx - ny : ny - nx;
          }
          return asc ? x.localeCompare(y) : y.localeCompare(x);
        });
        pinned.forEach(function (r) { body.appendChild(r); });
        rows.forEach(function (r) { body.appendChild(r); });
      });
    });
  });
}

// Collapsible tables: for any <table data-collapse="N">, show only the N most
// recent data rows and pin a "show previous" toggle row on top (arrow points up).
// The toggle row is data-nosort so initSortableTables keeps it pinned; sorting
// auto-expands via table._expandRows. Labels come from data-collapse-more /
// data-collapse-less (already localized server-side).
function initCollapsibleTables(root) {
  (root || document).querySelectorAll('table[data-collapse]').forEach(function (table) {
    const body = table.tBodies[0];
    if (!body) return;
    const n = parseInt(table.getAttribute('data-collapse'), 10) || 3;
    const dataRows = Array.from(body.rows).filter(function (r) { return !r.hasAttribute('data-nosort'); });
    if (dataRows.length <= n) return;
    const cols = (table.tHead && table.tHead.rows[0]) ? table.tHead.rows[0].cells.length : 1;
    const moreLabel = table.getAttribute('data-collapse-more') || 'Show previous';
    const lessLabel = table.getAttribute('data-collapse-less') || 'Show less';
    const hidden = dataRows.slice(n);

    const toggle = document.createElement('tr');
    toggle.setAttribute('data-nosort', '');
    const td = document.createElement('td');
    td.setAttribute('colspan', cols);
    td.style.cssText = 'cursor:pointer;text-align:center;color:var(--muted);font-size:12px;padding:7px;user-select:none;';
    const icon = document.createElement('span');
    icon.className = 'mi';
    icon.style.cssText = 'font-size:16px;vertical-align:middle;';
    icon.textContent = 'keyboard_arrow_up';
    const label = document.createElement('span');
    td.appendChild(icon);
    td.appendChild(label);
    toggle.appendChild(td);

    let expanded = false;
    function render() {
      hidden.forEach(function (r) { r.style.display = expanded ? '' : 'none'; });
      label.textContent = ' ' + (expanded ? lessLabel : moreLabel + ' (' + hidden.length + ')');
    }
    table._expandRows = function () { if (!expanded) { expanded = true; render(); } };
    td.addEventListener('click', function () { expanded = !expanded; render(); });
    body.insertBefore(toggle, body.firstChild);
    render();
  });
}

document.addEventListener('DOMContentLoaded', function () { initSortableTables(); initCollapsibleTables(); initBase32Inputs(); });

// --- Shared dialogs -----------------------------------------------------------
// adwConfirm and adwAlert replace the browser's confirm() / alert(): a <dialog>
// styled like the app, keyboard friendly (Esc cancels, focus on the safe
// button). Both return a Promise; adwConfirm resolves to true or false.
function adwDialog(message, opts) {
  opts = opts || {};
  const M = window.ADW_MSG || {};
  return new Promise(function (resolve) {
    const dlg = document.createElement('dialog');
    dlg.className = 'adw-dialog';
    dlg.setAttribute('aria-modal', 'true');
    dlg.style.cssText = 'border:1px solid var(--bd,#DFE3E6);border-radius:12px;padding:20px 22px;max-width:32rem;width:calc(100% - 32px);box-shadow:0 24px 60px rgba(0,0,0,.35);color:var(--ink,#1F2229);';
    const p = document.createElement('div');
    p.style.cssText = 'font-size:14px;line-height:1.5;white-space:pre-line;';
    p.textContent = message;
    dlg.appendChild(p);
    if (opts.items && opts.items.length) {
      const ul = document.createElement('ul');
      ul.style.cssText = 'margin:10px 0 0 18px;list-style:disc;font-family:var(--font-mono,monospace);font-size:12px;max-height:12rem;overflow:auto;';
      opts.items.forEach(function (it) { const li = document.createElement('li'); li.textContent = it; ul.appendChild(li); });
      dlg.appendChild(ul);
    }
    const row = document.createElement('div');
    row.style.cssText = 'display:flex;justify-content:flex-end;gap:8px;margin-top:18px;';
    let cancel = null;
    if (opts.confirm) {
      cancel = document.createElement('button');
      cancel.type = 'button';
      cancel.className = 'ad-btn ad-btn-secondary';
      cancel.textContent = opts.cancelLabel || M.cancel || 'Cancel';
      cancel.onclick = function () { dlg.close('cancel'); };
      row.appendChild(cancel);
    }
    const ok = document.createElement('button');
    ok.type = 'button';
    ok.className = 'ad-btn ' + (opts.danger ? 'ad-btn-red' : 'ad-btn-primary');
    ok.textContent = opts.okLabel || (opts.confirm ? (M.confirm || 'Confirm') : (M.ok || 'OK'));
    ok.onclick = function () { dlg.close('ok'); };
    row.appendChild(ok);
    dlg.appendChild(row);
    dlg.addEventListener('close', function () {
      const v = dlg.returnValue === 'ok';
      dlg.remove();
      resolve(v);
    });
    document.body.appendChild(dlg);
    dlg.showModal();
    (cancel || ok).focus();
  });
}
window.adwConfirm = function (message, opts) { return adwDialog(message, Object.assign({}, opts, { confirm: true })); };
window.adwAlert = function (message, opts) { return adwDialog(message, opts); };
// adwMsg reads a translated text set by layout.html (window.ADW_MSG).
window.adwMsg = function (key) { return (window.ADW_MSG || {})[key] || key; };

// --- Method switch guard ------------------------------------------------------
// The method cards of the wizard and the expert form are links that reload the
// page with the other method's defaults. Before leaving, list the fields whose
// value changed since the page loaded and ask for a confirmation.
function formValues(form) {
  const out = {};
  if (!form) return out;
  Array.from(form.elements).forEach(function (el) {
    if (!el.name || el.name === 'install_method' || el.type === 'button' || el.type === 'submit') return;
    if (el.type === 'radio' && !el.checked) return;
    out[el.name] = (el.type === 'checkbox') ? String(el.checked) : String(el.value);
  });
  return out;
}
function methodForm() { return document.getElementById('wizard-form') || document.getElementById('config-form'); }
document.addEventListener('alpine:initialized', function () {
  // Alpine and the page scripts fill some fields on init: take the snapshot after.
  setTimeout(function () { window.__adwInitialValues = formValues(methodForm()); }, 400);
});
document.addEventListener('click', function (ev) {
  const a = ev.target.closest && ev.target.closest('a[data-method]');
  if (!a || a.getAttribute('aria-current') === 'true' || !window.__adwInitialValues) return;
  const before = window.__adwInitialValues, now = formValues(methodForm());
  const changed = Object.keys(now).filter(function (k) { return (before[k] || '') !== now[k]; });
  if (!changed.length) return;
  ev.preventDefault();
  adwConfirm((window.ADW_MSG || {}).methodSwitch || 'Switching method discards these edits:', { items: changed })
    .then(function (yes) { if (yes) location.href = a.href; });
});

// --- Deploy templates --------------------------------------------------------
// Save the current deploy form as a named template (a non-secret FormSnapshot),
// load via the dropdown (?preset=), or delete the selected one. Mirrors the ISO
// preset toolbar but posts the live form so the server builds the snapshot.
async function deploySaveTemplate() {
  const el = document.getElementById('deploy_preset_name');
  const name = (el ? el.value : '').trim();
  if (!name) { adwAlert(adwMsg('nameRequired')); return; }
  const form = document.getElementById('deploy-form');
  if (!form) return;
  const fd = new FormData(form);
  fd.set('preset_name', name);
  const res = await fetch('/deploy/presets', { method: 'POST', body: fd });
  if (res.ok) { location.href = '/deploy?preset=' + encodeURIComponent(name); }
  else { adwAlert(adwMsg('saveFailed') + ' ' + (await res.text())); }
}

async function deployDeleteTemplate() {
  const sel = document.getElementById('deploy_preset_select');
  const name = sel ? sel.value : '';
  if (!name) { adwAlert(adwMsg('selectFirst')); return; }
  if (!(await adwConfirm(adwMsg('deleteNamed').replace('{name}', name), { danger: true }))) return;
  const res = await fetch('/deploy/presets/' + encodeURIComponent(name), { method: 'DELETE' });
  if (res.ok) { location.href = '/deploy'; }
  else { adwAlert(adwMsg('deleteFailed') + ' ' + (await res.text())); }
}

// --- Generators ----------------------------------------------------------

// Veeam password: 20 chars drawn with crypto.getRandomValues, redrawn until it
// has all four classes and no more than 3 characters of the same class in a
// row (the same rules as the server's checkVeeamPassword).
function genCompliantPassword() {
  const upper = 'ABCDEFGHJKLMNPQRSTUVWXYZ';
  const lower = 'abcdefghijkmnpqrstuvwxyz';
  const digit = '23456789';
  const symbol = '!@#$%^&*()-_=+';
  const all = upper + lower + digit + symbol;
  const classOf = ch => upper.includes(ch) ? 0 : lower.includes(ch) ? 1 : digit.includes(ch) ? 2 : 3;

  function draw(n) {
    const buf = crypto.getRandomValues(new Uint32Array(n));
    let s = '';
    for (let i = 0; i < n; i++) s += all[buf[i] % all.length];
    return s;
  }
  function ok(p) {
    const seen = [false, false, false, false];
    let last = -1, run = 0;
    for (const ch of p) {
      const c = classOf(ch);
      seen[c] = true;
      run = (c === last) ? run + 1 : 1;
      last = c;
      if (run > 3) return false;
    }
    return seen.every(Boolean);
  }
  for (;;) {
    const p = draw(20);
    if (ok(p)) return p;
  }
}

// Secret inputs (data-secret) are masked, and shown in clear while focused so
// the admin can read or edit them; no extra button, so narrow rows keep their
// width. A value filled by a generator button stays visible until the field is
// left, so the admin can note it before saving.
document.addEventListener('focusin', e => {
  const el = e.target;
  if (el && el.matches && el.matches('input[data-secret]')) el.type = 'text';
});
document.addEventListener('focusout', e => {
  const el = e.target;
  if (el && el.matches && el.matches('input[data-secret]')) el.type = 'password';
});
document.addEventListener('click', e => {
  const gen = e.target.closest && e.target.closest('.ad-gen');
  if (!gen) return;
  // Generator buttons sit right after their input.
  let prev = gen.previousElementSibling;
  while (prev && prev.tagName !== 'INPUT') prev = prev.previousElementSibling;
  if (prev && prev.matches('input[data-secret]')) {
    setTimeout(() => { prev.type = 'text'; }, 0);
  }
}, true);

// Base32 secret inputs (MFA keys). RFC 4648 uses A-Z and 2-7 only: 0, 1, 8 and 9
// are NOT in the alphabet, and they are exactly the characters people type by
// reflex or transcribe wrongly from a printed secret (1/I, 0/O, 8/B). Both the
// wizard and the server already reject a bad key, but only after the fact — on
// submit, or when Next is blocked. Fixing it as it is typed is cheaper than
// explaining it afterwards.
//
// Lowercase is folded up rather than rejected: it is the same secret, and typing
// a secret in lowercase is normal. Anything outside the alphabet is dropped, and
// we say which characters went, so the field does not just silently ignore keys.
function initBase32Inputs(root) {
  (root || document).querySelectorAll('input[data-base32]').forEach(function (el) {
    if (el._base32Bound) return;
    el._base32Bound = true;

    let note = null;
    function flash(dropped) {
      const tpl = el.getAttribute('data-base32-msg');
      if (!tpl) return;
      if (!note) {
        note = document.createElement('span');
        note.style.cssText = 'display:block;font-size:11px;color:#8A5A00;margin-top:4px;';
        (el.closest('label') || el.parentElement).appendChild(note);
      }
      note.textContent = tpl.replace('%s', dropped.join(' '));
      clearTimeout(el._base32Timer);
      el._base32Timer = setTimeout(function () { if (note) note.textContent = ''; }, 4000);
    }

    el.addEventListener('input', function () {
      const before = el.value;
      const up = before.toUpperCase();
      const clean = up.replace(/[^A-Z2-7]/g, '').slice(0, 32);
      if (clean === before) return;
      // Keep the caret sensible when characters are removed mid-string.
      const pos = el.selectionStart || 0;
      const removedBefore = up.slice(0, pos).replace(/[A-Z2-7]/g, '').length;
      el.value = clean;
      const next = Math.max(0, pos - removedBefore);
      try { el.setSelectionRange(next, next); } catch (e) { /* not all inputs support it */ }
      const dropped = [...new Set(up.split('').filter(function (c) { return !/[A-Z2-7]/.test(c); }))];
      if (dropped.length) flash(dropped);
    });
  });
}

function genBase32(n) {
  const alpha = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  const buf = new Uint8Array(n);
  crypto.getRandomValues(buf);
  let out = '';
  for (let i = 0; i < n; i++) out += alpha[buf[i] % 32];
  return out;
}

function genGUID() {
  // RFC 4122 v4
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = Array.from(b, x => x.toString(16).padStart(2, '0')).join('');
  return `${h.slice(0,8)}-${h.slice(8,12)}-${h.slice(12,16)}-${h.slice(16,20)}-${h.slice(20)}`;
}

// --- JSON ↔ Form ---------------------------------------------------------
// ⚠ These key sets mirror the Config struct in internal/config/schema.go.
// Adding a non-string config field means updating the matching set here —
// see the 8-file checklist in schema.go above the Config struct.

const STRING_BOOL_KEYS = new Set([
  'VeeamAdminIsMfaEnabled', 'VeeamSoIsMfaEnabled', 'VeeamSoIsEnabled', 'NtpRunSync',
]);
const REAL_BOOL_KEYS = new Set([
  'InPlace','CreateBackup','CleanupCFGFiles','CFGOnly','UseDHCP',
  'ExternalManagersInstallationEnabled','HighAvailabilityEnabled',
  'NodeExporter','NodeExporterTLSEnabled','LicenseVBRTune','VCSPConnection',
  'VIASingleDisk','Debug',
]);
const INT_KEYS = new Set(['GrubTimeout','ExternalManagersInstallationTimeout','HighAvailabilityTimeout']);
const ARRAY_KEYS = new Set(['DNSServers','NtpServer','HostsEntries']);

// Keys only the customised-ISO method knows: left out of a seed export.
// Timezone and HostsEntries are in both methods since autodeploy.ps1 2.11.
const LEGACY_ONLY_KEYS = [
  'SourceISO', 'OutputISO', 'InPlace', 'CreateBackup', 'CleanupCFGFiles', 'CFGOnly',
  'GrubTimeout', 'KeyboardLayout', 'Debug',
  'NodeExporter', 'NodeExporterTLSEnabled', 'SyslogServer',
  'VCSPConnection', 'VCSPUrl', 'VCSPLogin', 'VCSPPassword',
];
// Form-only helper fields that are not Config keys.
const FORM_ONLY_KEYS = new Set(['preset_name', 'install_method', 'static_adapter', 'domain_cred', 'hmc_manage', 'hmc_power', 'hmc_key_days']);
// Real booleans of the seed method. An unchecked box is absent from FormData, so
// they start false for a seed form. NtpStrict defaults to true in the script and
// is never forced for the customised-ISO method.
const SEED_BOOL_KEYS = ['NtpStrict', 'VeeamAdminIsTempPassword', 'VeeamSoIsTempPassword'];

function formToConfigJSON(fd) {
  // LegacyISOPatch is false only when the form says install_method=seed. A
  // missing field means the customised ISO: autodeploy.ps1 v2.10+ treats a
  // missing LegacyISOPatch as seed mode, so it is always sent explicitly. It is
  // not in REAL_BOOL_KEYS (their default is false).
  const seed = fd.get('install_method') === 'seed';
  const out = { LegacyISOPatch: !seed };
  if (seed) for (const k of SEED_BOOL_KEYS) out[k] = false;
  // Initialise booleans to false (unchecked checkboxes are absent from FormData).
  for (const k of REAL_BOOL_KEYS) out[k] = false;
  for (const k of STRING_BOOL_KEYS) out[k] = "false";

  for (const [k, v] of fd.entries()) {
    if (FORM_ONLY_KEYS.has(k)) continue;
    if (SEED_BOOL_KEYS.includes(k)) { out[k] = (v === 'on' || v === 'true'); continue; }
    if (k === 'Users') {
      // The users editor writes JSON into a hidden field; an empty field is no user.
      try { out.Users = v ? JSON.parse(v) : []; } catch (e) { out.Users = []; }
      continue;
    }
    if (REAL_BOOL_KEYS.has(k)) { out[k] = (v === 'on' || v === 'true'); continue; }
    if (STRING_BOOL_KEYS.has(k)) { out[k] = (v === 'on' || v === 'true') ? "true" : "false"; continue; }
    if (INT_KEYS.has(k)) { out[k] = parseInt(v, 10) || 0; continue; }
    if (ARRAY_KEYS.has(k)) {
      out[k] = String(v).split(/[\n,]+/).map(s => s.trim()).filter(Boolean);
      continue;
    }
    out[k] = v;
  }
  if (seed) {
    for (const k of LEGACY_ONLY_KEYS) delete out[k];
    // Empty = keep the factory value: the script writes no cloud-init key.
    if (!out.Timezone) delete out.Timezone;
    if (Array.isArray(out.HostsEntries) && out.HostsEntries.length === 0) delete out.HostsEntries;
    // static_adapter is not a config key: it decides which of MacAddress and
    // InterfaceName is kept. This matters because the wizard saves a preset as
    // JSON, which does not go through form_decode.go.
    if (fd.get('static_adapter') === 'name') out.MacAddress = '';
    else out.InterfaceName = '';
    if (out.UseDHCP) { out.MacAddress = ''; out.InterfaceName = ''; }
    applyHMCIntent(out, fd);
  }
  return out;
}

// --- Host management build option (seed method) ------------------------------
// The automation user is not edited in the users editor: the hmc_* fields say
// whether it exists, and the server draws its password and key at build time.
// hmcMeta reads the user name and scope lists the server rendered.
function hmcMeta() {
  const el = document.querySelector('[data-hmc-scopes]');
  if (!el) return null;
  try { return JSON.parse(el.dataset.hmcScopes); } catch (e) { return null; }
}

function isHMCUser(u, meta) {
  return String((u && u.name) || '').trim().toLowerCase() === meta.user;
}

// applyHMCIntent removes any user with the reserved name from out.Users, then
// adds the automation user (empty password and key) when hmc_manage is on.
function applyHMCIntent(out, fd) {
  const meta = hmcMeta();
  if (!meta) return;
  const users = (out.Users || []).filter(u => !isHMCUser(u, meta));
  const on = fd.get('hmc_manage') === 'on' || fd.get('hmc_manage') === 'true';
  if (on) {
    const scopes = meta.default.concat(fd.get('hmc_power') ? meta.power : []);
    users.push({
      name: meta.user, password: '', role: 'Host Administrator',
      description: 'Managed by autodeploy-web (Host Management API)',
      isTempPassword: false, isMfaEnabled: false,
      apiKeys: [{ value: '', name: meta.key, scopes, validForDays: parseInt(fd.get('hmc_key_days'), 10) || 30 }],
    });
  }
  out.Users = users;
}

// takeHMCUser splits a loaded Users array: it sets the hmc_* fields from the
// automation user, tells the page (hmc-intent event), and returns the others.
function takeHMCUser(users) {
  const meta = hmcMeta();
  if (!meta) return users;
  const auto = users.find(u => isHMCUser(u, meta));
  const key = auto && auto.apiKeys && auto.apiKeys[0];
  const power = document.querySelector('[name="hmc_power"]');
  if (power) power.checked = !!(key && (key.scopes || []).includes('power'));
  const days = document.querySelector('[name="hmc_key_days"]');
  if (days && key && key.validForDays) days.value = key.validForDays;
  window.dispatchEvent(new CustomEvent('hmc-intent', { detail: { on: !!auto } }));
  return users.filter(u => !isHMCUser(u, meta));
}

function applyConfigToForm(data) {
  // A file of the other method cannot fill this form: its fields are not here.
  const formSeed = document.querySelector('[name="install_method"]')?.value === 'seed';
  if (data.LegacyISOPatch !== undefined) {
    const fileLegacy = (data.LegacyISOPatch === true || String(data.LegacyISOPatch).toLowerCase() === 'true');
    if (fileLegacy === formSeed) {
      adwAlert(adwMsg(formSeed ? 'jsonForLegacy' : 'jsonForSeed'));
      return;
    }
  }
  for (const [k, v] of Object.entries(data)) {
    const el = document.querySelector(`[name="${CSS.escape(k)}"]`);
    if (!el) continue;
    if (k === 'Users') {
      // The users editor reloads itself from the hidden field on change. The
      // automation user goes to its own block instead.
      el.value = JSON.stringify(takeHMCUser(Array.isArray(v) ? v : []));
      el.dispatchEvent(new Event('change', { bubbles: true }));
      continue;
    }
    if (el.type === 'checkbox') {
      el.checked = (v === true || v === 'true' || v === 'True' || v === 1);
    } else if (ARRAY_KEYS.has(k)) {
      el.value = Array.isArray(v) ? v.join('\n') : String(v || '');
    } else {
      el.value = (v === null || v === undefined) ? '' : String(v);
    }
    el.dispatchEvent(new Event('change', { bubbles: true }));
    // Password fields need an input event so Alpine's x-model / cfg reactive
    // state (used by the summary panel) picks up the new value.
    if (k === 'VeeamAdminPassword' || k === 'VeeamSoPassword') {
      el.dispatchEvent(new Event('input', { bubbles: true }));
    }
  }
  // Static address matched by interface name instead of MAC (seed form only).
  if (data.InterfaceName || data.MacAddress) {
    const radio = document.querySelector('input[name="static_adapter"][value="' + (data.InterfaceName ? 'name' : 'mac') + '"]');
    if (radio) {
      radio.checked = true;
      radio.dispatchEvent(new Event('change', { bubbles: true }));
    }
  }
  // Domain join credential (seed form only): Kerberos ticket or one-time password.
  if (data.DomainKerberosTicketBase64 || data.DomainOneTimePassword) {
    const radio = document.querySelector('input[name="domain_cred"][value="' + (data.DomainKerberosTicketBase64 ? 'krb' : 'otp') + '"]');
    if (radio) {
      radio.checked = true;
      radio.dispatchEvent(new Event('change', { bubbles: true }));
    }
  }
}

// --- Users editor (seed method) ---------------------------------------------
// The component behind views/users_editor.html. It keeps one object per user,
// applies the script's role rules when it serialises, and the hidden "Users"
// field carries the JSON. Rules (autodeploy.ps1 Test-SeedInput):
//   isTempPassword  always written as an explicit boolean (a missing one means
//                   true for the script, except for a Service Account);
//   isMfaEnabled    Host Administrator and Security Officer only; a Security
//                   Officer can never have it false, and no MFA key is allowed
//                   together with a temporary password;
//   vbrRoles        VSA only, Host Administrator (Backup Administrator only) or User;
//   apiKeys         Host Administrator only.

function cleanBase32(v) {
  return String(v || '').toUpperCase().replace(/[^A-Z2-7]/g, '').slice(0, 16);
}

// API key value: vhmk_ followed by 64 characters (letters and digits). Bytes
// of 248 or more are redrawn, so every character is equally likely (62 * 4 =
// 248), as NewAPIKeyValue does on the server.
function genAPIKeyValue() {
  const alpha = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789';
  let out = 'vhmk_';
  const buf = new Uint8Array(1);
  while (out.length < 5 + 64) {
    crypto.getRandomValues(buf);
    if (buf[0] < 248) out += alpha[buf[0] % alpha.length];
  }
  return out;
}

const SEED_ROLE_HA = 'Host Administrator';
const SEED_ROLE_SO = 'Security Officer';
const SEED_ROLE_USER = 'User';
const SEED_ROLE_SA = 'Service Account';
const SEED_VBR_HA = 'Backup Administrator';

function splitList(v) {
  return String(v || '').split(/[\n,]+/).map(s => s.trim()).filter(Boolean);
}

// seedUserToJSON turns the editor state of one user into the object the script
// reads. vsa tells whether the appliance is a VSA (vbrRoles are VSA only).
function seedUserToJSON(u, vsa) {
  const role = u.role;
  const o = { name: String(u.name || '').trim(), password: u.password || '', role };
  const desc = String(u.description || '').trim();
  if (desc) o.description = desc;
  o.isTempPassword = !!u.temp;
  if (role === SEED_ROLE_HA || role === SEED_ROLE_SO) {
    const on = role === SEED_ROLE_SO ? !u.temp : (!!u.mfa && !u.temp);
    if (on) {
      o.isMfaEnabled = true;
      if (u.mfaKey) o.mfaSecretKey = u.mfaKey;
    } else if (role === SEED_ROLE_HA) {
      o.isMfaEnabled = false;
    }
  }
  if (vsa && (role === SEED_ROLE_HA || role === SEED_ROLE_USER)) {
    const picked = (u.vbrRoles || []).slice();
    const list = role === SEED_ROLE_HA
      ? picked.filter(r => r === SEED_VBR_HA)
      : picked.concat(splitList(u.vbrExtra));
    if (list.length) o.vbrRoles = [...new Set(list)];
  }
  if (role === SEED_ROLE_HA && (u.apiKeys || []).length) {
    o.apiKeys = u.apiKeys.map(k => {
      const key = { value: k.value || '', name: String(k.name || '').trim() };
      const d = String(k.description || '').trim();
      if (d) key.description = d;
      key.scopes = [...new Set((k.scopes || []).concat(splitList(k.scopesExtra)))];
      key.validForDays = Number(k.validForDays) || 0;
      return key;
    });
  }
  return o;
}

// validateSeedUsers checks the serialised users with the script's rules and
// returns an error message, or '' when they are fine.
function validateSeedUsers(users, vsa) {
  const seen = new Set();
  for (let i = 0; i < users.length; i++) {
    const u = users[i];
    const at = 'User ' + (i + 1) + ': ';
    if (!u.name) return at + 'name is required.';
    if (u.name === 'veeamadmin' || u.name === 'veeamso') return at + 'the name cannot be veeamadmin or veeamso.';
    if (String(u.name).trim().toLowerCase() === 'autodeploy-api')
      return at + 'the name autodeploy-api is reserved (use the Host management option).';
    if (seen.has(u.name)) return at + 'the name "' + u.name + '" is used twice.';
    seen.add(u.name);
    if (!u.password) return at + 'password is required.';
    if (u.role === SEED_ROLE_SA && !vsa) return at + 'Service Account is available on VSA only.';
    if (u.role !== SEED_ROLE_HA && u.role !== SEED_ROLE_SO && ('isMfaEnabled' in u || 'mfaSecretKey' in u))
      return at + 'MFA is only for Host Administrator and Security Officer.';
    if (u.mfaSecretKey && !/^[A-Z2-7]{16}$/.test(u.mfaSecretKey)) return at + 'MFA key must be 16 Base32 characters (A-Z, 2-7).';
    if (u.vbrRoles && !vsa) return at + 'VBR roles are for a VSA only.';
    if (u.apiKeys) {
      if (u.role !== SEED_ROLE_HA) return at + 'API keys are for Host Administrator only.';
      for (let j = 0; j < u.apiKeys.length; j++) {
        const k = u.apiKeys[j];
        const kt = at + 'API key ' + (j + 1) + ': ';
        if (!k.value) return kt + 'value is required.';
        if (!k.name) return kt + 'name is required.';
        if (!k.scopes.length) return kt + 'pick at least one scope.';
        if (!(k.validForDays >= 1 && k.validForDays <= 365)) return kt + 'validity must be 1 to 365 days.';
      }
    }
  }
  return '';
}

function usersEditor() {
  let seq = 0;
  let lists = { vbr: [], scopes: [] };

  const fromJSONKey = raw => ({
    id: ++seq,
    value: raw.value || '',
    name: raw.name || '',
    description: raw.description || '',
    scopes: (raw.scopes || []).filter(s => lists.scopes.includes(s)),
    scopesExtra: (raw.scopes || []).filter(s => !lists.scopes.includes(s)).join(', '),
    validForDays: raw.validForDays || 90,
  });
  const fromJSON = raw => {
    const role = raw.role || SEED_ROLE_USER;
    const vbr = raw.vbrRoles || [];
    return {
      id: ++seq,
      name: raw.name || '',
      password: raw.password || '',
      role,
      description: raw.description || '',
      temp: raw.isTempPassword !== undefined ? raw.isTempPassword === true : role !== SEED_ROLE_SA,
      mfa: raw.isMfaEnabled === true || role === SEED_ROLE_SO,
      mfaKey: raw.mfaSecretKey || genBase32(16),
      vbrRoles: vbr.filter(r => lists.vbr.includes(r)),
      vbrExtra: vbr.filter(r => !lists.vbr.includes(r)).join(', '),
      apiKeys: (raw.apiKeys || []).map(fromJSONKey),
    };
  };
  const parse = text => {
    try { const a = JSON.parse(text || '[]'); return Array.isArray(a) ? a : []; } catch (e) { return []; }
  };

  return {
    users: [],

    init() {
      try { lists = JSON.parse(this.$el.dataset.lists || '{}'); } catch (e) { /* keep empty lists */ }
      lists.vbr = lists.vbr || [];
      lists.scopes = lists.scopes || [];
      this.users = parse(this.$el.dataset.users).map(fromJSON);
    },

    // vsa is passed in by the template so Alpine tracks the appliance type.
    usersJSON(vsa) { return JSON.stringify(this.users.map(u => seedUserToJSON(u, vsa))); },

    // Import fills the hidden field and fires a change event: reload from it.
    reloadIfUsers(ev) {
      const el = ev.target;
      if (!el || el.name !== 'Users') return;
      this.users = parse(el.value).map(fromJSON);
    },

    add() {
      this.users.push({
        id: ++seq, name: '', password: genCompliantPassword(), role: SEED_ROLE_USER,
        description: '', temp: true, mfa: false, mfaKey: genBase32(16),
        vbrRoles: [], vbrExtra: '', apiKeys: [],
      });
    },
    remove(i) { this.users.splice(i, 1); },

    // A role change resets the temporary-password default of the new role
    // (ticked, except for a Service Account) and the forced MFA of a Security Officer.
    roleChanged(u) {
      u.temp = u.role !== SEED_ROLE_SA;
      if (u.role === SEED_ROLE_SO) u.mfa = true;
    },

    addKey(u) {
      u.apiKeys.push({
        id: ++seq, value: genAPIKeyValue(), name: '', description: '',
        scopes: [], scopesExtra: '', validForDays: 90,
      });
    },
  };
}

// --- Wizard ------------------------------------------------------------------

function wizardApp(initialIsos = [], msgs = {}) {
  const TOTAL = 6; // Source · System · Network · Accounts · Advanced · Review (after step 0, the method)
  // The method is fixed for the page: the method choice of step 0 reloads the
  // wizard with ?method=, so each method starts from its own defaults.
  const METHOD = msgs.method === 'seed' ? 'seed' : 'legacy';
  // The advanced feature keys, in display order. Labels/icons/descriptions come
  // from msgs.adv (passed in from the template so they stay translatable). The
  // configuration disk has no node exporter, syslog or VCSP, and adds users.
  const ADV_KEYS = METHOD === 'seed' ? ['ntp', 'ha', 'lic', 'users', 'hmc'] : ['ntp', 'ha', 'mon', 'lic', 'vcsp'];
  // VSA-only advanced features: a VIA appliance offers only NTP (and users).
  const ADV_VSA_ONLY = ['ha', 'mon', 'lic', 'vcsp'];

  return {
    // --- State ---------------------------------------------------------------
    method: METHOD,
    step: 0,
    maxReached: 0,
    stepError: '',
    saving: false,
    publicFields: [],
    publicConfirmed: false,
    summary: {},
    _lastAutoPresetName: '', // tracks the last hostname we auto-filled into preset_name

    // Advanced step (step 5) two-phase model.
    advPhase: 'select',        // 'select' | 'config'
    advSel: { ntp: false, ha: false, mon: false, lic: false, vcsp: false, users: false,
              hmc: document.querySelector('[data-hmc-on]')?.dataset.hmcOn === '1' },

    // Minimal reactive config — only fields needed for conditional visibility.
    // msgs.init (seed only) carries the server-side defaults of the method:
    // DHCP on, the install mode, the NtpStrict default and so on.
    cfg: Object.assign({
      ApplianceType: 'VSA',
      UseDHCP: false,
      VeeamAdminIsMfaEnabled: true,
      VeeamSoIsEnabled: true,
      VeeamSoIsMfaEnabled: true,
      NodeExporter: false,
      InstallMode: 'install',
      static_adapter: 'mac',
      VeeamAdminIsTempPassword: false,
      VeeamSoIsTempPassword: false,
      NtpStrict: true,
      DomainAddress: '',
      domain_cred: 'otp',
    }, msgs.init || {}),

    // ISO list + selection (single source of truth, avoids duplicate name= bug)
    isoList:     initialIsos,
    isoSelected: '',

    // ISO upload state
    isoMode: 'select',   // 'select' | 'upload'
    isoProgress: 0,
    isoStatus: '',       // '' | 'uploading' | 'done' | 'error'
    isoError: '',

    // --- Computed ------------------------------------------------------------
    // currentIndex is 0-based: step 0 is the method choice, then six steps.
    get currentIndex() { return this.step; },
    get totalSteps() { return TOTAL; },

    // Stepper bubbles: one per step (0 is the method choice), labels from
    // msgs.stepLabels (the labels of the active method).
    get wizSteps() {
      const labels = msgs.stepLabels || ['Source', 'System', 'Network', 'Accounts', 'Advanced', 'Review'];
      return [{ n: 0, label: msgs.stepLabel0 || 'Method' }].concat(labels.map((label, i) => ({ n: i + 1, label })));
    },

    // "Step X of 7" — with the "· Configure" suffix while in the advanced config phase.
    get stepLabel() {
      const base = (msgs.stepOf || 'Step {s} of {t}').replace('{s}', this.step + 1).replace('{t}', TOTAL + 1);
      if (this.step === 5 && this.advPhase === 'config') {
        return msgs.stepConfigSuffix ? (base + msgs.stepConfigSuffix) : base;
      }
      return base;
    },

    // Skip is only offered on the advanced step's select phase.
    get showSkip() { return this.step === 5 && this.advPhase === 'select'; },

    get advConfigHint() {
      const n = ADV_KEYS.filter(k => this.advSel[k]).length;
      return (msgs.advConfigHint || 'Only the {n} option(s) you enabled — set their values.').replace('{n}', n);
    },

    // Advanced toggle rows (used by both phase A list and phase B cards).
    // Unselect the VSA-only features when the appliance is not a VSA, so their
    // hidden fields are not submitted.
    init() {
      this.$watch('cfg.ApplianceType', t => {
        if (t !== 'VSA') ADV_VSA_ONLY.forEach(k => { this.advSel[k] = false; });
      });
    },

    get advToggles() {
      const meta = msgs.adv || {};
      const keys = this.cfg.ApplianceType === 'VSA' ? ADV_KEYS : ADV_KEYS.filter(k => !ADV_VSA_ONLY.includes(k));
      return keys.map(key => ({
        key,
        icon:  (meta[key] && meta[key].icon)  || 'tune',
        label: (meta[key] && meta[key].label) || key,
        desc:  (meta[key] && meta[key].desc)  || '',
        sel:   !!this.advSel[key],
      }));
    },

    toggleAdv(key) { this.advSel[key] = !this.advSel[key]; },

    // Per-feature label/desc/icon lookup for the phase-B config cards.
    msgsAdv(key) {
      const meta = (msgs.adv && msgs.adv[key]) || {};
      return { icon: meta.icon || 'tune', label: meta.label || key, desc: meta.desc || '' };
    },

    // --- Stepper styling helpers --------------------------------------------
    bubbleStyle(n) {
      const base = 'width:30px;height:30px;border-radius:999px;display:inline-flex;align-items:center;justify-content:center;font-size:13px;font-weight:700;flex-shrink:0;transition:all 160ms;';
      const done = n < this.step, active = n === this.step;
      return (done || active)
        ? base + 'background:var(--vg);color:#fff;border:1.5px solid var(--vg);' + (active ? 'box-shadow:0 0 0 4px var(--vg-50);' : '')
        : base + 'background:#fff;color:var(--faint);border:1.5px solid #C9CCCF;';
    },
    labelStyle(n) {
      const done = n < this.step, active = n === this.step;
      return 'font-size:11.5px;margin-top:7px;text-align:center;' +
        (active ? 'color:var(--ink);font-weight:700;' : done ? 'color:var(--vg-deep);font-weight:600;' : 'color:var(--faint);font-weight:500;');
    },
    canJump(n) {
      // Steps up to and including maxReached are clickable.
      return n <= this.maxReached;
    },

    // --- Navigation ----------------------------------------------------------
    goTo(stepId) {
      if (stepId < 0 || stepId > TOTAL) return;
      if (stepId > this.maxReached) return; // can't jump ahead
      this.step = stepId;
      this.advPhase = 'select';
      this.stepError = '';
    },

    _goToStep(stepId) {
      this.step = stepId;
      if (stepId > this.maxReached) this.maxReached = stepId;
    },

    next() {
      const err = this._validate();
      if (err) { this.stepError = err; return; }
      this.stepError = '';

      // Advanced step: select → config (only if something is selected), else skip to Review.
      if (this.step === 5 && this.advPhase === 'select') {
        const anyAdv = ADV_KEYS.some(k => this.advSel[k]);
        if (anyAdv) { this.advPhase = 'config'; return; }
        this._goToStep(6);
        this.advPhase = 'select';
        return;
      }
      if (this.step === 5 && this.advPhase === 'config') {
        this._goToStep(6);
        this.advPhase = 'select';
        return;
      }

      if (this.step < TOTAL) {
        this._goToStep(this.step + 1);
        this.advPhase = 'select';
      }
    },

    prev() {
      this.stepError = '';
      // Within the advanced config phase, Back returns to the select phase.
      if (this.step === 5 && this.advPhase === 'config') { this.advPhase = 'select'; return; }
      if (this.step > 0) { this.step = this.step - 1; this.advPhase = 'select'; }
    },

    skip() {
      // Skip is only offered on the advanced step's select phase → straight to Review.
      if (!this.showSkip) return;
      this.stepError = '';
      this._goToStep(6);
      this.advPhase = 'select';
    },

    // --- ISO Upload ----------------------------------------------------------
    async uploadISO(file) {
      if (!file) return;
      this.isoProgress = 0;
      this.isoStatus = 'uploading';
      this.isoError = '';

      const fd = new FormData();
      fd.append('file', file);
      try {
        await adwXHRUpload('/media/workspace/upload', fd, pct => { this.isoProgress = pct; });
      } catch (e) {
        this.isoStatus = 'error';
        this.isoError = e.message;
        throw e;
      }
      this.isoStatus = 'done';
      this.isoProgress = 100;
      // Refresh the ISO list from the server and switch to select mode
      try {
        const list = await fetch('/library/iso').then(r => r.json());
        if (Array.isArray(list)) this.isoList = list;
      } catch (_) {}
      this.isoSelected = file.name;
      this.isoMode = 'select';
      return file.name;
    },

    // --- Generators ----------------------------------------------------------
    genPassword() { return genCompliantPassword(); },
    genBase32(n)  { return genBase32(n); },
    genGUID()     { return genGUID(); },

    fillPassword(fieldName) {
      const el = document.querySelector(`[name="${fieldName}"]`);
      if (el) el.value = genCompliantPassword();
    },
    fillBase32(fieldName) {
      const el = document.querySelector(`[name="${fieldName}"]`);
      if (el) el.value = genBase32(16);
    },
    fillGUID(fieldName) {
      const el = document.querySelector(`[name="${fieldName}"]`);
      if (el) el.value = genGUID();
    },

    // --- Save & Redirect -----------------------------------------------------
    async finish() {
      const err = this._validate();
      if (err) { this.stepError = err; return; }

      const saveEl = document.getElementById('save_template');
      const save = !!(saveEl && saveEl.checked);
      const nameInput = document.getElementById('preset_name');
      const name = (nameInput ? nameInput.value : '').trim();
      if (save) {
        if (!name) { this.stepError = msgs.nameRequired || 'Template name required.'; return; }
        if (!/^[A-Za-z0-9_.\- ]{1,64}$/.test(name)) {
          this.stepError = msgs.nameInvalid || 'Invalid template name.';
          return;
        }
      }

      this.saving = true;
      this.stepError = '';
      try {
        const form = document.getElementById('wizard-form');
        const fd = new FormData(form);
        const cfg = formToConfigJSON(fd);
        // The users card only counts while it is selected.
        // The automation user is not part of the users card.
        if (this.method === 'seed' && !this.advSel.users) {
          const meta = hmcMeta();
          cfg.Users = meta ? (cfg.Users || []).filter(u => isHMCUser(u, meta)) : [];
        }
        if (save) {
          const res = await fetch('/configs', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ name, config: cfg }),
          });
          if (!res.ok) {
            this.stepError = (msgs.saveError || 'Save failed: ') + (await res.text());
            this.saving = false;
            return;
          }
        }
        await this._build(cfg, fd.get('static_adapter') || '', this.publicConfirmed);
      } catch (e) {
        this.stepError = 'Error: ' + e.message;
        this.saving = false;
      }
    },

    // _build posts the configuration to /jobs and follows the redirect to the
    // build page. Known public example secrets need a confirmation first.
    async _build(cfg, staticAdapter, confirmPublic) {
      const body = new URLSearchParams();
      body.set('from', 'wizard');
      body.set('config_json', JSON.stringify(cfg));
      body.set('static_adapter', staticAdapter);
      if (confirmPublic) body.set('confirm_public', '1');
      const res = await fetch('/jobs', { method: 'POST', body, redirect: 'follow' });
      if (res.ok && res.redirected) { window.location.href = res.url; return; }
      if (res.status === 422) {
        const j = await res.json().catch(() => ({}));
        if (j.public_values && j.public_values.length) {
          this.publicFields = j.public_values;
          this.saving = false;
          return;
        }
        if (j.errors && j.errors.length) {
          this.stepError = j.errors.map(e => e.field + ': ' + e.message).join(' · ');
          this.saving = false;
          return;
        }
      }
      this.stepError = (msgs.buildError || 'Build failed: ') + (await res.text());
      this.saving = false;
    },

    // --- Summary builder (called when entering step 6 / Review) -------------
    buildSummary() {
      const get = name => {
        const el = document.querySelector(`[name="${CSS.escape(name)}"]`);
        return el ? el.value.trim() : '';
      };
      const isChecked = name => {
        const el = document.querySelector(`[name="${CSS.escape(name)}"]`);
        return el ? el.checked : false;
      };
      this.summary = {
        hostname:     get('Hostname'),
        keyboard:     get('KeyboardLayout'),
        timezone:     get('Timezone'),
        ip:           get('StaticIP'),
        ntp:          get('NtpServer').split(/[\n,]+/).filter(Boolean).slice(0, 2).join(', '),
        cfgOnly:      isChecked('CFGOnly'),
        inPlace:      isChecked('InPlace'),
        createBackup: isChecked('CreateBackup'),
        cleanupCfg:   isChecked('CleanupCFGFiles'),
        // These advanced features are driven by the phase-A toggles (advSel),
        // emitted via hidden inputs, so read them from advSel rather than .checked.
        nodeExporter: !!this.advSel.mon,
        licenseVbr:   !!this.advSel.lic,
        vcsp:         !!this.advSel.vcsp,
        ha:           !!this.advSel.ha && isChecked('HighAvailabilityEnabled'),
        debug:        isChecked('Debug'),
        installMode:  get('InstallMode'),
        domain:       (this.cfg.ApplianceType === 'VSA') ? get('DomainAddress') : '',
        ntpStrict:    isChecked('NtpStrict'),
        userCount:    (() => {
          if (!this.advSel.users) return 0;
          try { return JSON.parse(get('Users') || '[]').length; } catch (e) { return 0; }
        })(),
      };
      // Auto-fill preset_name with the current hostname, but only if the user
      // hasn't manually changed it from the last auto-filled value.
      const presetEl = document.getElementById('preset_name');
      if (presetEl && (presetEl.value === '' || presetEl.value === this._lastAutoPresetName)) {
        presetEl.value = this.summary.hostname || '';
        this._lastAutoPresetName = presetEl.value;
      }
    },

    // --- Per-step validation, configuration disk (light) ----------------------
    _validateSeed(get, checked) {
      const vsa = this.cfg.ApplianceType === 'VSA';
      switch (this.step) {
        case 1:
          return '';
        case 2: {
          const h = get('Hostname');
          if (!h) return 'Hostname is required.';
          if (!/^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$/.test(h))
            return 'Hostname: letters, digits and hyphens, up to 63 characters (not at start/end).';
          if (vsa && get('DomainAddress')) {
            if (h.length > 15) return 'Hostname: 15 characters or fewer when a domain is joined.';
            const krb = this.cfg.domain_cred === 'krb';
            if (!get(krb ? 'DomainKerberosTicketBase64' : 'DomainOneTimePassword'))
              return 'Domain join needs a credential: ' + (krb ? 'the Kerberos ticket.' : 'the one-time password.');
          }
          return '';
        }
        case 3: {
          if (!this.cfg.UseDHCP) {
            const ipRe = /^\d{1,3}(\.\d{1,3}){3}$/;
            if (!ipRe.test(get('StaticIP'))) return 'Valid static IP required.';
            if (!ipRe.test(get('Subnet'))) return 'Valid subnet mask required.';
            if (!ipRe.test(get('Gateway'))) return 'Valid gateway IP required.';
            if (!get('DNSServers')) return 'At least one DNS server required.';
            if (this.cfg.static_adapter === 'name' && !get('InterfaceName')) return 'Interface name required.';
          }
          return '';
        }
        case 4: {
          const pw = get('VeeamAdminPassword');
          if (pw.length < 15) return 'Admin password must be at least 15 characters.';
          if (!/[A-Z]/.test(pw)) return 'Admin password must contain at least one uppercase letter.';
          if (!/[a-z]/.test(pw)) return 'Admin password must contain at least one lowercase letter.';
          if (!/[0-9]/.test(pw)) return 'Admin password must contain at least one digit.';
          if (!/[^A-Za-z0-9]/.test(pw)) return 'Admin password must contain at least one special character.';
          if (this.cfg.VeeamAdminIsMfaEnabled && !this.cfg.VeeamAdminIsTempPassword) {
            if (!/^[A-Z2-7]{16}$/.test(get('VeeamAdminMfaSecretKey'))) return 'Admin MFA key: exactly 16 Base32 chars (A-Z, 2-7).';
          }
          if (this.cfg.VeeamSoIsEnabled) {
            // The Security Officer password and recovery token are optional here.
            const soPw = get('VeeamSoPassword');
            if (soPw) {
              if (soPw.length < 15) return 'Security Officer password must be at least 15 characters.';
              if (soPw === pw) return 'Security Officer password must differ from admin password.';
            } else if (this.cfg.VeeamSoIsTempPassword) {
              return 'A temporary Security Officer password needs a password.';
            }
            if (this.cfg.VeeamSoIsMfaEnabled && !this.cfg.VeeamSoIsTempPassword) {
              if (!/^[A-Z2-7]{16}$/.test(get('VeeamSoMfaSecretKey'))) return 'Security Officer MFA key: exactly 16 Base32 chars (A-Z, 2-7).';
            }
            const token = get('VeeamSoRecoveryToken');
            if (token && !/^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/.test(token))
              return 'Security Officer recovery token must be a GUID.';
          }
          return '';
        }
        case 5: {
          // The legacy 60-86400 second bounds do not apply here: the script only wants a positive number.
          if (this.advSel.ha) {
            const em = parseInt(document.querySelector('[name="ExternalManagersInstallationTimeout"]')?.value || '0', 10);
            const ha = parseInt(document.querySelector('[name="HighAvailabilityTimeout"]')?.value || '0', 10);
            if (!(em > 0)) return 'External managers timeout must be a positive number of seconds.';
            if (!(ha > 0)) return 'HA timeout must be a positive number of seconds.';
          }
          if (this.advSel.users) {
            let users = [];
            try { users = JSON.parse(get('Users') || '[]'); } catch (e) { return 'The users list is not valid.'; }
            return validateSeedUsers(users, vsa);
          }
          return '';
        }
        default:
          return '';
      }
    },

    // --- Per-step validation (light) -----------------------------------------
    _validate() {
      const get = name => {
        const el = document.querySelector(`[name="${CSS.escape(name)}"]`);
        return el ? el.value.trim() : '';
      };
      const checked = name => {
        const el = document.querySelector(`[name="${CSS.escape(name)}"]`);
        return el ? el.checked : false;
      };

      // Configuration-disk steps have their own light checks (the script and
      // ValidateSeed stay the authority). Step 6 is shared.
      if (this.method === 'seed' && this.step >= 1 && this.step <= 5) return this._validateSeed(get, checked);

      switch (this.step) {
        // --- Step 1: Source (appliance type + source ISO) ---
        case 1: {
          if (!get('SourceISO')) return 'Please select or upload a source ISO.';
          return '';
        }
        // --- Step 2: System (keyboard / timezone / hostname) ---
        case 2: {
          const h = get('Hostname');
          if (!h) return 'Hostname is required.';
          if (!/^[a-zA-Z0-9]([a-zA-Z0-9-]{0,13}[a-zA-Z0-9])?$/.test(h))
            return 'Hostname: 1–15 alphanumeric chars, hyphens allowed (not at start/end).';
          if (!get('KeyboardLayout')) return 'Keyboard layout is required.';
          if (!get('Timezone')) return 'Timezone is required.';
          return '';
        }
        // --- Step 3: Network (DHCP toggle + static fields) ---
        case 3: {
          if (!this.cfg.UseDHCP) {
            const ipRe = /^\d{1,3}(\.\d{1,3}){3}$/;
            if (!ipRe.test(get('StaticIP'))) return 'Valid static IP required.';
            if (!ipRe.test(get('Subnet'))) return 'Valid subnet mask required.';
            if (!ipRe.test(get('Gateway'))) return 'Valid gateway IP required.';
            const dns = get('DNSServers');
            if (!dns) return 'At least one DNS server required.';
          }
          return '';
        }
        // --- Step 4: Accounts & security (admin + Security Officer on one card) ---
        case 4: {
          const pw = get('VeeamAdminPassword');
          if (pw.length < 15) return 'Admin password must be at least 15 characters.';
          if (!/[A-Z]/.test(pw)) return 'Admin password must contain at least one uppercase letter.';
          if (!/[a-z]/.test(pw)) return 'Admin password must contain at least one lowercase letter.';
          if (!/[0-9]/.test(pw)) return 'Admin password must contain at least one digit.';
          if (!/[^A-Za-z0-9]/.test(pw)) return 'Admin password must contain at least one special character.';
          if (this.cfg.VeeamAdminIsMfaEnabled) {
            const key = get('VeeamAdminMfaSecretKey');
            if (!/^[A-Z2-7]{16,32}$/.test(key)) return 'Admin MFA key: 16–32 Base32 chars (A–Z, 2–7).';
          }
          if (this.cfg.VeeamSoIsEnabled) {
            const soPw = get('VeeamSoPassword');
            if (soPw.length < 15) return 'Security Officer password must be at least 15 characters.';
            if (soPw === pw) return 'Security Officer password must differ from admin password.';
            // SO MFA secret and recovery token are required only when SO MFA is enabled.
            if (this.cfg.VeeamSoIsMfaEnabled) {
              const mfaKey = get('VeeamSoMfaSecretKey');
              if (!/^[A-Z2-7]{16,32}$/.test(mfaKey)) return 'Security Officer MFA secret: 16–32 Base32 chars (A–Z, 2–7).';
              const token = get('VeeamSoRecoveryToken');
              if (!/^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/.test(token))
                return 'Security Officer recovery token is required (GUID).';
            }
          }
          return '';
        }
        // --- Step 5: Advanced (optional; validate only selected features' fields) ---
        case 5: {
          if (this.advSel.ha) {
            const emTimeout = parseInt(document.querySelector('[name="ExternalManagersInstallationTimeout"]')?.value || '3600', 10);
            const haTimeout = parseInt(document.querySelector('[name="HighAvailabilityTimeout"]')?.value || '3600', 10);
            if (emTimeout < 60 || emTimeout > 86400) return 'External managers timeout: 60–86400 seconds.';
            if (haTimeout < 60 || haTimeout > 86400) return 'HA timeout: 60–86400 seconds.';
          }
          // GRUB timeout lives in the always-present build options.
          const gt = parseInt(document.querySelector('[name="GrubTimeout"]')?.value || '10', 10);
          if (gt < 0 || gt > 300) return 'GRUB timeout: 0–300 seconds.';
          return '';
        }
        // --- Step 6: Review (save-as-preset + Generate) ---
        case 6: {
          const nameInput = document.getElementById('preset_name');
          const name = (nameInput ? nameInput.value : '').trim();
          if (!name) return 'Please enter a preset name.';
          if (!/^[A-Za-z0-9_.\- ]{1,64}$/.test(name)) return 'Invalid preset name.';
          return '';
        }
        default:
          return '';
      }
    },
  };
}

// Log toolbar (views/log_tools.html): filter, copy and download for a live
// log <pre>. The full text is kept in pre._lines; the filter only changes
// what is shown. Live pages append through adwLogAppend.
(function () {
  function lines(pre) {
    if (!pre._lines) {
      pre._lines = pre.textContent.split('\n');
      if (pre._lines.length && pre._lines[pre._lines.length - 1] === '') pre._lines.pop();
    }
    return pre._lines;
  }
  function filterOf(pre) {
    const bar = document.querySelector('[data-logtools-for="' + pre.id + '"]');
    const f = bar && bar.querySelector('.ad-log-filter');
    return f ? f.value.trim().toLowerCase() : '';
  }
  function scroll(pre) {
    const auto = document.getElementById('autoscroll');
    if (!auto || auto.checked) pre.scrollTop = pre.scrollHeight;
  }
  function render(pre) {
    const q = filterOf(pre);
    const ls = q ? lines(pre).filter(l => l.toLowerCase().includes(q)) : lines(pre);
    pre.textContent = ls.length ? ls.join('\n') + '\n' : '';
    scroll(pre);
  }
  window.adwCopyText = function (text) { return copyText(text); };
  window.adwLogAppend = function (pre, line) {
    lines(pre).push(line);
    const q = filterOf(pre);
    if (!q || line.toLowerCase().includes(q)) pre.textContent += line + '\n';
    scroll(pre);
  };
  function copyText(text) {
    if (navigator.clipboard && window.isSecureContext) return navigator.clipboard.writeText(text);
    // Plain-HTTP fallback: the async clipboard API needs a secure context.
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); } finally { ta.remove(); }
    return Promise.resolve();
  }
  document.addEventListener('DOMContentLoaded', () => {
    document.querySelectorAll('[data-logtools-for]').forEach(bar => {
      const pre = document.getElementById(bar.dataset.logtoolsFor);
      if (!pre) return;
      lines(pre);
      bar.querySelector('.ad-log-filter').addEventListener('input', () => render(pre));
      const copyBtn = bar.querySelector('.ad-log-copy');
      copyBtn.addEventListener('click', () => {
        copyText(lines(pre).join('\n') + '\n').then(() => {
          const icon = copyBtn.querySelector('.mi');
          icon.textContent = 'check';
          copyBtn.title = bar.dataset.copied || copyBtn.title;
          setTimeout(() => { icon.textContent = 'content_copy'; }, 1500);
        });
      });
      bar.querySelector('.ad-log-dl').addEventListener('click', () => {
        const blob = new Blob([lines(pre).join('\n') + '\n'], { type: 'text/plain' });
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = (pre.dataset.logname || 'log') + '.txt';
        document.body.appendChild(a);
        a.click();
        setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 0);
      });
    });
  });

  // adwTabState marks a finished run in the browser tab: ✓ / ✗ in the title
  // and a matching favicon, so a background tab shows the result.
  window.adwTabState = function (state) {
    const icon = document.getElementById('favicon');
    let mark = '';
    if (state === 'done') { mark = '✓ '; if (icon) icon.href = '/static/favicon-done.svg'; }
    if (state === 'failed') { mark = '✗ '; if (icon) icon.href = '/static/favicon-failed.svg'; }
    if (mark && !document.title.startsWith(mark)) document.title = mark + document.title.replace(/^[✓✗] /, '');
  };
})();

// adwXHRUpload posts a FormData with upload progress (fetch has none).
// onProgress gets 0-100; the promise rejects with the server's error text.
window.adwXHRUpload = function (url, fd, onProgress) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('POST', url);
    xhr.upload.addEventListener('progress', e => {
      if (e.lengthComputable && onProgress) onProgress(Math.round((e.loaded / e.total) * 100));
    });
    xhr.addEventListener('load', () => {
      if (xhr.status >= 200 && xhr.status < 400) resolve(xhr);
      else reject(new Error((xhr.responseText || xhr.statusText || String(xhr.status)).trim()));
    });
    xhr.addEventListener('error', () => reject(new Error(adwMsg('networkError'))));
    xhr.send(fd);
  });
};

// adwUpload uploads the form of a file input with a progress text in the
// status element (data-uploading holds the "Uploading…" label), then reloads
// the page; an error is shown in a dialog and the page stays as it was.
window.adwUpload = function (input, statusId) {
  const form = input.form;
  const st = document.getElementById(statusId);
  const label = (st && st.dataset.uploading) || '';
  if (st) st.textContent = label;
  adwXHRUpload(form.action, new FormData(form), pct => { if (st) st.textContent = label + ' ' + pct + ' %'; })
    .then(() => location.reload())
    .catch(e => {
      if (st) st.textContent = '';
      input.value = '';
      adwAlert(adwMsg('uploadFailed') + ' ' + e.message);
    });
};

// Example templates: outline the fields the user must fill or check
// (window.ADW_EXAMPLE_REQUIRED, set by the form and the wizard).
document.addEventListener('DOMContentLoaded', () => {
  (window.ADW_EXAMPLE_REQUIRED || []).forEach(name => {
    document.querySelectorAll('[name="' + CSS.escape(name) + '"]').forEach(el => el.classList.add('adw-need'));
  });
});
