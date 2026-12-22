// Project OWN panel. Plain JavaScript, no outside libraries.
// All text goes into the page with textContent (never innerHTML), so names
// typed by users can't inject markup.
'use strict';

const state = { me: null, csrf: '', status: null };

// The DOM's append() and replaceChildren() print null as the text "null".
// This interface builds pages from "condition ? element : null" everywhere,
// so both skip empty parts, the same way h() does.
for (const m of ['append', 'replaceChildren']) {
  const builtin = Element.prototype[m];
  Element.prototype[m] = function (...kids) {
    return builtin.apply(this, kids.flat(Infinity).filter((k) => k !== null && k !== undefined && k !== false));
  };
}

// ---------------------------------------------------------------- helpers

// busyWhile disables buttons while an async handler runs, so a slow action
// shows a spinner and can't be started twice by a second click.
function busyWhile(buttons, result) {
  if (!result || typeof result.then !== 'function') return;
  const list = buttons.filter((b) => !b.disabled);
  list.forEach((b) => { b.disabled = true; b.classList.add('busy'); });
  result.finally(() => list.forEach((b) => { b.disabled = false; b.classList.remove('busy'); })).catch(() => {});
}

function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === null || v === undefined || v === false) continue;
    if (k === 'onclick' && tag === 'button' && typeof v === 'function') el.addEventListener('click', (e) => { if (!el.disabled) busyWhile([el], v(e)); });
    else if (k === 'onsubmit' && tag === 'form' && typeof v === 'function') el.addEventListener('submit', (e) => busyWhile([...el.querySelectorAll('button[type=submit], button:not([type])')], v(e)));
    else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2), v);
    else if (k === 'class') el.className = v;
    // The panel's Content-Security-Policy blocks style attributes; the CSSOM is allowed.
    else if (k === 'style') el.style.cssText = v;
    else if (k === 'value') el.value = v;
    else if (k === 'checked') el.checked = !!v;
    else if (k === 'disabled') el.disabled = !!v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const c of children.flat(Infinity)) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  if (tag === 'table') nameCells(el);
  return el;
}

// Where there's no room for a table, such as on a phone, app.css shows each of
// its rows as a block, so every cell has to know its column's name. A table
// without column names that starts its rows with one (User, Password) stays
// a table.
function nameCells(table) {
  const names = [...table.querySelectorAll('thead th')].map((x) => x.textContent);
  if (!names.length && table.querySelector('tbody th')) table.classList.add('pairs');
  for (const tr of table.querySelectorAll('tbody tr')) [...tr.cells].forEach((td, i) => { if (i > 0 && names[i]) td.dataset.label = names[i]; });
}

async function api(method, path, body) {
  const opts = { method, headers: {}, credentials: 'same-origin' };
  if (body !== undefined) { opts.headers['Content-Type'] = 'application/json'; opts.body = JSON.stringify(body); }
  if (method !== 'GET' && state.csrf) opts.headers['X-CSRF-Token'] = state.csrf;
  const res = await fetch(path, opts);
  let data = null;
  try { data = await res.json(); } catch (_) { /* empty body */ }
  if (!res.ok) {
    const err = new Error((data && data.error) || `Something went wrong (error ${res.status})`);
    err.status = res.status;
    if (res.status === 401 && state.me) { state.me = null; setTimeout(render, 0); }
    throw err;
  }
  return data;
}

function toast(text) {
  const t = h('div', { class: 'toast', role: 'status' }, text);
  document.body.append(t);
  setTimeout(() => t.remove(), 3500);
}

// modal opens a dialog. canClose (optional) can stop Escape or a click
// outside from closing it, such as while a job is still running.
function modal(content, { onClose, canClose } = {}) {
  const root = document.getElementById('modal-root');
  const box = h('div', { class: 'modal', role: 'dialog', 'aria-modal': 'true' }, content);
  const overlay = h('div', { class: 'overlay' }, box);
  const dismiss = () => { if (!canClose || canClose()) close(); };
  const onKey = (e) => { if (e.key === 'Escape') dismiss(); };
  const close = () => { overlay.remove(); document.removeEventListener('keydown', onKey); if (onClose) onClose(); };
  overlay.addEventListener('click', (e) => { if (e.target === overlay) dismiss(); });
  document.addEventListener('keydown', onKey);
  root.append(overlay);
  const first = box.querySelector('input, button.primary, button');
  if (first) first.focus();
  return close;
}

function confirmBox(title, text, okLabel = 'Yes', danger = false) {
  return new Promise((resolve) => {
    let close;
    const done = (v) => { resolve(v); close(); };
    close = modal([
      h('h2', {}, title), h('p', {}, text),
      h('div', { class: 'actions' },
        h('button', { onclick: () => done(false) }, 'Cancel'),
        h('button', { class: danger ? 'danger' : 'primary', onclick: () => done(true) }, okLabel)),
    ], { onClose: () => resolve(false) });
  });
}

// runJob shows a long task's progress and resolves with its result.
function runJob(jobId, title) {
  return new Promise((resolve, reject) => {
    const status = h('p', {}, h('span', { class: 'spinner' }), ' Working on it. You can leave this open.');
    const log = h('div', { class: 'log' }, '');
    const details = h('details', {}, h('summary', {}, 'Show details'), log);
    const closeBtn = h('button', { class: 'primary', disabled: true }, 'Close');
    let finished = null;
    const close = modal([h('h2', {}, title), status, details, h('div', { class: 'actions' }, closeBtn)], {
      canClose: () => finished !== null,
      onClose: () => finished ? (finished.ok ? resolve(finished.result) : reject(new Error(finished.error))) : null,
    });
    closeBtn.onclick = () => close();
    const poll = async () => {
      try {
        const j = await api('GET', `/api/jobs/${jobId}`);
        log.textContent = j.log || '';
        log.scrollTop = log.scrollHeight;
        if (j.status === 'running') { setTimeout(poll, 1000); return; }
        closeBtn.disabled = false;
        if (j.status === 'done') {
          status.replaceChildren(h('span', { class: 'badge good' }, 'Done'), ' ', lastLine(j.log) || 'Finished.');
          finished = { ok: true, result: j.result };
        } else {
          status.replaceChildren(h('span', { class: 'badge bad' }, 'Failed'), ' ', j.error || 'Something went wrong.');
          details.open = true;
          finished = { ok: false, error: j.error };
        }
      } catch (e) { setTimeout(poll, 2000); }
    };
    poll();
  });
}

// describePorts turns ["443/tcp","443/udp","80/tcp","25565/tcp"] into plain words.
function describePorts(ports) {
  const list = ports || [];
  const parts = ['SSH', 'this panel'];
  const web = list.includes('80/tcp') || list.includes('443/tcp');
  if (web) parts.push('the web ports (80 and 443)');
  const other = list.filter((p) => !['80/tcp', '443/tcp', '443/udp'].includes(p));
  if (other.length) parts.push(other.join(', '));
  return parts.length > 1 ? parts.slice(0, -1).join(', ') + ' and ' + parts[parts.length - 1] : parts[0];
}

function lastLine(s) {
  const lines = (s || '').split('\n').map((l) => l.trim()).filter((l) => l && !l.startsWith('    '));
  return lines.length ? lines[lines.length - 1] : '';
}

function errorBox() {
  const el = h('div', { class: 'error', role: 'alert' });
  el.show = (e) => { el.textContent = e ? (e.message || String(e)) : ''; };
  return el;
}

// here is what the texts call the computer Project OWN runs on; localOnly
// says a name opens only on that computer (NAME.localhost), with no DNS and
// no certificate.
const here = () => { const w = state.me || state.status || {}; return !w.desktop ? 'this server' : w.mac ? 'this Mac' : 'this PC'; };
const localOnly = (domain) => /(^|\.)localhost$/.test(domain || '');
const fmtMB = (mb) => mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${mb} MB`;
const fmtDate = (s) => s ? new Date(s).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' }) : '';
const fmtDay = (s) => s ? new Date(s).toLocaleDateString(undefined, { dateStyle: 'medium' }) : '';
const ago = (s) => {
  if (!s) return 'never';
  const min = Math.round((Date.now() - new Date(s).getTime()) / 60000);
  if (min < 1) return 'just now';
  if (min < 60) return `${min} min ago`;
  if (min < 48 * 60) return `${Math.round(min / 60)} h ago`;
  return `${Math.round(min / 1440)} days ago`;
};

function plural(n, word) {
  return `${n} ${word}${n === 1 ? '' : 's'}`;
}

// phpReady: can a site run on this PHP version? A basic PHP (such as the one
// OpenLiteSpeed brings) counts; the Packages page offers the missing parts.
function phpReady(pk, v) {
  return !!(pk && (pk.installed[`php${v}`] || (pk.partial && pk.partial[`php${v}`])));
}

function meter(used, total, label) {
  const pct = total > 0 ? Math.min(100, Math.round(100 * used / total)) : 0;
  const cls = pct > 90 ? 'meter bad' : pct > 75 ? 'meter warn' : 'meter';
  const bar = h('div', { class: cls, role: 'meter', 'aria-valuenow': pct, 'aria-valuemin': 0, 'aria-valuemax': 100, 'aria-label': label });
  bar.append(h('span', { style: `width:${pct}%` }));
  return bar;
}

function copyButton(text) { // text, or a function that returns it when clicked
  return h('button', { type: 'button', onclick: async () => { try { await navigator.clipboard.writeText(typeof text === 'function' ? text() : text); toast('Copied'); } catch (_) { toast('Select the text and copy it'); } } }, 'Copy');
}

function field(label, input, hint) {
  const id = 'f' + Math.random().toString(36).slice(2, 8);
  input.id = id;
  return h('div', {}, h('label', { for: id }, label), input, hint ? h('div', { class: 'hint' }, hint) : null);
}

function choiceCards(options, selected, onPick) {
  const wrap = h('div', { class: 'grid', role: 'radiogroup' });
  const draw = () => {
    wrap.replaceChildren(...options.map((o) => h('button', {
      type: 'button', role: 'radio', 'aria-checked': o.value === selected ? 'true' : 'false',
      class: 'choice' + (o.value === selected ? ' selected' : ''),
      onclick: () => { selected = o.value; draw(); onPick(o.value); },
    }, h('div', { class: 'title' }, o.title, o.recommended ? h('span', { class: 'recommended' }, 'RECOMMENDED') : null),
      o.text ? h('div', {}, o.text) : null, o.meta ? h('div', { class: 'meta' }, o.meta) : null)));
  };
  draw();
  return wrap;
}

function stepsBar(n, total) {
  return h('div', {}, h('div', { class: 'stepnote' }, `Step ${n} of ${total}`),
    h('div', { class: 'steps' }, Array.from({ length: total }, (_, i) => h('span', { class: i < n ? 'done' : '' }))));
}

// ---------------------------------------------------------------- start

async function boot() {
  try { state.status = await api('GET', '/api/setup/status'); } catch (e) { state.status = { setupDone: true, hasOwner: true }; }
  try { const me = await api('GET', '/api/me'); state.me = me; state.csrf = me.csrf; } catch (_) { state.me = null; }
  window.addEventListener('hashchange', render);
  render();
}

function route() {
  const parts = location.hash.replace(/^#\/?/, '').split('/');
  return { name: parts[0] || '', arg: parts.slice(1).join('/') };
}

async function render() {
  const app = document.getElementById('app');
  const r = route();
  if (r.name === 'link') { app.replaceChildren(await linkSignIn(r.arg)); return; }
  if (r.name === 'reset') { app.replaceChildren(await resetView(r.arg)); return; }
  if (!state.status.hasOwner && state.status.desktop) { app.replaceChildren(desktopHint()); return; }
  if (!state.status.hasOwner) { app.replaceChildren(setupWizard(r.name === 'setup' ? r.arg : '')); return; }
  if (!state.me) { app.replaceChildren(loginView()); return; }
  if (state.me.needTotpSetup) { app.replaceChildren(totpEnroll(true)); return; }
  if (!state.me.setupDone && state.me.role === 'owner') { app.replaceChildren(await setupContinue()); return; }
  app.replaceChildren(await shell(r));
}

function desktopHint() {
  return h('div', { class: 'center' }, h('div', { class: 'card' }, h('div', { class: 'brand' }, h('img', { src: '/icon.svg', alt: '' }), h('span', {}, 'Project OWN', h('small', {}, 'Open Web Node'))),
    h('h1', {}, 'Open it from the app'), h('p', {}, 'This is Project OWN Desktop. Click Open panel in the Project OWN Desktop app to sign in; it makes your account the first time.'),
    h('p', { class: 'muted small' }, 'Or run sudo own desktop-link inside it for a one-time link.')));
}

// Project OWN Desktop signs you in with a one-time link from the app.
async function linkSignIn(token) {
  try {
    const r = await api('POST', '/api/login/link', { token });
    state.csrf = r.csrf;
    state.me = await api('GET', '/api/me'); state.csrf = state.me.csrf;
    state.status = await api('GET', '/api/setup/status');
    history.replaceState(null, '', '#/');
    render();
    return h('div', { class: 'center' }, h('p', {}, h('span', { class: 'spinner' })));
  } catch (e) {
    return h('div', { class: 'center' }, h('div', { class: 'card' }, h('h1', {}, 'That link has run out'),
      h('p', {}, e.message), h('p', { class: 'muted' }, 'Sign-in links work once, for two minutes. Click Open panel in Project OWN Desktop for a new one.')));
  }
}

// ---------------------------------------------------------------- first-run setup

function setupWizard(token) {
  const box = h('div', { class: 'center' });
  const err = errorBox();
  let step = token ? 1 : 0;
  let qr = null;
  const total = 4;

  const draw = () => {
    err.show(null);
    if (step === 0) {
      box.replaceChildren(h('div', { class: 'card' }, h('h1', {}, 'Welcome to Project OWN'),
        h('p', {}, 'To set up this panel, open the setup link the installer printed on the server.'),
        h('p', { class: 'muted' }, 'Lost it? On the server, run: '), h('div', { class: 'secret' }, 'sudo own setup-link')));
      return;
    }
    if (step === 1) {
      const btn = h('button', { class: 'primary', onclick: async () => {
        btn.disabled = true;
        try { await api('POST', '/api/setup/begin', { token }); step = 2; draw(); } catch (e) { err.show(e); btn.disabled = false; }
      } }, 'Start');
      box.replaceChildren(h('div', { class: 'card' }, stepsBar(1, total), h('h1', {}, 'Welcome to Project OWN'),
        h('p', {}, 'This takes about five minutes. You\'ll create your account, turn on two-factor sign-in, and choose what this server is for.'),
        h('p', { class: 'muted' }, 'Everything can be changed later.'), err, h('div', { class: 'actions' }, btn)));
      return;
    }
    if (step === 2) {
      const user = h('input', { type: 'text', autocomplete: 'username', value: 'admin' });
      const pass = h('input', { type: 'password', autocomplete: 'new-password' });
      const pass2 = h('input', { type: 'password', autocomplete: 'new-password' });
      const btn = h('button', { class: 'primary', type: 'submit' }, 'Continue');
      const form = h('form', { onsubmit: async (e) => {
        e.preventDefault();
        if (pass.value !== pass2.value) { err.show(new Error('The two passwords don\'t match.')); return; }
        btn.disabled = true;
        try { qr = await api('POST', '/api/setup/owner', { username: user.value, password: pass.value }); step = 3; draw(); }
        catch (e2) { err.show(e2); btn.disabled = false; }
      } }, field('Username', user), field('Password', pass, 'At least 12 characters. A few words strung together works well.'),
      field('Password again', pass2), err, h('div', { class: 'actions' }, btn));
      box.replaceChildren(h('div', { class: 'card' }, stepsBar(2, total), h('h1', {}, 'Create your account'),
        h('p', {}, 'This is the owner account. It can do everything, so keep the password safe.'), form));
      user.focus();
      return;
    }
    if (step === 3) {
      const code = h('input', { type: 'text', inputmode: 'numeric', autocomplete: 'one-time-code', class: 'code', maxlength: 7 });
      const btn = h('button', { class: 'primary', type: 'submit' }, 'Turn on');
      const form = h('form', { onsubmit: async (e) => {
        e.preventDefault(); btn.disabled = true;
        try {
          const r = await api('POST', '/api/setup/totp', { code: code.value });
          state.csrf = r.csrf;
          state.me = await api('GET', '/api/me'); state.csrf = state.me.csrf;
          state.status.hasOwner = true;
          location.hash = '#/';
          render();
        } catch (e2) { err.show(e2); btn.disabled = false; }
      } }, field('Enter the 6-digit code from the app', code), err, h('div', { class: 'actions' }, btn));
      box.replaceChildren(h('div', { class: 'card' }, stepsBar(3, total), h('h1', {}, 'Turn on two-factor sign-in'),
        h('p', {}, 'Scan this code with an authenticator app, such as Google Authenticator, Microsoft Authenticator, Aegis or 2FAS.'),
        h('img', { class: 'qr', src: qr.qr, alt: 'QR code for your authenticator app' }),
        h('p', { class: 'muted small' }, 'Can\'t scan? Type this key into the app instead:'), h('div', { class: 'secret' }, qr.secret), form));
      code.focus();
    }
  };
  draw();
  return box;
}

// After the owner exists: choose a preset, then the firewall, then done.
async function setupContinue() {
  const box = h('div', { class: 'center', style: 'max-width:760px' });
  const err = errorBox();
  const [presets, sys] = await Promise.all([api('GET', '/api/presets'), api('GET', '/api/system').catch(() => null)]);
  let pick = 'wordpress';
  const memTotal = sys ? sys.memTotalMb : 0;
  const cards = choiceCards(presets.map((p) => ({
    value: p.name, title: p.title, text: p.purpose, recommended: p.name === 'wordpress',
    meta: p.packages.length ? `Uses about ${fmtMB(p.memoryMb)} of memory and ${fmtMB(p.diskMb)} of disk` +
      (memTotal ? (state.me.desktop ? ` (Project OWN may use ${fmtMB(memTotal)} here)` : ` (this server has ${fmtMB(memTotal)})`) : '') : 'Uses almost nothing until you add packages',
  })), pick, (v) => { pick = v; });
  const next = h('button', { class: 'primary', onclick: async () => {
    next.disabled = true; err.show(null);
    try {
      const r = await api('POST', '/api/setup/preset', { preset: pick });
      if (r.job) await runJob(r.job, `Installing what ${here()} needs`);
      if (state.me.desktop) {
        // nobody but this computer reaches it: the firewall goes on without a question
        await api('POST', '/api/setup/finish', {});
        await api('POST', '/api/firewall/confirm', {});
        state.me.setupDone = true;
        location.hash = '#/'; render();
        return;
      }
      box.replaceChildren(firewallStep());
    } catch (e) { err.show(e); next.disabled = false; }
  } }, 'Install and continue');
  box.append(h('div', { class: 'card' }, state.me.desktop ? null : stepsBar(4, 4), h('h1', {}, state.me.desktop ? `What will you build on ${here()}?` : 'What will this server do?'),
    h('p', {}, 'Pick a starting point. Only what it needs gets installed; you can add or remove anything later in Packages.'),
    cards, err, h('div', { class: 'actions' }, next)));
  return box;
}

function firewallStep() {
  const err = errorBox();
  const body = h('div', {});
  const btn = h('button', { class: 'primary', onclick: async () => {
    btn.disabled = true; err.show(null);
    try {
      const r = await api('POST', '/api/setup/finish', {});
      await api('POST', '/api/firewall/confirm', {});
      const fw = await api('GET', '/api/firewall').catch(() => null);
      body.replaceChildren(h('div', { class: 'notice good' }, 'The firewall is on. Open to the internet: ', describePorts(r.firewall.ports), '.'),
        r.kept && r.kept.length ? h('p', { class: 'small' }, `Kept open because this server's old firewall allowed them: ${r.kept.join(', ')}. You can close them on the Firewall page.`) : '',
        fw ? cloudNote(fw.status) || '' : '');
      state.me.setupDone = true;
      btn.textContent = 'Go to the dashboard';
      btn.disabled = false;
      btn.onclick = () => { location.hash = '#/'; render(); };
    } catch (e) { err.show(e); btn.disabled = false; }
  } }, 'Turn on the firewall');
  return h('div', { class: 'card' }, h('h1', {}, 'Lock the doors'),
    h('p', {}, 'The firewall blocks everything except what this server needs: SSH (so you\'re never locked out), this panel, and the web ports for your sites.'),
    h('p', { class: 'muted' }, 'If the panel can\'t be reached after the change, the old rules come back by themselves after 90 seconds.'),
    body, err, h('div', { class: 'actions' }, btn));
}

// ---------------------------------------------------------------- sign in

function loginView() {
  const box = h('div', { class: 'center' });
  const err = errorBox();
  const user = h('input', { type: 'text', autocomplete: 'username' });
  const pass = h('input', { type: 'password', autocomplete: 'current-password' });
  const code = h('input', { type: 'text', inputmode: 'numeric', autocomplete: 'one-time-code', class: 'code', maxlength: 7 });
  const codeField = field('Two-factor code', code, 'The 6-digit code from your authenticator app.');
  codeField.hidden = true;
  const btn = h('button', { class: 'primary', type: 'submit' }, 'Sign in');
  const form = h('form', { onsubmit: async (e) => {
    e.preventDefault(); btn.disabled = true; err.show(null);
    try {
      const r = await api('POST', '/api/login', { username: user.value, password: pass.value, code: code.value });
      if (r.needCode) { codeField.hidden = false; code.focus(); btn.disabled = false; return; }
      state.csrf = r.csrf;
      state.me = await api('GET', '/api/me'); state.csrf = state.me.csrf;
      render();
    } catch (e2) { err.show(e2); btn.disabled = false; }
  } }, field('Username', user), field('Password', pass), codeField, err, h('div', { class: 'actions' }, btn));
  box.append(h('div', { class: 'card' }, h('div', { class: 'brand' }, h('img', { src: '/icon.svg', alt: '' }), h('span', {}, 'Project OWN', h('small', {}, 'Open Web Node'))),
    h('h1', {}, 'Sign in'), state.status.desktop ? h('p', { class: 'muted small' }, 'On Project OWN Desktop, click Open panel in the app to sign in without a password.') : null, form,
    h('details', { class: 'small', style: 'margin-top:1rem' }, h('summary', {}, 'Forgot your password, or lost your two-factor phone?'),
      h('p', {}, 'Ask an owner or admin to set a new one for you (People, then Edit).'),
      h('p', {}, 'If you can run commands on the server, get a one-time link there: ', h('span', { class: 'mono' }, 'sudo own reset-password YOUR-NAME')))));
  setTimeout(() => user.focus(), 0);
  return box;
}

// resetView sets a new password with a one-time link from sudo own reset-password.
async function resetView(token) {
  const brand = h('div', { class: 'brand' }, h('img', { src: '/icon.svg', alt: '' }), h('span', {}, 'Project OWN', h('small', {}, 'Open Web Node')));
  let who;
  try { who = await api('POST', '/api/reset/check', { token }); } catch (e) {
    return h('div', { class: 'center' }, h('div', { class: 'card' }, brand, h('h1', {}, 'That link has run out'), h('p', {}, e.message)));
  }
  const err = errorBox();
  const pass = h('input', { type: 'password', autocomplete: 'new-password', minlength: 12 });
  const again = h('input', { type: 'password', autocomplete: 'new-password' });
  const btn = h('button', { class: 'primary', type: 'submit' }, 'Set the new password');
  const card = h('div', { class: 'card' }, brand, h('h1', {}, `A new password for ${who.username}`),
    h('p', { class: 'small' }, 'This link works once.', who.desktop ? '' : ' Two-factor sign-in is cleared too: if you\'re an owner or admin, you\'ll set it up again as you sign in.'),
    h('form', { onsubmit: async (e) => {
      e.preventDefault(); err.show(null);
      if (pass.value !== again.value) { err.show(new Error('The two passwords aren\'t the same.')); return; }
      btn.disabled = true;
      try {
        await api('POST', '/api/reset', { token, password: pass.value });
        state.me = null;
        card.replaceChildren(brand, h('h1', {}, 'Password set'), h('p', {}, `Sign in as ${who.username} with your new password.`),
          h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { history.replaceState(null, '', '#/'); render(); } }, 'Sign in')));
      } catch (e2) { err.show(e2); btn.disabled = false; }
    } }, field('New password', pass, '12 characters or more.'), field('The same again', again), err, h('div', { class: 'actions' }, btn)));
  setTimeout(() => pass.focus(), 0);
  return h('div', { class: 'center' }, card);
}

function totpEnroll(required) {
  const box = h('div', { class: 'center' });
  const err = errorBox();
  const inner = h('div', {}, h('p', {}, h('span', { class: 'spinner' })));
  box.append(h('div', { class: 'card' }, h('h1', {}, 'Turn on two-factor sign-in'),
    required ? h('p', {}, 'Owners and admins need two-factor sign-in before they can use the panel.') : null, inner, err));
  api('POST', '/api/me/totp/begin', {}).then((r) => {
    const code = h('input', { type: 'text', inputmode: 'numeric', class: 'code', maxlength: 7, autocomplete: 'one-time-code' });
    const btn = h('button', { class: 'primary', type: 'submit' }, 'Turn on');
    inner.replaceChildren(
      h('p', {}, 'Scan this with your authenticator app, then enter the code it shows.'),
      h('img', { class: 'qr', src: r.qr, alt: 'QR code for your authenticator app' }),
      h('div', { class: 'secret' }, r.secret),
      h('form', { onsubmit: async (e) => {
        e.preventDefault(); btn.disabled = true;
        try { await api('POST', '/api/me/totp/verify', { code: code.value }); state.me = await api('GET', '/api/me'); toast('Two-factor sign-in is on'); location.hash = '#/'; render(); }
        catch (e2) { err.show(e2); btn.disabled = false; }
      } }, field('Code', code), h('div', { class: 'actions' }, btn)));
    code.focus();
  }).catch((e) => err.show(e));
  return box;
}

// ---------------------------------------------------------------- main layout

// Icons for the sidebar and buttons: plain line drawings, made with the
// DOM (no markup strings).
const ICONS = {
  gauge: 'M4 17a8 8 0 1 1 16 0M12 17l4-5',
  globe: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM3 12h18M12 3c2.5 2.6 3.8 5.6 3.8 9s-1.3 6.4-3.8 9c-2.5-2.6-3.8-5.6-3.8-9S9.5 5.6 12 3z',
  grid: 'M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z',
  db: 'M5 6c0 1.7 3.1 3 7 3s7-1.3 7-3-3.1-3-7-3-7 1.3-7 3zM5 6v12c0 1.7 3.1 3 7 3s7-1.3 7-3V6M5 12c0 1.7 3.1 3 7 3s7-1.3 7-3',
  mail: 'M3 6h18v12H3zM3.5 6.5l8.5 6.5 8.5-6.5',
  restore: 'M4 12a8 8 0 1 0 2.4-5.7M4 4v4.5h4.5M12 8v4l3 2',
  box: 'M12 3l8 4.5v9L12 21l-8-4.5v-9zM4 7.5l8 4.5 8-4.5M12 12v9',
  shield: 'M12 3l7.5 3v5.5c0 4.4-3.1 8.2-7.5 9.5-4.4-1.3-7.5-5.1-7.5-9.5V6zM9 12l2.2 2.2L15.5 10',
  wifi: 'M2.5 9a14 14 0 0 1 19 0M5.5 12.5a9.5 9.5 0 0 1 13 0M8.6 16a5 5 0 0 1 6.8 0M12 19h.01',
  lock: 'M5 10.5h14v10H5zM8 10.5V8a4 4 0 0 1 8 0v2.5',
  pulse: 'M3 12h4l2.5-6 5 12 2.5-6h4',
  users: 'M9 11.2a3.2 3.2 0 1 0 0-6.4 3.2 3.2 0 0 0 0 6.4zM3 20c.6-3.4 3-5.2 6-5.2s5.4 1.8 6 5.2M17 11.4a2.4 2.4 0 1 0 0-4.8M16.5 14.3c2.3.3 3.9 1.9 4.5 4.7',
  key: 'M14.5 9.5a4.5 4.5 0 1 1-1.3-3.2M14.5 9.5L21 16v3h-3v-2h-2v-2h-2l-1.3-1.3',
  list: 'M8 6h12M8 12h12M8 18h12M4 6h.01M4 12h.01M4 18h.01',
  user: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4 21c.8-4 4-6 8-6s7.2 2 8 6',
  sun: 'M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.2 5.2l1.4 1.4M17.4 17.4l1.4 1.4M5.2 18.8l1.4-1.4M17.4 6.6l1.4-1.4',
  moon: 'M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z',
  out: 'M15 4h4a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1h-4M10 16l4-4-4-4M14 12H4',
  plus: 'M12 5v14M5 12h14',
};

function icon(name) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  const p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
  p.setAttribute('d', ICONS[name] || '');
  svg.append(p);
  return svg;
}

// Light or dark: follows the device until you choose, and remembers.
function theme() {
  const t = document.documentElement.dataset.theme;
  return t || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
}
function setTheme(t) {
  document.documentElement.dataset.theme = t;
  try { localStorage.setItem('own-theme', t); } catch (_) { /* private window */ }
}
try { const t = localStorage.getItem('own-theme'); if (t === 'light' || t === 'dark') document.documentElement.dataset.theme = t; } catch (_) { /* private window */ }

// The sidebar: [route, label, admin only, icon], or ['group', label].
const NAV = [
  ['group', 'Hosting'],
  ['', 'Dashboard', false, 'gauge'], ['sites', 'Sites', false, 'globe'], ['apps', 'Apps', true, 'grid'], ['databases', 'Databases', false, 'db'],
  ['mail', 'Email', false, 'mail'], ['backups', 'Backups', true, 'restore'],
  ['group', 'Server'],
  ['packages', 'Packages', true, 'box'], ['firewall', 'Firewall', true, 'shield'], ['remote', 'Remote access', true, 'wifi'],
  ['security', 'Security', true, 'lock'], ['doctor', 'Doctor', true, 'pulse'],
  ['group', 'People'],
  ['people', 'People', true, 'users'], ['tokens', 'API tokens', false, 'key'], ['activity', 'Activity', true, 'list'], ['account', 'Your account', false, 'user'],
];

async function shell(r) {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  // Drop admin-only links, then any group left with nothing in it.
  const items = NAV.filter((n) => n[0] === 'group' || !n[2] || admin).filter((n, i, all) => n[0] !== 'group' || (all[i + 1] && all[i + 1][0] !== 'group'));
  const isActive = (n) => r.name === n[0] || (n[0] === 'sites' && (r.name === 'site' || r.name === 'add-site' || r.name === 'add-balancer' || r.name === 'bin' || r.name === 'import'));
  const nav = h('nav', { class: 'nav', 'aria-label': 'Main' }, items.map((n) => n[0] === 'group'
    ? h('div', { class: 'group' }, n[1])
    : h('a', { href: '#/' + n[0], class: isActive(n) ? 'active' : '', 'aria-current': isActive(n) ? 'page' : null }, icon(n[3]), h('span', {}, n[1]))));
  const out = h('button', { class: 'iconbtn', title: 'Sign out', 'aria-label': 'Sign out', onclick: async () => { await api('POST', '/api/logout', {}).catch(() => {}); state.me = null; render(); } }, icon('out'));
  const mode = h('button', { class: 'iconbtn', title: 'Switch between light and dark', 'aria-label': 'Switch between light and dark',
    onclick: () => { setTheme(theme() === 'dark' ? 'light' : 'dark'); mode.replaceChildren(icon(theme() === 'dark' ? 'sun' : 'moon')); } }, icon(theme() === 'dark' ? 'sun' : 'moon'));
  const me = h('div', { class: 'me' }, h('div', { class: 'avatar', 'aria-hidden': 'true' }, (state.me.username || '?').slice(0, 1)),
    h('div', { class: 'who' }, h('b', { title: state.me.username }, state.me.username), h('span', { class: 'role' }, state.me.role)), h('div', { class: 'tools' }, mode, out));
  const side = h('aside', { class: 'side' }, h('a', { class: 'brand', href: '#/', style: 'text-decoration:none;color:inherit' }, h('img', { src: '/icon.svg', alt: '' }), h('span', {}, 'Project OWN', h('small', {}, 'Open Web Node'))),
    state.me.desktop ? h('div', { class: 'badge accent where', title: 'Project OWN Desktop: only this computer can reach this panel' }, `On ${here()}`) : null, nav, me);
  const main = h('main', { class: 'main' }, h('p', {}, h('span', { class: 'spinner' })));
  const views = { '': dashboard, sites: sitesView, apps: appsView, site: siteView, 'add-site': addSiteWizard, 'add-balancer': balancerBuilder, bin: binView, databases: databasesView, mail: mailView, backups: backupsView, import: importView,
    packages: packagesView, firewall: firewallView, remote: remoteView, security: securityView, doctor: doctorView, people: peopleView, tokens: tokensView, activity: activityView, account: accountView };
  const view = views[r.name] || dashboard;
  view(r.arg).then((el) => main.replaceChildren(el)).catch((e) => main.replaceChildren(h('div', { class: 'notice bad' }, e.message)));
  // On a phone the menu is one row to swipe: it starts at the page it's on.
  requestAnimationFrame(() => { const on = nav.querySelector('.active'); if (on) nav.scrollLeft = on.offsetLeft - 48; });
  return h('div', { class: 'shell' }, side, main);
}

function pageTop(title, sub, ...actions) {
  return h('div', { class: 'topline' }, h('div', {}, h('h1', {}, title), sub ? h('p', { class: 'muted' }, sub) : null), h('div', { class: 'row' }, actions));
}

// ---------------------------------------------------------------- dashboard

async function dashboard() {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const [sys, sites, checks] = await Promise.all([api('GET', '/api/system'), api('GET', '/api/sites'),
    admin ? api('GET', '/api/doctor').catch(() => []) : Promise.resolve([])]);
  const problems = checks.filter((c) => c.level === 'bad' || c.level === 'warn'), notes = checks.filter((c) => c.level === 'info');
  const memUsed = sys.memTotalMb - sys.memAvailMb, diskUsed = sys.diskTotalMb - sys.diskFreeMb;
  const pct = (a, b) => b > 0 ? Math.round(100 * a / b) : 0;
  const attention = h('div', { class: 'card' }, h('div', { class: 'spread' }, h('h2', { style: 'margin:0' }, 'Needs attention'),
    problems.length ? h('a', { class: 'small', href: '#/doctor' }, 'Open Doctor') : null),
  problems.length === 0 ? h('p', { style: 'margin:.7rem 0 0' }, h('span', { class: 'badge good' }, 'All good'), ' Nothing needs your attention right now.')
    : problems.slice(0, 6).map((c) => h('div', { class: `notice ${c.level}` }, h('strong', {}, c.title), c.fix ? h('div', { class: 'small' }, c.fix) : null)),
  problems.length > 6 ? h('a', { href: '#/doctor' }, `See all ${problems.length}`) : null,
  notes.map((c) => h('p', { class: 'small muted', style: 'margin:.7rem 0 0' }, c.title, '. ', h('a', { href: '#/doctor' }, 'More'))));
  const tile = (label, big, unit, sub, extra, href) => h(href ? 'a' : 'div', { class: 'tile', href: href || null },
    h('div', { class: 'label' }, label), h('div', { class: 'big' }, big, unit ? h('small', {}, unit) : null), sub ? h('div', { class: 'sub' }, sub) : null, extra);
  const health = !admin ? null : problems.length === 0 ? tile('Health', 'Good', '', 'Doctor found nothing to fix', null, '#/doctor')
    : tile('Health', String(problems.length), problems.length === 1 ? 'thing' : 'things', 'to look at, in Doctor', null, '#/doctor');
  return h('div', {}, pageTop('Dashboard', `${sys.hostname || 'This server'} · ${sys.os || ''}`,
    admin ? h('a', { class: 'btn primary', href: '#/add-site' }, 'Add a site') : null),
  h('div', { class: 'tiles' },
    tile('Memory', String(pct(memUsed, sys.memTotalMb)), '%', `${fmtMB(memUsed)} of ${fmtMB(sys.memTotalMb)} in use`, meter(memUsed, sys.memTotalMb, 'Memory used')),
    tile('Disk', String(pct(diskUsed, sys.diskTotalMb)), '%', `${fmtMB(sys.diskFreeMb)} free of ${fmtMB(sys.diskTotalMb)}`, meter(diskUsed, sys.diskTotalMb, 'Disk used')),
    tile('Sites', String(sites.length), '', sites.length ? 'Open the list' : 'None yet', null, '#/sites'),
    health),
  admin ? attention : null,
  sites.length === 0 && admin ? h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Next: add your first site'),
    h('p', {}, `A site is a domain such as ${state.me.desktop ? 'shop.localhost' : 'shop.example.com'} with its own folder, PHP version and database.`),
    h('a', { class: 'btn', href: '#/add-site' }, 'Add a site')) : null,
  admin ? updateCard() : null);
}

// updateCard shows the running version and, on request, whether a newer
// release is out. GitHub is only asked when someone clicks.
function updateCard() {
  const owner = state.me.role === 'owner';
  const card = h('div', { class: 'card' });
  const err = errorBox();
  const draw = (u) => {
    const parts = [h('div', { class: 'spread' }, h('strong', {}, 'Project OWN'), h('span', { class: 'muted small' }, `version ${u.current}`))];
    const un = u.undone;
    if (un) {
      parts.push(h('div', { class: un.back ? 'notice warn' : 'notice bad' },
        un.back
          ? [h('strong', {}, `The update to ${un.to} was undone. `), `It didn't work: ${un.reason}. Project OWN went back to ${un.from} by itself, ${ago(un.at)}. Nothing else needs doing.`]
          : [h('strong', {}, `The update to ${un.to} didn't work, and going back didn't either. `), `${un.reason}. On the server, run sudo journalctl -t own-update-watch to see what happened.`],
        un.log ? h('details', {}, h('summary', {}, 'What the panel and helper last wrote'), h('div', { class: 'log' }, un.log)) : null,
        owner ? h('div', { style: 'margin-top:8px' }, h('button', { class: 'small', onclick: async () => {
          try { draw(await api('DELETE', '/api/update/undone')); } catch (e) { err.show(e); }
        } }, 'Hide this')) : null));
    }
    if (u.latest && u.newer) {
      parts.push(h('div', { class: 'notice warn' }, h('strong', {}, `${u.latest.tag} is out. `),
        h('a', { href: u.latest.url, target: '_blank', rel: 'noopener noreferrer' }, 'What\'s new')),
      u.latest.notes ? h('details', {}, h('summary', {}, 'Release notes'), h('div', { class: 'log' }, u.latest.notes)) : null,
      owner ? h('button', { class: 'primary', onclick: async () => {
        if (!(await confirmBox(`Update to ${u.latest.tag}?`, `Your sites keep running. The panel restarts for a few seconds and you stay signed in. If the new version doesn't come up properly, it goes back to ${u.current} by itself.`, 'Update'))) return;
        try {
          const r = await api('POST', '/api/update', { tag: u.latest.tag });
          await runJob(r.job, `Updating to ${u.latest.tag}`);
          card.replaceChildren(h('p', {}, h('span', { class: 'spinner' }), ' Restarting the panel...'),
            h('p', { class: 'small muted' }, `If ${u.latest.tag} doesn't come up properly, Project OWN goes back to ${u.current} by itself within a few minutes, and says why here.`));
          const want = u.latest.tag.replace(/^v/, '');
          let wentDown = false;
          for (let i = 0; i < 110; i++) {
            await new Promise((res) => setTimeout(res, 2000));
            try {
              const hl = await api('GET', '/api/health');
              // back on the new version; or, after a restart, on the old one: undone, and the card says why
              if (hl.version === want || (wentDown && hl.version === u.current)) { location.reload(); return; }
            } catch (_) { wentDown = true; /* restarting */ }
          }
          location.reload();
        } catch (e) { err.show(e); }
      } }, `Update to ${u.latest.tag}`) : h('p', { class: 'small muted' }, 'The owner can install it.'));
    } else if (u.latest) {
      parts.push(h('p', { class: 'small' }, h('span', { class: 'badge good' }, 'Up to date'), ` Checked ${ago(u.checkedAt)}.`));
    }
    const l = u.appList;
    if (l) {
      parts.push(h('p', { class: 'small muted' }, `Versions of apps and languages: as of ${fmtDay(l.made)}${l.from === 'own' ? ', with your own over them (/etc/own/app-list.json)' : ''}.`));
      if (l.error) parts.push(h('div', { class: 'notice warn small' }, h('strong', {}, 'The newest list of versions couldn\'t be had. '), l.error));
      (l.problems || []).forEach((p) => parts.push(h('div', { class: 'notice warn small' }, h('strong', {}, 'In your own /etc/own/app-list.json: '), p)));
    }
    parts.push(h('div', { class: 'row' },
      h('button', { onclick: async () => { err.show(null); try { draw(await api('POST', '/api/update/check', {})); } catch (e) { err.show(e); } } }, 'Check for updates'),
      owner ? h('label', { class: 'small' }, h('input', { type: 'checkbox', checked: u.autoCheck, onchange: async (e) => {
        try { draw(await api('PUT', '/api/update/settings', { autoCheck: e.target.checked })); } catch (e2) { err.show(e2); }
      } }), ' Check once a day') : null), err);
    card.replaceChildren(...parts.filter(Boolean));
  };
  card.append(h('p', { class: 'muted small' }, h('span', { class: 'spinner' })));
  api('GET', '/api/update').then(draw).catch(() => card.remove());
  return card;
}

// ---------------------------------------------------------------- sites

async function sitesView() {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const sites = await api('GET', '/api/sites');
  const table = sites.length === 0 ? h('div', { class: 'empty' }, 'No sites yet.')
    : h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Site'), h('th', {}, 'Type'), h('th', {}, 'Backups'), h('th', {}, 'Your access'))),
      h('tbody', {}, sites.map((s) => h('tr', {},
        h('td', {}, h('a', { href: `#/site/${s.id}` }, s.domain), s.aliases && s.aliases.length ? h('div', { class: 'small muted' }, s.aliases.join(', ')) : null),
        h('td', {}, s.kind === 'php' ? `PHP ${s.phpVersion}` : isApp(s.kind) ? `${runtimeTitle(s.kind, s.runtime)}${s.worker ? ' worker' : ''}` : s.kind === 'proxy' ? 'App' : s.kind === 'balancer' ? 'Load balancer' : 'Static'),
        h('td', { class: 'small' }, s.plan ? `${s.plan.schedule}, last ${ago(s.plan.lastOk)}` : 'off'),
        h('td', {}, h('span', { class: 'badge accent' }, s.level))))));
  return h('div', {}, pageTop('Sites', 'Each site has its own folder, its own PHP and its own backups.',
    admin ? h('a', { class: 'btn', href: '#/bin' }, 'Bin') : null, state.me.role === 'owner' ? h('a', { class: 'btn', href: '#/import' }, 'Import from cPanel') : null, admin ? h('a', { class: 'btn primary', href: '#/add-site' }, 'Add a site') : null),
  h('div', { class: 'card' }, table));
}

async function addSiteWizard() {
  const [pk, rt] = await Promise.all([api('GET', '/api/packages').catch(() => ({ installed: {} })), api('GET', '/api/runtimes').catch(() => ({ kinds: [] }))]);
  const phpVersions = ['8.5', '8.4', '8.3', '8.2', '8.1'].filter((v) => phpReady(pk, v));
  const data = { domain: '', www: !state.me.desktop, kind: 'php', phpVersion: phpVersions[0] || '8.4', database: true };
  const box = h('div', { class: 'card', style: 'max-width:680px' });
  const err = errorBox();
  let step = 1;
  const total = 4;
  const nav = (back, next, nextLabel = 'Continue') => h('div', { class: 'actions' },
    back ? h('button', { type: 'button', onclick: () => { step--; draw(); } }, 'Back') : h('a', { class: 'btn', href: '#/sites' }, 'Cancel'),
    h('button', { class: 'primary', type: 'submit' }, nextLabel));
  const draw = () => {
    err.show(null);
    if (step === 1) {
      const d = h('input', { type: 'text', placeholder: state.me.desktop ? 'shop.localhost' : 'shop.example.com', value: data.domain, autocapitalize: 'off', spellcheck: 'false' });
      const www = h('input', { type: 'checkbox', checked: data.www });
      const worker = h('input', { type: 'checkbox', checked: !!data.worker });
      const wwwRow = h('label', { class: 'check' }, www, h('span', {}, 'Also answer on the www. version'));
      const label = h('span', {}, 'Domain');
      const flip = () => { wwwRow.hidden = worker.checked; d.placeholder = worker.checked ? 'mybot' : (state.me.desktop ? 'shop.localhost' : 'shop.example.com'); label.textContent = worker.checked ? 'Name' : 'Domain'; };
      worker.addEventListener('change', flip);
      box.replaceChildren(stepsBar(1, total), h('h1', {}, 'Which domain?'),
        h('form', { onsubmit: (e) => { e.preventDefault(); data.domain = d.value.trim().toLowerCase(); data.www = www.checked && !worker.checked; data.worker = worker.checked;
          if (data.worker) {
            data.domain = data.domain.replace(/\.worker$/, '');
            if (!/^[a-z0-9][a-z0-9-]{0,40}$/.test(data.domain)) { err.show(new Error('Give it a short name: letters, digits and -')); return; }
            if (!isApp(data.kind)) data.kind = 'node';
          } else if (!/^[a-z0-9.-]+\.[a-z]{2,}$/.test(data.domain)) { err.show(new Error('Enter a domain such as shop.example.com')); return; }
          step = 2; draw(); } },
        h('label', { class: 'field' }, label, d, h('div', { class: 'hint' }, state.me.desktop ? `On ${here()}, use a name ending in .localhost, such as shop.localhost: browsers open it here with no setup. A real domain works too, through a share link or a tunnel.`
          : 'You can add the site now and point the domain at this server later.')),
        wwwRow,
        h('label', { class: 'check' }, worker, h('span', {}, 'It has no website: a bot or a worker', h('div', { class: 'hint' }, 'Such as a Discord or Telegram bot, or a queue worker. It runs and restarts like any app, deploys from Git, and keeps its token in its settings, with no domain.'))),
        err, nav(false)));
      flip();
      d.focus();
    } else if (step === 2) {
      box.replaceChildren(stepsBar(2, total), h('h1', {}, 'What kind of site?'),
        h('form', { onsubmit: (e) => { e.preventDefault();
          if (data.kind === 'balancer') { state.lbDraft = { domain: data.domain, www: data.www }; location.hash = '#/add-balancer'; return; }
          if (data.worker && !isApp(data.kind)) data.kind = 'node'; data.start = ''; step = data.kind === 'static' ? 4 : 3; draw(); } },
          choiceCards([
            data.worker ? null : { value: 'php', title: 'PHP site', text: 'WordPress, Laravel, or any PHP app.', recommended: true },
            data.worker ? null : { value: 'static', title: 'Static site', text: 'Plain HTML, or a built React, Vue or Astro site. No PHP.' },
            { value: 'node', title: 'Node.js app', text: 'Express, Next.js, Nuxt, NestJS, discord.js and the like. Choose its Node.js version.', recommended: data.worker },
            { value: 'python', title: 'Python app', text: 'Django, Flask, FastAPI, discord.py and the like, in its own environment. Choose its Python version.' },
            { value: 'ruby', title: 'Ruby app', text: 'Rails, Sinatra, Hanami and the like, with Bundler and the site\'s own gems. Choose its Ruby version.' },
            { value: 'bun', title: 'Bun app', text: 'JavaScript and TypeScript on Bun: Elysia, Hono, or any Bun script.' },
            { value: 'deno', title: 'Deno app', text: 'TypeScript on Deno, with deno task or deno run.' },
            { value: 'go', title: 'Go app', text: 'Built from Git with go build, then run.' },
            { value: 'java', title: 'Java app', text: 'Spring Boot or any runnable jar, on Eclipse Temurin.' },
            { value: 'command', title: 'Any command', text: 'Anything else the server can run, such as a script or a program you upload.' },
            data.worker ? null : { value: 'proxy', title: 'An app you run yourself', text: 'Anything that listens on a port on this server. For ready-made apps, see Apps.' },
            data.worker ? null : { value: 'balancer', title: 'Load balancer', text: 'Share visitors between several servers, with health checks and failover. A guide walks you through it and proves it works.' },
          ].filter(Boolean), data.kind, (v) => { data.kind = v; }), nav(true)));
    } else if (step === 3 && isApp(data.kind)) {
      const k = (rt.kinds.find((x) => x.kind.name === data.kind) || {}).kind || {};
      const lines = (rt.kinds.find((x) => x.kind.name === data.kind) || {}).lines || [];
      const own = k.system ? [h('option', { value: '' }, `The server's own ${k.title}${pk.installed && pk.installed[k.package || k.name] ? '' : ' (installed with the site)'}`)] : [];
      const version = lines.length || own.length ? h('select', {}, lines.map((l) => h('option', { value: `${data.kind}@${l}`, selected: data.runtime === `${data.kind}@${l}` ? 'selected' : null }, `${k.title} ${l}`)), own) : null;
      const start = h('input', { type: 'text', value: data.start || k.start || '', autocapitalize: 'off', spellcheck: 'false' });
      const db = h('input', { type: 'checkbox', checked: !!data.appDb });
      // Rails and Django apps mostly expect PostgreSQL
      const engine = enginePicker(data.dbEngine || (data.kind === 'ruby' || data.kind === 'python' ? 'postgresql' : 'mariadb'));
      const hints = {
        node: 'Runs in the app\'s folder. A website listens on the port in process.env.PORT. Examples: npm start, node server.js, node bot.js.',
        python: 'Runs in the app\'s folder, with the site\'s own environment first in the path. A website listens on 127.0.0.1 and $PORT. Examples: python bot.py, gunicorn --bind 127.0.0.1:$PORT app:app.',
        ruby: 'Runs in the app\'s folder, with the site\'s own gems, in production (RAILS_ENV and RACK_ENV). A website listens on 127.0.0.1 and $PORT. Examples: bundle exec puma -b tcp://127.0.0.1:$PORT, bin/rails server.',
        bun: 'Examples: bun run start, bun index.ts. A website listens on process.env.PORT.',
        deno: 'Examples: deno task start, deno run --allow-net --allow-env main.ts. A website listens on Deno.env.get("PORT").',
        go: 'Deploy builds it (go build -o app .); this runs it. A website listens on the port in $PORT.',
        java: 'Examples: java -jar app.jar, java -jar target/app.jar. A website listens on $PORT (server.port=${PORT} for Spring Boot).',
        command: 'Runs in the app\'s folder as the site\'s own user, such as ./start.sh or ./myprogram. A website listens on 127.0.0.1 and $PORT.',
      };
      box.replaceChildren(stepsBar(3, total), h('h1', {}, `${k.title || 'App'}${data.worker ? ' worker' : ' app'}`),
        h('form', { onsubmit: (e) => { e.preventDefault(); data.start = start.value.trim(); data.appDb = db.checked; data.dbEngine = engine.value; data.runtime = version ? version.value : ''; step = 4; draw(); } },
          version ? field('Version', version, k.name === 'ruby' ? "Each version is Ruby's official source, checked and built on this server once for every site that uses it (about 5 to 15 minutes the first time). Or run it on the server's own Ruby package." : k.system ? `Each version is an official build, downloaded once and checked. Or run it on the server's own ${k.title} package.` : 'An official build, downloaded once for every site that uses it, and checked against its published checksum.') : null,
          field('Start command', start, hints[data.kind] + (data.worker ? ' A worker needs no port.' : '')),
          h('label', { class: 'check' }, db, h('span', {}, 'Create a database for this app', h('div', { class: 'hint' }, 'Its password is shown once at the end, with its DATABASE_URL; add it to the app\'s settings.'))),
          field('Database engine', engine, 'Installed with the site if the server doesn\'t have it yet.'),
          err, nav(true)));
    } else if (step === 3 && data.kind === 'proxy') {
      const port = h('input', { type: 'number', min: 1024, max: 65535, value: data.proxyPort || 3000, style: 'max-width:10rem' });
      box.replaceChildren(stepsBar(3, total), h('h1', {}, 'Which port?'),
        h('form', { onsubmit: (e) => { e.preventDefault(); data.proxyPort = +port.value; step = 4; draw(); } },
          field('The port your app listens on', port, 'Run the app so it listens on 127.0.0.1 and this port. The site forwards visitors to it, with HTTPS and WebSockets.'),
          err, nav(true)));
    } else if (step === 3) {
      const sel = h('select', {}, ['8.5', '8.4', '8.3', '8.2', '8.1'].map((v) => h('option', { value: v, selected: v === data.phpVersion ? 'selected' : null },
        `PHP ${v}${phpVersions.includes(v) ? '' : ' (not installed)'}`)));
      const db = h('input', { type: 'checkbox', checked: data.database });
      const engine = enginePicker(data.dbEngine || 'mariadb');
      box.replaceChildren(stepsBar(3, total), h('h1', {}, 'PHP and database'),
        h('form', { onsubmit: (e) => { e.preventDefault();
          if (!phpVersions.includes(sel.value)) { err.show(new Error(`PHP ${sel.value} isn't installed yet. Pick another version, or install it from Packages first.`)); return; }
          data.phpVersion = sel.value; data.database = db.checked; data.dbEngine = engine.value; step = 4; draw(); } },
          field('PHP version', sel, 'The newest is usually best. Each site can have its own version.'),
          h('label', { class: 'check' }, db, h('span', {}, 'Create a database for this site', h('div', { class: 'hint' }, 'WordPress and Laravel need one. Its password is shown once at the end.'))),
          field('Database engine', engine, 'WordPress needs MariaDB. Laravel and most frameworks work with either.'),
          err, nav(true)));
    } else {
      const app = isApp(data.kind);
      const wantDb = (data.kind === 'php' && data.database) || (app && data.appDb);
      const type = app ? `${runtimeTitle(data.kind, data.runtime)}${data.worker ? ' worker (no website)' : ' app'}, started with: ${data.start}`
        : { php: `PHP ${data.phpVersion}`, proxy: `An app on port ${data.proxyPort}`, static: 'Static' }[data.kind];
      const rows = [[data.worker ? 'Name' : 'Domain', data.domain + (data.www ? ` (and www.${data.domain})` : '')], ['Type', type],
        ['Database', wantDb ? `Yes, ${engineTitle(data.dbEngine)}, created for you` : 'No'], ['Backups', 'Daily, keeping the last 14']];
      box.replaceChildren(stepsBar(4, total), h('h1', {}, 'Ready to add'),
        h('table', {}, h('tbody', {}, rows.map(([k, v]) => h('tr', {}, h('th', {}, k), h('td', {}, v))))),
        h('form', { onsubmit: async (e) => {
          e.preventDefault();
          try {
            const r = await api('POST', '/api/sites', { domain: data.domain, www: data.www, kind: data.kind, phpVersion: data.kind === 'php' ? data.phpVersion : '',
              proxyPort: data.kind === 'proxy' ? data.proxyPort : 0, start: app ? data.start : '', runtime: app ? data.runtime || '' : '', worker: !!data.worker, database: wantDb, databaseEngine: wantDb ? data.dbEngine || 'mariadb' : '' });
            const res = await runJob(r.job, `Adding ${data.domain}`);
            showSiteCreated(data.domain, r.siteId, res);
          } catch (e2) { err.show(e2); }
        } }, err, nav(true, true, 'Add the site')));
    }
  };
  draw();
  return h('div', {}, box);
}

// ---------------------------------------------------------------- load balancer builder

// probeList shows what testing backends found, each with what to do.
function probeList(sum) {
  return h('div', {},
    h('div', { class: 'opts' }, sum.probes.map((p) => h('div', { class: 'opt' },
      h('div', {}, h('strong', { class: 'mono' }, p.address),
        p.ok ? h('div', { class: 'small' }, `Answered ${p.status} in ${p.millis} ms`) : h('div', { class: 'small' }, p.problem),
        !p.ok && p.advice ? h('div', { class: 'small muted' }, 'What to do: ', p.advice) : null),
      h('span', { class: `badge ${p.ok ? 'good' : 'bad'}` }, p.ok ? 'Ready' : 'Not answering')))),
    (sum.advice || []).filter((a) => !a.startsWith('Fix the backends')).map((a) => h('div', { class: 'notice warn small', style: 'margin-top:.6rem' }, a)));
}

function backendEditor(list) {
  const wrap = h('div', {});
  const draw = () => {
    wrap.replaceChildren(...list.map((b, i) => h('div', { class: 'row', style: 'margin:.35rem 0' },
      h('input', { type: 'text', value: b, placeholder: i === 0 ? '10.0.0.5:80' : 'https://app2.example.com:443', autocapitalize: 'off', spellcheck: 'false',
        'aria-label': `Backend ${i + 1}`, oninput: (e) => { list[i] = e.target.value.trim(); } }),
      list.length > 1 ? h('button', { type: 'button', class: 'link', onclick: () => { list.splice(i, 1); draw(); } }, 'Remove') : null)),
    h('button', { type: 'button', class: 'link', onclick: () => { list.push(''); draw(); } }, '+ Add another backend'));
  };
  draw();
  return wrap;
}

async function balancerBuilder() {
  const draft = state.lbDraft || {};
  const data = { domain: draft.domain || '', www: draft.www !== false, backends: ['', ''], healthPath: '/', sum: null };
  const box = h('div', { class: 'card', style: 'max-width:760px' });
  const err = errorBox();
  let step = 1;
  const total = 4;
  const backends = () => data.backends.filter(Boolean).map((address) => ({ address }));
  const test = async (out) => {
    err.show(null);
    out.replaceChildren(h('p', { class: 'small muted' }, h('span', { class: 'spinner' }), ' Asking each backend from this server...'));
    try {
      data.sum = await api('POST', '/api/balancers/probe', { backends: backends(), healthPath: data.healthPath, domain: data.domain });
      out.replaceChildren(probeList(data.sum));
    } catch (e) { data.sum = null; out.replaceChildren(); err.show(e); }
  };
  const nav = (back, label, onNext) => h('div', { class: 'actions' },
    back ? h('button', { type: 'button', onclick: () => { step--; draw(); } }, 'Back') : h('a', { class: 'btn', href: '#/sites' }, 'Cancel'),
    h('button', { class: 'primary', type: 'button', onclick: onNext }, label));
  const draw = () => {
    err.show(null);
    if (step === 1) {
      const out = h('div', {});
      box.replaceChildren(stepsBar(1, total), h('h1', {}, 'Where should visitors go?'),
        h('p', {}, 'A load balancer shares one address between several servers (backends). Each visitor goes to the least busy one; one that stops answering is skipped until it answers again.'),
        h('p', { class: 'small muted' }, 'Enter each backend as address:port, such as 10.0.0.5:80 for plain HTTP, or https://app2.example.com:443. Each should serve the same site. Servers on a private network (or connected with Tailscale) are best: HTTPS to a backend is encrypted, but its certificate isn\'t checked.'),
        backendEditor(data.backends), out, err,
        nav(false, 'Test them and continue', async () => {
          if (!backends().length) { err.show(new Error('Add at least one backend')); return; }
          await test(out);
          if (data.sum && data.sum.ready) { step = 2; draw(); } else if (data.sum) err.show(new Error('Not every backend answered yet: each one above says what to do. Fix it and press the button again, or remove it.'));
        }));
      if (data.sum) out.replaceChildren(probeList(data.sum));
    } else if (step === 2) {
      const path = h('input', { type: 'text', value: data.healthPath, autocapitalize: 'off', spellcheck: 'false', style: 'max-width:20rem' });
      const out = h('div', {}, data.sum ? probeList(data.sum) : null);
      box.replaceChildren(stepsBar(2, total), h('h1', {}, 'How should it check they\'re well?'),
        h('p', {}, 'Project OWN asks every backend for this page every two minutes, and Doctor tells you when one stops answering, with what to do.'),
        field('Health check page', path, 'Any page every backend serves quickly, such as / or /health. A page that needs a login won\'t do.'),
        out, err,
        nav(true, 'Test and continue', async () => {
          data.healthPath = path.value.trim() || '/';
          await test(out);
          if (data.sum && data.sum.ready) { step = 3; draw(); }
        }));
    } else if (step === 3) {
      const d = h('input', { type: 'text', value: data.domain, placeholder: 'www.example.com', autocapitalize: 'off', spellcheck: 'false' });
      const www = h('input', { type: 'checkbox', checked: data.www });
      box.replaceChildren(stepsBar(3, total), h('h1', {}, 'Which address will visitors use?'),
        field('Domain', d, 'Point it at this server once it\'s built; until then you can test it here. It gets a free certificate like any site.'),
        h('label', { class: 'check' }, www, h('span', {}, 'Also answer on the www. version')),
        err,
        nav(true, 'Continue', () => {
          const v = d.value.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/$/, '');
          if (!/^[a-z0-9.-]+\.[a-z]{2,}$/.test(v)) { err.show(new Error('Enter a domain such as www.example.com')); return; }
          data.domain = v; data.www = www.checked && !v.startsWith('www.'); step = 4; draw();
        }));
      d.focus();
    } else {
      const rows = [['Address', data.domain + (data.www ? ` (and www.${data.domain})` : '')], ['Backends', backends().map((b) => b.address).join(', ')], ['Health check', data.healthPath]];
      const out = h('div', {});
      box.replaceChildren(stepsBar(4, total), h('h1', {}, 'Build it, and prove it works'),
        h('table', {}, h('tbody', {}, rows.map(([k, v]) => h('tr', {}, h('th', {}, k), h('td', {}, v))))),
        h('p', { class: 'small muted' }, 'Project OWN builds the balancer, then proves it: it asks each backend again, sends 30 visits through the balancer, and takes each backend out in turn (up to four) to show the others carry the site.'),
        out, err,
        nav(true, 'Build and prove it', async () => {
          try {
            const r = await api('POST', '/api/sites', { domain: data.domain, www: data.www, kind: 'balancer', backends: backends(), healthPath: data.healthPath });
            await runJob(r.job, `Building ${data.domain}`);
            state.lbDraft = null;
            location.hash = `#/site/${r.siteId}`;
            setTimeout(() => proveBalancer(r.siteId, data.domain), 300);
          } catch (e) { err.show(e); }
        }));
    }
  };
  draw();
  return h('div', {}, box);
}

// proveBalancer runs the proof and shows each step, and what to do if one failed.
async function proveBalancer(id, domain) {
  try {
    const r = await api('POST', `/api/sites/${id}/balancer/check`, {});
    const res = await runJob(r.job, `Proving ${domain} works`);
    const close = modal([h('h2', {}, res.ok ? `${domain} works` : `${domain} needs a fix`),
      res.ok ? h('p', {}, 'Visitors are shared between the backends, and when one stops answering, the others carry on. Next: point the domain at this server, then get a free certificate on this page.')
        : h('p', {}, 'Something below didn\'t work. Each step says what to do; fix it, then press Check again on this page.'),
      h('div', { class: 'opts' }, res.steps.map((s) => h('div', { class: 'opt' },
        h('div', {}, h('strong', {}, s.title), s.detail ? h('div', { class: 'small' }, s.detail) : null),
        h('span', { class: `badge ${s.ok ? 'good' : 'bad'}` }, s.ok ? 'OK' : 'Fix this')))),
      h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))]);
  } catch (e) { toast(e.message); }
}

// balancerCard is a load balancer's backends, how they are, and changing them.
function balancerCard(site, manage, err) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Load balancer'));
  const body = h('div', {}, h('p', { class: 'small muted' }, h('span', { class: 'spinner' }), ' Asking the backends...'));
  card.append(body);
  api('GET', `/api/sites/${site.id}/balancer`).then((b) => {
    const list = b.backends.map((x) => x.address);
    const path = h('input', { type: 'text', value: b.healthPath, style: 'max-width:16rem', autocapitalize: 'off', spellcheck: 'false' });
    const editor = h('div', { hidden: true }, backendEditor(list), field('Health check page', path),
      h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: async () => {
        try {
          const r = await api('PUT', `/api/sites/${site.id}/balancer`, { backends: list.filter(Boolean).map((address) => ({ address })), healthPath: path.value.trim() || '/' });
          await runJob(r.job, `Changing ${site.domain}'s backends`); render();
        } catch (e) { err.show(e); }
      } }, 'Save')));
    body.replaceChildren(h('p', { class: 'small muted' }, `Each visitor goes to the least busy backend; one that stops answering is skipped. Health check: ${b.healthPath}, every two minutes.`),
      probeList(b.check),
      manage ? h('div', { class: 'actions' },
        h('button', { onclick: () => { editor.hidden = !editor.hidden; } }, 'Change backends'),
        h('button', { class: 'primary', onclick: () => proveBalancer(site.id, site.domain) }, 'Check it works')) : null,
      editor);
  }).catch((e) => body.replaceChildren(h('p', { class: 'small muted' }, e.message)));
  return card;
}

// Database engines: MariaDB (the default) or PostgreSQL.
const DB_ENGINES = { mariadb: 'MariaDB', postgresql: 'PostgreSQL' };
const engineTitle = (e) => DB_ENGINES[e || 'mariadb'] || e;
function enginePicker(value) {
  return h('select', { 'aria-label': 'Database engine' }, Object.entries(DB_ENGINES).map(([v, t]) => h('option', { value: v, selected: v === value ? 'selected' : null }, t)));
}
// dbRows are a database's details as shown once: with DATABASE_URL, the
// same in one line, which most app frameworks read.
function dbRows(db) {
  return h('table', {}, h('tbody', {}, [['Engine', db.engine ? engineTitle(db.engine) : ''], ['Database', db.name], ['User', db.user], ['Password', db.password],
    ['Host', db.host || 'localhost'], ['Port', db.port], ['DATABASE_URL', db.url]].filter(([, v]) => v).map(([k, v]) =>
    h('tr', {}, h('th', {}, k), h('td', {}, h('span', { class: 'mono', style: k === 'DATABASE_URL' ? 'word-break:break-all' : null }, v), ' ', k === 'Password' || k === 'DATABASE_URL' ? copyButton(v) : null)))));
}

function showSiteCreated(domain, id, res) {
  const db = res && res.database;
  // Secrets are shown once: only the button closes this, not a stray click.
  const close = modal([h('h2', {}, `${domain} is ready`),
    localOnly(domain) ? h('p', {}, 'It opens at ', h('a', { href: `http://${domain}`, target: '_blank', rel: 'noopener noreferrer' }, `http://${domain}`), '. Put your files in its public folder (Sites folder, in Project OWN Desktop), or install an app such as WordPress into it.')
      : h('p', {}, 'Upload your files to its public folder, or install an app. Then point the domain\'s DNS at this server.'),
    db ? h('div', {}, h('h3', {}, 'Database details'), h('p', { class: 'small' }, 'Save these now. The password won\'t be shown again.'), dbRows(db)) : null,
    h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { close(); location.hash = `#/site/${id}`; } }, 'Open the site'))], { canClose: () => !db });
}

async function siteView(id) {
  const site = await api('GET', `/api/sites/${id}`);
  const manage = site.level === 'manage', deploy = manage || site.level === 'deploy';
  const err = errorBox();
  const info = h('div', { class: 'card' }, h('table', {}, h('tbody', {},
    h('tr', {}, h('th', {}, 'Address'), h('td', {}, h('a', { href: `http://${site.domain}`, target: '_blank', rel: 'noopener noreferrer' }, site.domain), site.aliases && site.aliases.length ? ` (also ${site.aliases.join(', ')})` : '')),
    h('tr', {}, h('th', {}, 'Type'), h('td', {}, site.kind === 'php' ? `PHP ${site.phpVersion}` : isApp(site.kind) ? `${runtimeTitle(site.kind, site.runtime)} ${site.worker ? 'worker (no website)' : 'app'}` : site.kind === 'proxy'
      ? (site.appId ? h('span', {}, 'An app from the catalogue · ', h('a', { href: '#/apps' }, 'Apps')) : `Forwards to an app on this server, port ${site.proxyPort}`)
      : site.kind === 'balancer' ? `Load balancer, to ${(site.backends || []).length} backends` : 'Static site')),
    h('tr', {}, h('th', {}, 'Folder'), h('td', {}, h('span', { class: 'mono' }, `${site.root}/public`))),
    h('tr', {}, h('th', {}, 'Certificate'), localOnly(site.domain) ? h('td', {}, 'None needed: this name opens only on this computer, over http.') : h('td', {},
      site.ssl === 'letsencrypt' ? [h('span', { class: 'badge good' }, 'Valid'), ` until ${fmtDate(site.certUntil)}, renews by itself`]
        : site.ssl === 'staging' ? h('span', { class: 'badge warn' }, 'Test certificate')
          : [h('span', { class: 'badge warn' }, 'Temporary'), ' Browsers warn until a free certificate replaces it.'],
      site.ssl !== 'letsencrypt' && manage ? h('div', { style: 'margin-top:.4rem' }, h('button', { onclick: async () => {
        try { const r = await api('POST', `/api/sites/${id}/ssl`, {}); await runJob(r.job, `Getting a certificate for ${site.domain}`); render(); } catch (e) { err.show(e); }
      } }, 'Get a free certificate')) : null,
      site.certErr ? h('div', { class: 'small', style: 'color:var(--bad);margin-top:.3rem' }, 'Last try: ', site.certErr) : null)),
    h('tr', {}, h('th', {}, 'Databases'), h('td', {}, site.databases.length ? site.databases.join(', ') : 'None')))));
  // Only admins can read the package list; others just see the versions.
  const pk = manage && site.kind === 'php' ? await api('GET', '/api/packages').catch(() => null) : null;
  const phpLabel = (v) => `PHP ${v}` + (pk && !phpReady(pk, v) ? ' (not installed)' : '');
  const phpBox = manage && site.kind === 'php' ? (() => {
    const sel = h('select', { style: 'max-width:16rem' }, ['8.5', '8.4', '8.3', '8.2', '8.1'].map((v) => h('option', { value: v, selected: v === site.phpVersion ? 'selected' : null }, phpLabel(v))));
    return h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'PHP version'), h('div', { class: 'row' }, sel,
      h('button', { onclick: async () => { try { await api('PATCH', `/api/sites/${id}`, { phpVersion: sel.value }); toast(`Now on PHP ${sel.value}`); render(); } catch (e) { err.show(e); } } }, 'Switch')));
  })() : null;

  const backups = h('div', { class: 'card' }, h('div', { class: 'spread' }, h('h2', { style: 'margin-top:0' }, 'Backups'),
    deploy ? h('button', { onclick: async () => { try { const r = await api('POST', `/api/sites/${id}/backups`, {}); await runJob(r.job, `Backing up ${site.domain}`); render(); } catch (e) { err.show(e); } } }, 'Back up now') : null));
  // Listing backups asks restic, which can take a few seconds: show the page first.
  const bkBody = h('div', {}, h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Loading backups...'));
  backups.append(bkBody);
  api('GET', `/api/sites/${id}/backups`).then((bk) => {
    const parts = [];
    if (bk.plan) parts.push(h('p', { class: 'muted small' }, `Schedule: ${bk.plan.schedule}, keeping the last ${bk.plan.keepLast}. Last good backup: ${ago(bk.plan.lastOk)}.`));
    if (!bk.backups.length) parts.push(h('div', { class: 'empty' }, 'No backups yet.'));
    else parts.push(h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'When'), h('th', {}, 'Kind'), h('th', {}, ''))),
      h('tbody', {}, bk.backups.slice(0, 30).map((b) => h('tr', {}, h('td', {}, fmtDate(b.time)),
        h('td', {}, h('span', { class: 'badge' + (b.kind === 'safety' ? ' warn' : '') }, b.kind === 'safety' ? 'safety copy' : b.kind)),
        h('td', {}, manage ? h('button', { class: 'link', onclick: () => restoreDialog(site, b) }, 'Restore') : null))))));
    if (manage) parts.push(planEditor(site, bk.plan, err));
    bkBody.replaceChildren(...parts);
  }).catch((e) => bkBody.replaceChildren(h('div', { class: 'notice warn' }, e.message)));
  const danger = manage ? h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Delete this site'),
    h('p', { class: 'muted' }, 'It goes to the bin for 7 days first, so you can still bring it back.'),
    h('button', { class: 'danger', onclick: async () => {
      if (!(await confirmBox(`Delete ${site.domain}?`, 'The site stops answering now. Its files and databases are kept in the bin for 7 days.', 'Move to bin', true))) return;
      try { const r = await api('DELETE', `/api/sites/${id}`); toast(r.message); location.hash = '#/sites'; } catch (e) { err.show(e); }
    } }, 'Move to bin')) : null;
  const files = site.kind !== 'proxy' && site.kind !== 'balancer'; // an app keeps its own files; Git and SFTP don't apply
  return h('div', {}, pageTop(site.domain, `Your access: ${site.level}`), err, info, phpBox,
    isApp(site.kind) ? appCard(site, err) : null, site.kind === 'balancer' ? balancerCard(site, manage, err) : null, manage && site.kind === 'php' ? phpAppCard(site, err) : null, manage && site.kind === 'php' ? optimizeCard(site, err) : null, manage && (files || site.appId) ? limitsCard(site) : null, manage ? logsCard(site) : null,
    files ? deployCard(site, site.level) : null, files && manage ? tasksCard(site) : null, files ? sftpCard(site, manage) : null, manage ? stagingCard(site) : null, shareCard(site, manage), manage && !site.worker && !state.status.desktop ? previewCard(site) : null, files ? backups : null,
    site.appId ? h('div', { class: 'card' }, h('p', { class: 'small' }, 'This site belongs to an app. To remove it, remove the app on the ', h('a', { href: '#/apps' }, 'Apps'), ' page.')) : danger);
}

// logsCard shows the end of a site's logs: where to look first when it
// shows an error page.
function logsCard(site) {
  const kinds = [['error', 'Errors']];
  if (site.kind === 'php') kinds.push(['php', 'PHP errors']);
  if (isApp(site.kind)) kinds.push(['app', 'App output']);
  kinds.push(['access', 'Visits']);
  const pick = h('select', { style: 'width:auto' }, kinds.map(([v, t]) => h('option', { value: v }, t)));
  const out = h('div', { class: 'log' }, '');
  const err = errorBox();
  let shown = false;
  const show = async () => {
    shown = true;
    err.show(null);
    out.textContent = 'Loading...';
    try {
      const l = await api('GET', `/api/sites/${site.id}/logs?log=${pick.value}&lines=200`);
      out.textContent = l.text || l.note || '(empty)';
      out.scrollTop = out.scrollHeight;
    } catch (e) { out.textContent = ''; err.show(e); }
  };
  pick.addEventListener('change', show);
  return h('details', { class: 'card', ontoggle: (e) => { if (e.target.open && !shown) show(); } }, h('summary', {}, 'Logs'),
    h('div', { class: 'actions', style: 'justify-content:flex-start;margin-top:0' }, pick, h('button', { onclick: show }, 'Refresh')), err, out,
    h('p', { class: 'small muted' }, 'The last 200 lines, newest at the bottom.'));
}

// aiCard explains how to connect an AI assistant (Claude, or any other app
// that speaks MCP) to this server.
function aiCard() {
  const host = location.hostname;
  const ssh = `ssh -T root@${host} own mcp`;
  const desktop = JSON.stringify({ mcpServers: { 'my-server': { command: 'ssh', args: ['-T', `root@${host}`, 'own', 'mcp'] } } }, null, 2);
  const url = `${location.origin}/api/mcp`;
  const block = (text) => h('div', {}, h('div', { class: 'log' }, text), h('div', { class: 'actions', style: 'justify-content:flex-start;margin-top:.3rem' }, copyButton(text)));
  return h('details', { class: 'card' }, h('summary', {}, 'Connect an AI assistant (MCP)'),
    h('p', { class: 'small' }, 'An AI assistant such as Claude can help look after this server through its MCP server: check the server\'s health, read a site\'s logs to find out why it\'s broken, and explain the fix. It has the access of whatever connects it, and every change it makes is in the activity log, marked "via MCP". Project OWN doesn\'t send anything to an AI company itself: you choose the assistant.'),
    h('h3', {}, 'Through SSH'),
    h('p', { class: 'small' }, 'Needs SSH with a key, as root (or as a user who can sudo without a password: "sudo own mcp"). The assistant can look at everything but change nothing. To let it take backups, deploy, restart apps and get certificates (each one still needs your approval in the assistant), add --allow-changes at the end.'),
    h('p', { class: 'small muted' }, 'Claude Code:'), block(`claude mcp add my-server -- ${ssh}`),
    h('p', { class: 'small muted' }, 'Claude Desktop and other assistants, in their MCP settings:'), block(desktop),
    h('h3', {}, 'Over HTTPS, with a token'),
    h('p', { class: 'small' }, 'For assistants and tools that connect to an address. Make a token above (read-only if it should only look), and send it as the header Authorization: Bearer <token>. This panel\'s certificate is its own, not from a public authority, so the assistant has to be told to trust it.'),
    block(url));
}

// The one-click PHP apps that don't replace their own files and aren't updated
// from here either: where the steps are. The others update from their own
// admin pages.
const PHP_APP_BY_HAND = {
  MediaWiki: 'https://www.mediawiki.org/wiki/Manual:Upgrading',
  Drupal: 'https://www.drupal.org/docs/updating-drupal',
};

// phpAppCard says which app a PHP site runs, and updates one that doesn't do
// that itself; on a site with none, it offers the one-click PHP apps.
function phpAppCard(site, err) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, site.phpApp ? 'Its app' : 'Install an app'), h('p', { class: 'small muted' }, h('span', { class: 'spinner' }), ' Loading...'));
  const title = h('h2', { style: 'margin-top:0' }, 'Its app');
  const other = () => {
    if (!site.phpApp) { card.replaceWith(phpInstallCard(site, err)); return; }
    const name = site.phpApp.split(' ')[0], byHand = PHP_APP_BY_HAND[name];
    card.replaceChildren(title, h('p', {}, `${site.domain} was installed with ${site.phpApp}. `, byHand
      ? [`${name} doesn't update itself: a new version replaces its files. `, h('a', { href: byHand, target: '_blank', rel: 'noopener noreferrer' }, `How to update ${name}`)] : 'Update it from its own admin pages.'));
  };
  api('GET', `/api/sites/${site.id}/phpapp`).then(({ app: a }) => {
    if (!a) { other(); return; }
    const update = async () => {
      if (!(await confirmBox(`Update ${a.title} to ${a.newest}?`, `${site.domain} stays open. A safety snapshot of its files and database is taken first, then the new files go in and its pages are published again. If ${a.title} doesn't work afterwards, the files from before come back by themselves.`, 'Update'))) return;
      try { const r = await api('POST', `/api/sites/${site.id}/phpapp/update`, {}); await runJob(r.job, `Updating ${a.title}`); render(); } catch (e) { err.show(e); }
    };
    card.replaceChildren(h('div', { class: 'spread' }, title, a.newer ? null : h('span', { class: 'badge good' }, 'Up to date')),
      h('p', {}, `${site.domain} runs ${a.title} ${a.version}. ${a.newer ? `Version ${a.newest} is out.` : 'New versions show up here, and in Doctor.'}`),
      a.unsafe ? h('div', { class: 'notice bad' }, h('strong', {}, `Version ${a.version} has a known security problem. `), 'Newer ones fixed it: update now.') : null,
      a.newer && a.why ? h('div', { class: 'notice warn' }, `${a.why}.`) : null,
      a.newer ? h('button', { class: 'primary', disabled: !!a.why, onclick: update }, `Update to ${a.newest}`) : null);
  }).catch(other);
  return card;
}

function phpInstallCard(site, err) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Install an app'));
  const body = h('p', { class: 'small muted' }, h('span', { class: 'spinner' }), ' Loading...');
  card.append(h('p', { class: 'small muted' }, 'Popular PHP software, installed into this site in one click: the official release, checked, with a database and an admin account made for you. The site\'s folder must be empty.'), body);
  api('GET', '/api/phpapps').then((d) => {
    body.replaceWith(h('div', { class: 'grid' }, d.apps.map((a) => h('div', { class: 'card', style: 'margin:0' },
      h('div', { class: 'spread' }, h('strong', {}, a.title), h('span', { class: 'badge' }, a.version)),
      h('p', { class: 'small' }, a.description),
      h('p', { class: 'small muted' }, a.category, a.finish === 'browser' ? ' · finish in the browser' : '', ' · ', h('a', { href: a.homepage, target: '_blank', rel: 'noopener noreferrer' }, 'website')),
      h('button', { onclick: () => {
        const title = h('input', { type: 'text', value: site.domain });
        const email = h('input', { type: 'email', value: state.me.email || '', placeholder: `admin@${site.domain}` });
        const e2 = errorBox();
        const close = modal([h('h2', {}, `Install ${a.title} ${a.version}`),
          h('form', { onsubmit: async (ev) => {
            ev.preventDefault(); e2.show(null);
            try {
              const r = await api('POST', `/api/sites/${site.id}/phpapp`, { app: a.name, title: title.value, email: email.value });
              close();
              const res = await runJob(r.job, `Installing ${a.title}`);
              const login = res.login || [];
              const db = res.database;
              const done = modal([h('h2', {}, res.finish === 'browser' ? `${a.title} is ready to finish` : `${a.title} is installed`),
                h('p', {}, h('a', { href: res.admin || res.url, target: '_blank', rel: 'noopener noreferrer' }, res.admin || res.url)),
                login.length ? h('div', {}, h('p', { class: 'small' }, 'Save these now: they aren\'t shown again.'),
                  h('table', {}, h('tbody', {}, login.map((x) => h('tr', {}, h('th', {}, x.label), h('td', {}, h('span', { class: 'mono' }, x.value), ' ', copyButton(x.value))))))) : null,
                db ? h('div', {}, h('p', { class: 'small' }, 'Its installer asks for the database: use these (shown once).'),
                  h('table', {}, h('tbody', {}, [['database', db.name], ['user', db.user], ['password', db.password], ['host', db.host]].map(([k, v]) =>
                    h('tr', {}, h('th', {}, k), h('td', {}, h('span', { class: 'mono' }, v), ' ', copyButton(v))))))) : null,
                localOnly(site.domain) ? null : h('p', { class: 'small muted' }, 'Give the site a free certificate if it has none yet, so you sign in over HTTPS.'),
                h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { done(); render(); } }, 'Done'))], { canClose: () => false });
            } catch (x) { e2.show(x); }
          } },
          field(a.titleLabel || 'Site title', title),
          a.finish === 'here' ? field(a.signIn === 'email' ? 'Owner email' : 'Admin email', email, a.signIn === 'email'
            ? 'For the owner account it makes: you sign in with this email, and a password shown once.'
            : 'For the admin account it makes (user admin, with a password shown once).') : null,
          e2, h('div', { class: 'actions' }, h('button', { type: 'button', onclick: () => close() }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, 'Install')))]);
      } }, 'Install')))));
  }).catch((e) => body.replaceWith(h('p', { class: 'small muted' }, e.message)));
  return card;
}

// optimizeCard is a PHP site's tune-ups: each says what it does and what it
// costs, and each switch turns off again here.
const APP_NAMES = { wordpress: 'WordPress', nextcloud: 'Nextcloud', matomo: 'Matomo', mediawiki: 'MediaWiki', joomla: 'Joomla', drupal: 'Drupal', venturi: 'Venturi', php: 'this PHP site' };
function optimizeCard(site, err) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Optimize'));
  const body = h('div', {}, h('p', { class: 'small muted' }, h('span', { class: 'spinner' }), ' Checking the site...'));
  card.append(body);
  const change = async (data, title) => {
    try {
      const r = await api('POST', `/api/sites/${site.id}/optimize`, data);
      await runJob(r.job, title);
    } catch (e) { err.show(e); }
    load();
  };
  const load = () => api('GET', `/api/sites/${site.id}/optimize`).then((d) => {
    const todo = d.items.filter((it) => it.recommended && !it.unavailable && it.kind === 'switch' && !it.on);
    const rows = d.items.map((it) => {
      let control;
      if (it.kind === 'switch') {
        const box = h('input', { type: 'checkbox', checked: !!it.on, disabled: !!it.unavailable, 'aria-label': it.title, onchange: () => {
          change({ item: it.id, on: box.checked }, `${box.checked ? 'Turning on' : 'Turning off'}: ${it.title}`);
        } });
        control = h('label', { class: 'switch' }, box, h('span', {}, it.on ? 'On' : 'Off'));
      } else if (it.kind === 'action') {
        control = h('button', { disabled: !!it.unavailable, onclick: async () => {
          if (it.tradeOff && !(await confirmBox(`${it.title}?`, it.tradeOff, 'Go ahead'))) return;
          change({ item: it.id }, it.title);
        } }, 'Run');
      } else {
        control = it.value ? h('span', { class: `badge ${it.warn ? 'warn' : 'good'}` }, it.value) : null;
      }
      return h('div', { class: 'opt' },
        h('div', {}, h('div', {}, h('strong', {}, it.title), it.recommended ? h('span', { class: 'badge', style: 'margin-left:.4rem' }, 'recommended') : null),
          h('div', { class: 'small' }, it.why),
          it.tradeOff ? h('div', { class: 'small muted' }, 'Trade-off: ', it.tradeOff) : null,
          it.kind === 'info' && it.warn ? h('div', { class: 'small' }, 'That\'s high: look for a plugin you no longer use, or ask the plugin\'s makers.') : null,
          it.unavailable ? h('div', { class: 'notice warn small' }, it.unavailable) : null),
        control);
    });
    body.replaceChildren(
      h('div', { class: 'spread' }, h('p', { class: 'small muted', style: 'margin:0' }, `Tune-ups for ${APP_NAMES[d.app] || d.app}. Every site already gets OPcache, browser caching and session clean-up.`),
        todo.length ? h('button', { class: 'primary', onclick: () => change({ recommended: true }, 'Applying the recommended tune-ups') }, `Apply recommended (${todo.length})`)
          : h('span', { class: 'badge good' }, 'Recommended all on')),
      h('div', { class: 'opts' }, rows));
  }).catch((e) => body.replaceChildren(h('p', { class: 'small muted' }, e.message)));
  load();
  return card;
}

// Apps Project OWN runs, by kind; a site's runtime is such as node@22.
const APP_KINDS = { node: 'Node.js', python: 'Python', ruby: 'Ruby', bun: 'Bun', deno: 'Deno', go: 'Go', java: 'Java', command: 'Command' };
const isApp = (kind) => Object.prototype.hasOwnProperty.call(APP_KINDS, kind);
function runtimeTitle(kind, runtime) {
  if (runtime) return `${APP_KINDS[kind]} ${runtime.split('@')[1]}`;
  return kind === 'command' ? 'Command' : `${APP_KINDS[kind]} (the server's own)`;
}

// appCard is a site's app (Node.js, Python, Bun, Deno, Go, Java or any command): whether it runs, how it
// starts, its settings and its log.
function appCard(site, err) {
  const manage = site.level === 'manage', deploy = manage || site.level === 'deploy';
  const node = site.kind === 'node';
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, `${APP_KINDS[site.kind]} ${site.worker ? 'worker' : 'app'}`));
  const body = h('div', {}, h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Checking the app...'));
  card.append(body);
  const job = async (method, path, body2, title) => {
    try { const r = await api(method, `/api/sites/${site.id}/app${path}`, body2); await runJob(r.job, title); render(); } catch (e) { err.show(e); render(); }
  };
  api('GET', `/api/sites/${site.id}/app`).then((a) => {
    const st = a.state || {};
    const badge = st.state === 'active' ? h('span', { class: 'badge good' }, 'Running')
      : st.state === 'failed' ? h('span', { class: 'badge bad' }, 'Stopped after errors')
        : st.state === 'activating' ? h('span', { class: 'badge warn' }, 'Starting') : h('span', { class: 'badge' }, 'Not running');
    const facts = st.state === 'active' ? [`since ${ago(st.since)}`, `${st.memoryMb} MB of memory`] : [];
    if (st.restarts) facts.push(`restarted ${plural(st.restarts, 'time')}`);
    const start = h('input', { type: 'text', value: a.start, autocapitalize: 'off', spellcheck: 'false' });
    const sysOk = site.kind === 'node' || site.kind === 'python' || site.kind === 'ruby';
    const version = (a.lines && a.lines.length) ? h('select', {}, a.lines.map((l) => h('option', { value: `${site.kind}@${l}`, selected: a.runtime === `${site.kind}@${l}` ? 'selected' : null }, `${APP_KINDS[site.kind]} ${l}`)),
      sysOk ? h('option', { value: '', selected: !a.runtime ? 'selected' : null }, `The server's own ${APP_KINDS[site.kind]}`) : null) : null;
    const parts = [h('p', {}, badge, facts.length ? ' ' + facts.join(' · ') : ''),
      h('p', { class: 'small muted' }, a.worker ? "It runs as the site's own user, with no website. It restarts by itself if it stops, and after each deploy. Keep its token in Settings."
        : `It runs as the site's own user and listens on port ${a.port} inside the server (the PORT setting); ${site.domain} forwards visitors to it, WebSockets included. It restarts by itself if it stops, and after each deploy.`)];
    if (st.state !== 'active') parts.push(h('p', { class: 'small' }, 'To get it running: deploy it from Git below, or upload it over SFTP and click Restart.'));
    if (manage) {
      parts.push(h('form', { onsubmit: (e) => { e.preventDefault(); job('PUT', '', version ? { start: start.value, runtime: version.value } : { start: start.value }, `Starting ${site.domain}`); } },
        version ? field('Version', version, "Switching restarts the app on the new version. A Python site's environment is made again: deploy again to put its packages back.") : null,
        field('Start command', start, node ? 'Runs in the app\'s folder, such as npm start or node server.js.' : site.kind === 'ruby' ? 'Runs in the app\'s folder with the site\'s own gems, such as bundle exec puma -b tcp://127.0.0.1:$PORT.' : 'Runs in the app\'s folder with its own environment first in the path, such as gunicorn --bind 127.0.0.1:$PORT app:app.'),
        h('div', { class: 'actions' }, h('button', { type: 'submit' }, 'Save and restart'))));
    } else {
      parts.push(h('p', { class: 'small' }, 'Starts with: ', h('span', { class: 'mono' }, a.start)));
    }
    parts.push(h('div', { class: 'actions' },
      deploy ? h('button', { class: 'primary', onclick: () => job('POST', '/restart', {}, `Restarting ${site.domain}`) }, 'Restart') : null,
      manage && st.state === 'active' ? h('button', { onclick: () => job('POST', '/stop', {}, `Stopping ${site.domain}`) }, 'Stop') : null,
      manage ? h('button', { onclick: async () => {
        try { const l = await api('GET', `/api/sites/${site.id}/app/logs`); modal([h('h2', {}, `${site.domain}: the app's log`), h('div', { class: 'log' }, l.logs || '(empty)')]); } catch (e) { err.show(e); }
      } }, 'Log') : null,
      manage ? h('button', { onclick: () => appEnvDialog(site, err) }, 'Settings') : null));
    body.replaceChildren(...parts);
  }).catch((e) => body.replaceChildren(h('div', { class: 'notice warn' }, e.message)));
  return card;
}

// appEnvDialog edits the app's settings (environment variables), one
// NAME=value per line.
async function appEnvDialog(site, err) {
  let env;
  try { env = (await api('GET', `/api/sites/${site.id}/app/env`)).env; } catch (e) { err.show(e); return; }
  const box = errorBox();
  const text = h('textarea', { rows: 10, spellcheck: 'false', class: 'mono', style: 'width:100%' },
    Object.keys(env).sort().map((k) => `${k}=${env[k]}`).join('\n'));
  const close = modal([h('h2', {}, 'Settings'),
    h('p', { class: 'small' }, 'One per line, as NAME=value. The app reads them as environment variables, such as process.env.NAME or os.environ["NAME"]. Kept on the server, readable only by root and the app.'),
    h('p', { class: 'small muted' }, 'PORT, HOST, HOME and PATH are set by Project OWN.'),
    text, box,
    h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'), h('button', { class: 'primary', onclick: async () => {
      box.show(null);
      const out = {};
      for (const raw of text.value.split('\n')) {
        const line = raw.trim();
        if (!line || line.startsWith('#')) continue;
        const i = line.indexOf('=');
        if (i < 1) { box.show(new Error(`"${line}" needs to look like NAME=value`)); return; }
        out[line.slice(0, i).trim()] = line.slice(i + 1);
      }
      try { const r = await api('PUT', `/api/sites/${site.id}/app/env`, { env: out }); close(); await runJob(r.job, 'Saving the settings'); render(); } catch (e) { box.show(e); }
    } }, 'Save and restart'))]);
}

function planEditor(site, plan, err) {
  const sched = h('select', { style: 'max-width:10rem' }, ['off', 'hourly', 'daily', 'weekly'].map((v) => h('option', { value: v, selected: plan && plan.schedule === v ? 'selected' : null }, v)));
  const keep = h('input', { type: 'number', min: 1, max: 1000, value: plan ? plan.keepLast : 14, style: 'max-width:6rem' });
  return h('details', {}, h('summary', {}, 'Change the schedule'), h('div', { class: 'row' }, sched, h('span', {}, 'keep the last'), keep,
    h('button', { onclick: async () => { try { await api('PUT', `/api/sites/${site.id}/backup-plan`, { schedule: sched.value, keepLast: +keep.value }); toast('Schedule saved'); } catch (e) { err.show(e); } } }, 'Save')));
}

function restoreDialog(site, b) {
  let what = 'all';
  const err = errorBox();
  const close = modal([h('h2', {}, 'Restore from ' + fmtDate(b.time)),
    h('p', {}, 'Before anything changes, a safety snapshot is taken. If the site doesn\'t load afterwards, it\'s put back automatically.'),
    choiceCards([{ value: 'all', title: 'Everything', text: 'Files and databases.', recommended: true }, { value: 'files', title: 'Files only', text: 'The site\'s folder. Databases stay as they are now.' }, { value: 'database', title: 'Databases only', text: 'Databases. Files stay as they are now.' },
      site.mail ? { value: 'mail', title: 'Email only', text: 'The domain\'s mailboxes as they were then. Mail that came since is lost. (Restoring the site never touches its email.)' } : null].filter(Boolean), what, (v) => { what = v; }),
    err, h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'),
      h('button', { class: 'primary', onclick: async () => {
        try {
          const r = await api('POST', `/api/sites/${site.id}/restore`, { snapshot: b.id, what });
          close();
          const res = await runJob(r.job, `Restoring ${site.domain}`);
          if (res && res.safetySnapshot) toast('Restored. To undo, restore the newest "safety copy".');
          render();
        } catch (e) { err.show(e); }
      } }, 'Restore'))]);
}

async function binView() {
  const items = await api('GET', '/api/bin');
  return h('div', {}, pageTop('Bin', 'Deleted sites wait here for 7 days, then they\'re removed for good.'),
    h('div', { class: 'card' }, items.length === 0 ? h('div', { class: 'empty' }, 'The bin is empty.')
      : h('table', {}, h('tbody', {}, items.map((s) => h('tr', {}, h('td', {}, s.domain), h('td', { class: 'small muted' }, 'deleted ' + ago(s.deletedAt)),
        h('td', {}, h('button', { onclick: async () => { try { await api('POST', `/api/bin/${s.id}/restore`, {}); toast(`${s.domain} is back`); render(); } catch (e) { toast(e.message); } } }, 'Restore'), ' ',
          h('button', { class: 'danger', onclick: async () => { if (await confirmBox(`Delete ${s.domain} for good?`, 'Its files, databases and backup schedule are removed now. This can\'t be undone.', 'Delete for good', true)) { try { await api('DELETE', `/api/bin/${s.id}`); render(); } catch (e) { toast(e.message); } } } }, 'Delete for good'))))))));
}

// ---------------------------------------------------------------- databases

async function databasesView() {
  const [dbs, sites] = await Promise.all([api('GET', '/api/databases'), api('GET', '/api/sites')]);
  const err = errorBox();
  const showCreds = (r) => { const close = modal([h('h2', {}, 'Database details'), h('p', { class: 'small' }, r.note), dbRows(r),
    h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))], { canClose: () => false }); };
  const manageable = sites.filter((s) => s.level === 'manage');
  const name = h('input', { type: 'text', placeholder: 'shop_db' });
  const siteSel = h('select', {}, h('option', { value: '' }, '(not tied to a site)'), manageable.map((s) => h('option', { value: s.id }, s.domain)));
  const engine = enginePicker('mariadb');
  const add = h('details', { class: 'card' }, h('summary', {}, 'Create a database'),
    h('form', { onsubmit: async (e) => { e.preventDefault(); try { showCreds(await api('POST', '/api/databases', { name: name.value, siteId: siteSel.value, engine: engine.value })); } catch (e2) { err.show(e2); } } },
      field('Name', name, 'Lower-case letters, digits and underscores. A user with the same name is made for it.'),
      field('Engine', engine, 'MariaDB for WordPress and most PHP apps; PostgreSQL for Rails, Django and apps that prefer it. Installed the first time it\'s needed.'),
      field('Belongs to', siteSel), err,
      h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Create'))));
  return h('div', {}, pageTop('Databases', 'MariaDB and PostgreSQL databases. Each has its own user that can only reach that database.'),
    manageable.length || state.me.role !== 'member' ? add : null,
    h('div', { class: 'card' }, dbs.length === 0 ? h('div', { class: 'empty' }, 'No databases yet.')
      : h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Name'), h('th', {}, 'Engine'), h('th', {}, 'Site'), h('th', {}, ''))),
        h('tbody', {}, dbs.map((d) => h('tr', {}, h('td', { class: 'mono' }, d.name), h('td', {}, engineTitle(d.engine)), h('td', {}, d.site || '—'),
          h('td', {}, h('a', { class: 'link', href: `/api/databases/${encodeURIComponent(d.name)}/export`, download: `${d.name}.sql` }, 'Download .sql'), ' ',
            d.siteId ? h('button', { class: 'link', onclick: () => loadDump(d) }, 'Load a dump…') : null,
            h('button', { class: 'link', onclick: async () => { if (await confirmBox('New password?', `The old password for ${d.name} stops working at once. Update your app's settings after.`, 'Make a new password')) { try { showCreds(await api('POST', `/api/databases/${d.name}/password`, {})); } catch (e) { toast(e.message); } } } }, 'New password'),
            h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => { if (await confirmBox(`Delete ${d.name}?`, 'All its data is deleted now. Take a backup of its site first if you might need it.', 'Delete', true)) { try { await api('DELETE', `/api/databases/${d.name}`); render(); } catch (e) { toast(e.message); } } } }, 'Delete'))))))));
}

// loadDump replaces a site's database with a .sql file the person picks; the
// server keeps the database as it was first.
function loadDump(d) {
  const input = h('input', { type: 'file', accept: '.sql,application/sql,text/plain', style: 'display:none' });
  input.addEventListener('change', async () => {
    const f = input.files[0];
    input.remove();
    const made = d.engine === 'postgresql' ? ' A PostgreSQL dump loads when it\'s plain SQL made with pg_dump --no-owner --no-privileges, as Download .sql makes.' : '';
    if (!f || !(await confirmBox(`Load ${f.name} into ${d.name}?`, `It replaces everything in ${d.name}. The server keeps the database as it is now first (the last three), in /var/backups/own/db-before-import.${made}`, 'Replace it', true))) return;
    try {
      const up = await uploadFile(`/api/databases/${encodeURIComponent(d.name)}/import`, f, () => {});
      await runJob(up.job, `Loading ${f.name} into ${d.name}`);
      toast(`${d.name} now holds ${f.name}`);
    } catch (e) { toast(e.message); }
  });
  document.body.append(input);
  input.click();
}

// ---------------------------------------------------------------- packages

// The web server: OpenLiteSpeed unless another is chosen. Switching moves
// every site at once.
const WEB_SERVERS = [
  { name: 'openlitespeed', title: 'OpenLiteSpeed', text: 'The default. Reads .htaccess files, and has LiteSpeed Cache, the page cache Optimize uses for WordPress.' },
  { name: 'nginx', title: 'Nginx', text: 'Fast and light. It doesn\'t read .htaccess files: WordPress and Laravel links still work, but rules people add there don\'t. No LiteSpeed Cache.' },
  { name: 'apache', title: 'Apache', text: 'Reads .htaccess files like most shared hosting, so apps that come with one work as they are. Uses a little more memory. No LiteSpeed Cache.' },
];
function webServerCard(pk) {
  const web = pk.web || 'openlitespeed';
  const cur = WEB_SERVERS.find((w) => w.name === web) || WEB_SERVERS[0];
  const owner = state.me && state.me.role === 'owner';
  return h('div', {}, h('h2', {}, 'Web server'), h('div', { class: 'card' },
    h('div', { class: 'spread' }, h('strong', {}, cur.title), h('span', { class: 'badge good' }, 'In use')),
    h('p', { class: 'small' }, cur.text, ' Each PHP site runs as its own user, whichever you choose.'),
    h('div', { class: 'grid' }, WEB_SERVERS.filter((w) => w.name !== web).map((w) => h('div', { class: 'card', style: 'margin:0' },
      h('strong', {}, w.title), h('p', { class: 'small' }, w.text),
      owner ? h('button', { onclick: async () => {
        if (!await confirmBox(`Switch to ${w.title}?`, `Every site moves to ${w.title}. Project OWN installs it and the PHP your sites use, stops ${cur.title}, and switches back by itself if anything fails. Sites are unreachable for a few seconds.`, `Switch to ${w.title}`)) return;
        try { const r = await api('POST', '/api/webserver', { to: w.name }); await runJob(r.job, `Switching to ${w.title}`); render(); } catch (e) { toast(e.message); }
      } }, `Switch to ${w.title}`) : h('p', { class: 'small muted' }, 'Only an owner can switch.'))))));
}

// languagesCard: the versions of Node.js, Python and the like that sites'
// apps run on here, and their updates. There's nothing to show without any.
function languagesCard() {
  const box = h('div', {});
  api('GET', '/api/runtimes/here').then(({ runtimes }) => {
    if (!runtimes.length) return;
    const err = errorBox();
    const update = async (x) => {
      const on = x.sites.length;
      if (!(await confirmBox(`Update ${x.title} ${x.line} to ${x.newer}?`, on ? `The app${on > 1 ? 's' : ''} of ${x.sites.join(', ')} restart${on > 1 ? '' : 's'}. If one doesn't come back, so does version ${x.version}.` : 'No app runs on it now.', 'Update'))) return;
      try { const r = await api('POST', '/api/runtimes/update', { runtime: x.runtime, line: x.line }); await runJob(r.job, `Updating ${x.title} ${x.line}`); render(); } catch (e) { err.show(e); }
    };
    box.replaceChildren(h('h2', {}, 'Languages your apps run on'), h('div', { class: 'card' }, h('table', {}, h('tbody', {}, runtimes.map((x) => h('tr', {},
      h('td', {}, h('strong', {}, `${x.title} ${x.line}`), ' ', h('span', { class: 'small muted' }, `version ${x.version}`),
        h('div', { class: 'small' + (x.sites.length ? '' : ' muted') }, x.sites.length ? x.sites.join(', ') : 'No app runs on it')),
      h('td', { class: 'nw', style: 'text-align:right' }, x.newer ? h('button', { class: 'small', onclick: () => update(x) }, `Update to ${x.newer}`) : h('span', { class: 'badge good' }, 'Up to date')))))), err));
  }).catch(() => {});
  return box;
}

async function packagesView() {
  const pk = await api('GET', '/api/packages');
  const groups = { web: 'Web server', php: 'PHP', runtimes: 'Node.js and Python', database: 'Databases', cache: 'Cache', mail: 'Email', backup: 'Backups', security: 'Security', access: 'Remote access', apps: 'Apps' };
  const cards = Object.entries(groups).map(([g, title]) => {
    const list = pk.packages.filter((p) => p.group === g && (!p.choice || pk.installed[p.name]));
    return h('div', {}, h('h2', {}, title), h('div', { class: 'grid' }, list.map((p) => {
      const inst = !!pk.installed[p.name];
      const basic = !inst && !!(pk.partial && pk.partial[p.name]);
      const small = !inst && p.minMemoryMb && pk.memTotalMb && pk.memTotalMb < p.minMemoryMb * 0.9;
      return h('div', { class: 'card', style: 'margin:0' }, h('div', { class: 'spread' }, h('strong', {}, p.title),
        inst ? h('span', { class: 'badge good' }, 'Installed') : basic ? h('span', { class: 'badge warn' }, 'Basic') : small ? h('span', { class: 'badge warn' }, `Needs ${fmtMB(p.minMemoryMb)}`) : null),
        h('p', { class: 'small' }, p.purpose),
        basic ? h('p', { class: 'small' }, 'A basic version is already here (it came with another package). Installing adds the missing parts.') : null,
        inst && pk.usingAlt && pk.usingAlt[p.name] ? h('p', { class: 'small' }, `This system doesn't package ${p.title} yet, so ${pk.usingAlt[p.name]} is installed instead. It works the same way for your apps.`) : null,
        h('p', { class: 'small muted' }, p.memoryMb ? `About ${fmtMB(p.memoryMb)} of memory` : 'Little memory when idle', `, ${fmtMB(p.diskMb)} of disk`, p.ports && p.ports.length ? `. Opens ${p.ports.join(', ')}` : '', '.'),
        inst ? h('button', { onclick: async () => { if (await confirmBox(`Remove ${p.title}?`, 'Sites or apps that use it will stop working.', 'Remove', true)) { try { const r = await api('POST', '/api/packages/remove', { name: p.name }); await runJob(r.job, `Removing ${p.title}`); render(); } catch (e) { toast(e.message); } } } }, 'Remove')
          : small ? h('p', { class: 'small muted' }, `For servers with at least ${fmtMB(p.minMemoryMb)} of memory; this one has ${fmtMB(pk.memTotalMb)}.`)
          : h('button', { class: 'primary', onclick: async () => { try { const r = await api('POST', '/api/packages/install', { names: [p.name] }); await runJob(r.job, `Installing ${p.title}`); render(); } catch (e) { toast(e.message); } } }, basic ? 'Install the rest' : 'Install'));
    })));
  });
  const used = pk.memTotalMb - pk.memAvailMb;
  if (pk.webChoice) cards.unshift(webServerCard(pk));
  cards.unshift(languagesCard());
  return h('div', {}, pageTop('Packages', 'Nothing is installed unless you pick it. Removing a package removes it cleanly.'),
    h('div', { class: 'card' }, h('div', { class: 'spread' }, h('strong', {}, 'Memory in use now'), h('span', { class: 'muted small' }, `${fmtMB(used)} of ${fmtMB(pk.memTotalMb)}`)),
      meter(used, pk.memTotalMb, 'Memory used'), h('p', { class: 'small muted' }, 'Estimates on each card come from measurements on a test server; real use depends on your sites and visitors.')),
    cards);
}

// ---------------------------------------------------------------- firewall

async function firewallView() {
  const fw = await api('GET', '/api/firewall');
  const err = errorBox();
  const extra = h('input', { type: 'text', value: (fw.extraPorts || []).join(', '), placeholder: '25565/tcp, 19132/udp' });
  const pf = fw.panelFrom || [];
  const mode0 = !pf.length ? 'all' : pf.length === 1 && pf[0] === 'tailscale' ? 'tailscale' : pf.length === 1 && pf[0] === 'ssh' ? 'ssh' : 'list';
  const from = h('input', { type: 'text', value: mode0 === 'list' ? pf.join(', ') : '', placeholder: '203.0.113.7, 198.51.100.0/24', 'aria-label': 'Addresses' });
  // opened through a tunnel already, localhost isn't where to connect: the server's own name
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname);
  const host = local ? 'your-server' : location.hostname, port = String((fw.planned && fw.planned.panelPort) || location.port || 443);
  const modes = [
    ['all', 'Anyone', 'The sign-in page is open to the internet; two-factor codes and slowed-down guessing protect it.'],
    ['tailscale', 'Only my devices on Tailscale', 'Turn Tailscale on first (Remote access), then open the panel at its Tailscale address.'],
    ['ssh', 'Only through an SSH tunnel', `Nobody on the internet even sees the panel. To open it: ssh -L ${port}:127.0.0.1:${port} you@${host}, then https://localhost:${port}. Choose this while connected that way.`],
    ['list', 'Only these addresses', 'IP addresses or ranges, comma separated. Your current address must be in the list.'],
  ];
  const radios = modes.map(([v]) => h('input', { type: 'radio', name: 'panelfrom', value: v, checked: v === mode0, style: 'flex:none;margin-top:.25rem' }));
  const listField = h('div', { style: 'margin:.3rem 0 0 1.6rem' }, from);
  const syncMode = () => { listField.hidden = !radios[3].checked; };
  radios.forEach((r) => r.addEventListener('change', syncMode)); syncMode();
  const chosen = () => { const m = radios.find((r) => r.checked).value; return m === 'all' ? [] : m === 'tailscale' ? ['tailscale'] : m === 'ssh' ? ['ssh'] : split(from.value); };
  const access = h('div', { class: 'field' }, h('label', {}, 'Who can reach the panel'),
    modes.map(([v, title, hint], i) => h('div', { style: 'margin:.35rem 0' },
      h('label', { style: 'display:flex;gap:.5rem;align-items:flex-start;font-weight:normal' }, radios[i], h('span', {}, h('b', {}, title), h('div', { class: 'small muted' }, hint))),
      v === 'list' ? listField : null)),
    h('div', { class: 'hint' }, 'Your own devices on Tailscale can reach it whenever it\'s limited, and so can this server itself. The panel also refuses other addresses by itself, even when another firewall is in charge.'));
  const save = h('button', { class: 'primary', type: 'submit' }, 'Save and apply');
  const split = (s) => s.split(',').map((x) => x.trim()).filter(Boolean);
  const planned = fw.planned || {};
  return h('div', {}, pageTop('Firewall', 'Everything from the internet is blocked except what\'s listed here.'),
    h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Open now'),
      h('div', { class: 'row' }, h('span', { class: 'badge good' }, `SSH (${(fw.status.sshPorts || [22]).join(', ')})`), h('span', { class: 'badge good' }, `Panel (${planned.panelPort})`),
        (planned.ports || []).some((p) => ['80/tcp', '443/tcp', '443/udp'].includes(p)) ? h('span', { class: 'badge good' }, 'Web (80, 443)') : null,
        (planned.ports || []).filter((p) => !['80/tcp', '443/tcp', '443/udp'].includes(p)).map((p) => h('span', { class: 'badge good' }, p))),
      fw.status.active ? null : h('div', { class: 'notice bad' }, 'The firewall isn\'t active.'),
      fw.status.other && fw.status.other.ufw ? h('div', { class: 'notice warn' }, 'UFW is also turned on. Turn it off with ', h('span', { class: 'mono' }, 'sudo ufw disable'), '; this firewall already blocks everything you haven\'t opened.') : null,
      cloudNote(fw.status), outsideBox(fw.status)),
    h('form', { class: 'card', onsubmit: async (e) => {
      e.preventDefault(); save.disabled = true; err.show(null);
      try {
        await api('PUT', '/api/firewall', { extraPorts: split(extra.value), panelFrom: chosen() });
        await api('POST', '/api/firewall/confirm', {});
        toast('Firewall updated'); render();
      } catch (e2) { err.show(e2); save.disabled = false; }
    } }, h('h2', { style: 'margin-top:0' }, 'Change'),
    field('Extra ports to open', extra, 'For game servers or other apps, for example 25565/tcp. Web ports open by themselves when the web server is installed.'),
    access,
    h('p', { class: 'small muted' }, 'If the panel can\'t be reached after a change, the old rules return by themselves after 90 seconds.'),
    err, h('div', { class: 'actions' }, save)));
}

// ---------------------------------------------------------------- apps

// gameAddress is where players connect: this server's address and the
// game's port.
const gameAddress = (pub) => `${location.hostname}:${String(pub).split('/')[0]}`;

function installGameDialog(app, memTotalMb) {
  const err = errorBox();
  const g = app.game;
  const inputs = {};
  const fields = (g.options || []).map((o) => {
    const name = (c) => (o.labels && o.labels[c]) || c.toLowerCase();
    const choices = (o.choices || []).slice();
    if (o.labels) choices.sort((a, b) => name(a).localeCompare(name(b)));
    const el = choices.length
      ? h('select', {}, choices.map((c) => h('option', { value: c, selected: c === o.default ? 'selected' : null }, name(c))))
      : h('input', { type: 'text', value: o.default, spellcheck: 'false' });
    inputs[o.key] = el;
    if (choices.length > 15) {
      // A long list (such as LinuxGSM's games) gets a search box.
      const find = h('input', { type: 'search', placeholder: `Search ${choices.length} ${o.label.toLowerCase()}s`, autocomplete: 'off', spellcheck: 'false' });
      find.addEventListener('input', () => {
        const q = find.value.trim().toLowerCase();
        let first = null;
        for (const opt of el.options) {
          const show = !q || opt.textContent.toLowerCase().includes(q) || opt.value.includes(q);
          opt.hidden = !show;
          if (show && !first) first = opt;
        }
        if (first && el.selectedOptions[0] && el.selectedOptions[0].hidden) el.value = first.value;
      });
      el.size = 8;
      return field(o.label, h('div', { class: 'stack' }, find, el), o.hint);
    }
    return field(o.label, el, o.hint);
  });
  const heapDefault = Math.max(g.minHeapMb || 0, Math.min(8192, Math.floor((memTotalMb / 2 - 512) / 256) * 256));
  const heap = g.minHeapMb ? h('input', { type: 'number', min: g.minHeapMb, max: Math.max(g.minHeapMb, memTotalMb - 256), step: 256, value: heapDefault }) : null;
  const eula = g.eula ? h('input', { type: 'checkbox' }) : null;
  const close = modal([h('h2', {}, `Install ${app.title}`),
    h('p', { class: 'small' }, app.purpose),
    h('form', { onsubmit: async (e) => {
      e.preventDefault(); err.show(null);
      if (eula && !eula.checked) { err.show(new Error('Accept the licence (EULA) to go on.')); return; }
      const options = {};
      for (const [k, el] of Object.entries(inputs)) options[k] = el.value.trim();
      try {
        const r = await api('POST', '/api/apps', { name: app.name, eula: true, options, memoryMb: heap ? Number(heap.value) : 0, anyway: !app.fits });
        close();
        const res = await runJob(r.job, `Installing ${app.title}`);
        showGameReady(app, res);
      } catch (e2) { err.show(e2); }
    } }, ...fields,
    heap ? field('Memory for the game (MB)', heap, `The world, players and plugins live in it. This server has ${fmtMB(memTotalMb)}; leave room for the rest.`) : null,
    h('p', { class: 'small muted' }, g.discover
      ? `Each game uses its own ports: once it runs, Project OWN asks it which, and opens them in the firewall. One of each game per server. It needs at least ${fmtMB(app.diskMb)} of disk.`
      : `${g.relayKey ? 'Riftline connects' : 'Players connect'} on port ${g.port}/${g.protocol} (or the next free one), which the firewall opens. About ${fmtMB(app.diskMb)} of disk.`),
    eula ? h('label', { class: 'check' }, eula, h('span', {}, 'I accept the ', h('a', { href: g.eula, target: '_blank', rel: 'noopener noreferrer' }, 'Minecraft End User License Agreement'))) : null,
    app.fits ? null : h('div', { class: 'notice warn small' }, `This server is smaller than ${app.title} needs (${app.reason}). It may be slow or stop.`),
    err, h('div', { class: 'actions' }, h('button', { type: 'button', onclick: () => close() }, 'Cancel'),
      app.noDisk ? null : h('button', { class: 'primary', type: 'submit' }, app.fits ? 'Install' : 'Install anyway'))),
  ]);
}

// relayCodeBox shows a Riftline relay's code, to paste into Riftline.
function relayCodeBox(code) {
  return h('div', {}, h('p', { class: 'small' }, 'Relay code, for Riftline\'s Add relay:'),
    h('p', {}, h('span', { class: 'mono', style: 'overflow-wrap:anywhere' }, code), ' ', copyButton(code)),
    h('p', { class: 'small muted' }, 'It holds this server\'s address and the relay\'s key. Anyone with it can use the relay, so share it only with friends.'));
}

function showGameReady(app, res) {
  const addr = gameAddress(res.public);
  const ports = res.ports || [res.public];
  const close = modal([h('h2', {}, `${app.title} is ready`),
    res.relayCode ? relayCodeBox(res.relayCode)
      : res.relayError ? h('div', { class: 'notice warn small' }, res.relayError)
        : h('p', {}, 'Players connect to: ', h('span', { class: 'mono' }, addr), ' ', copyButton(addr)),
    ports.length > 1 ? h('p', { class: 'small' }, 'Ports opened in the firewall: ', h('span', { class: 'mono' }, ports.join(', '))) : null,
    h('p', { class: 'small' }, res.after || app.after),
    h('p', { class: 'small muted' }, `At a cloud provider (Oracle, AWS, Google, Azure), also open ${ports.length > 1 ? 'these ports' : 'port ' + ports[0]} in its own firewall. At home behind a router, forward ${ports.length > 1 ? 'them' : 'it'} to this server.`),
    h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))]);
}

// appBackupsDialog is an app's backups: its schedule, back up now, and
// restoring one.
async function appBackupsDialog(a) {
  const box = errorBox();
  const body = h('div', {}, h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Loading backups...'));
  const close = modal([h('h2', {}, `${a.title}: backups`), box, body]);
  const draw = async () => {
    let d;
    try { d = await api('GET', `/api/apps/${a.id}/backups`); } catch (e) { box.show(e); return; }
    const pl = d.plan || { schedule: 'off', keepLast: 7 };
    const sched = h('select', { style: 'max-width:10rem' }, ['off', 'hourly', 'daily', 'weekly'].map((v) => h('option', { value: v, selected: pl.schedule === v ? 'selected' : null }, v)));
    const keep = h('input', { type: 'number', min: 1, max: 1000, value: pl.keepLast, style: 'max-width:6rem' });
    body.replaceChildren(
      h('p', { class: 'small' }, d.note || 'It stops for the moment of each backup and starts again straight after, so its data is copied at rest.'),
      h('div', { class: 'row' }, h('label', {}, 'Schedule ', sched), h('label', {}, ' keep the last ', keep),
        h('button', { onclick: async () => {
          try { await api('PUT', `/api/apps/${a.id}/backup-plan`, { schedule: sched.value, keepLast: Number(keep.value) }); toast('Saved'); } catch (e) { box.show(e); }
        } }, 'Save')),
      pl.schedule === 'off' ? h('p', { class: 'small muted' }, 'Backups are off. They\'re kept on this server\'s disk first (and copied offsite if that\'s on), so mind the space for big apps.') : null,
      h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: async () => {
        try { const r = await api('POST', `/api/apps/${a.id}/backups`); await runJob(r.job, `Backing up ${a.title}`); draw(); } catch (e) { box.show(e); }
      } }, 'Back up now')),
      d.backups.length ? h('table', {}, h('tbody', {}, d.backups.slice(0, 30).map((b) => h('tr', {}, h('td', {}, fmtDate(b.time)),
        h('td', {}, h('span', { class: 'badge' + (b.kind === 'safety' ? ' warn' : '') }, b.kind === 'safety' ? 'safety copy' : b.kind)),
        h('td', {}, h('button', { class: 'link', onclick: async () => {
          if (!(await confirmBox(`Restore ${a.title} from ${fmtDate(b.time)}?`, 'It stops, goes back to this backup and starts again. A safety backup is taken first, and if it won\'t start, it\'s put back as it was.', 'Restore'))) return;
          try { const r = await api('POST', `/api/apps/${a.id}/restore`, { snapshot: b.id }); await runJob(r.job, `Restoring ${a.title}`); toast('Restored'); draw(); } catch (e) { box.show(e); }
        } }, 'Restore')))))) : h('div', { class: 'empty' }, 'No backups yet.'));
  };
  draw();
  return close;
}

// consoleDialog sends commands to a game server and shows its answers.
function consoleDialog(a) {
  const out = h('div', { class: 'log' }, 'Type a command, such as list, whitelist add Name, op Name or say Hello.');
  const cmd = h('input', { type: 'text', placeholder: a.name === 'minecraft-bedrock' ? 'allowlist add YourGamertag' : 'whitelist add YourName', autocapitalize: 'off', spellcheck: 'false' });
  modal([h('h2', {}, `${a.title}: console`),
    h('form', { onsubmit: async (e) => {
      e.preventDefault();
      const c = cmd.value.trim();
      if (!c) return;
      try {
        const r = await api('POST', `/api/apps/${a.id}/command`, { command: c });
        out.textContent = `> ${c}\n${r.output || '(done: see the log for the server\'s answer)'}\n\n` + out.textContent;
        cmd.value = '';
      } catch (e2) { out.textContent = `> ${c}\n${e2.message}\n\n` + out.textContent; }
    } }, h('div', { class: 'row' }, cmd, h('button', { class: 'primary', type: 'submit' }, 'Send'))),
    out, h('p', { class: 'small muted' }, 'Every command goes in the activity log.')]);
  cmd.focus();
}

function installAppDialog(app, memTotalMb) {
  if (app.game) return installGameDialog(app, memTotalMb);
  const err = errorBox();
  const domain = h('input', { type: 'text', placeholder: `${app.name.split('-')[0]}.example.com`, autocapitalize: 'off', spellcheck: 'false' });
  const close = modal([h('h2', {}, `Install ${app.title}`),
    h('p', { class: 'small' }, app.purpose),
    h('form', { onsubmit: async (e) => {
      e.preventDefault(); err.show(null);
      try {
        const r = await api('POST', '/api/apps', { name: app.name, domain: domain.value, anyway: !app.fits });
        close();
        const res = await runJob(r.job, `Installing ${app.title}`);
        showAppReady(app, res);
      } catch (e2) { err.show(e2); }
    } },
    field('Address', domain, 'A domain or subdomain for this app, such as photos.example.com. Point it at this server; it can get a free certificate from its site page.'),
    h('p', { class: 'small muted' }, `Uses about ${fmtMB(app.memoryMb)} of memory and ${fmtMB(app.diskMb)} of disk to start with. Version ${app.version}.`),
    app.noDisk ? h('div', { class: 'notice bad small' }, `Not enough free disk: ${app.title} ${app.reason}. Free some space first, for example by removing apps or old backups.`)
      : app.fits ? null : h('div', { class: 'notice warn small' }, `This server is smaller than ${app.title} needs (${app.reason}). It may be slow or stop.`),
    err, h('div', { class: 'actions' }, h('button', { type: 'button', onclick: () => close() }, 'Cancel'),
      app.noDisk ? null : h('button', { class: 'primary', type: 'submit' }, app.fits ? 'Install' : 'Install anyway'))),
  ]);
}

function showAppReady(app, res) {
  const login = (res && res.login) || [];
  const close = modal([h('h2', {}, `${app.title} is ready`),
    h('p', {}, h('a', { href: res.url, target: '_blank', rel: 'noopener noreferrer' }, res.url)),
    login.length ? h('div', {}, h('p', { class: 'small' }, 'Save these now: they aren\'t shown again.'),
      h('table', {}, h('tbody', {}, login.map((x) => h('tr', {}, h('th', {}, x.label), h('td', {}, h('span', { class: 'mono' }, x.value), ' ', copyButton(x.value))))))) : null,
    h('p', { class: 'small' }, res.after || app.after),
    h('div', { class: 'actions' }, h('a', { class: 'btn', href: `#/site/${res.siteId}` }, 'Its site'), h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))],
  { canClose: () => !login.length });
}

async function appsView() {
  const d = await api('GET', '/api/apps');
  const err = errorBox();
  const installed = d.installed.length ? h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Installed'),
    h('table', {}, h('tbody', {}, d.installed.map((a) => h('tr', {},
      h('td', {}, h('strong', {}, a.title), h('div', { class: 'small muted' }, `version ${a.version}`),
        a.updateAvailable ? h('button', { class: 'primary small', style: 'margin-top:4px', onclick: () => {
          const close = modal([h('h2', {}, `Update ${a.title} to ${a.latest}?`),
            h('p', {}, `It keeps its data and passwords. ${a.public ? "Players are disconnected" : a.domain + " is offline"} for a minute or two while ${a.title} restarts, longer if it has to upgrade its data.`),
            h('p', { class: 'small muted' }, 'A safety snapshot goes to its Backups first, if there\'s room for one. If the new version doesn\'t run, the one from before comes back with the data it had.'),
            h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'), h('button', { class: 'primary', onclick: async () => {
              try { const r = await api('POST', `/api/apps/${a.id}/update`); close(); await runJob(r.job, `Updating ${a.title}`); render(); } catch (e) { close(); err.show(e); }
            } }, 'Update'))]);
        } }, `Update to ${a.latest}`) : null),
      h('td', {}, a.public ? h('span', {}, h('span', { class: 'mono' }, gameAddress(a.public)), a.ports && a.ports.length > 1 ? h('div', { class: 'small muted mono' }, a.ports.join(' ')) : null) : h('a', { href: a.url, target: '_blank', rel: 'noopener noreferrer' }, a.domain)),
      h('td', {}, a.status.running ? h('span', { class: 'badge good' }, 'Running') : h('span', { class: 'badge bad' }, 'Not running')),
      h('td', {}, a.console ? h('button', { class: 'link', onclick: () => consoleDialog(a) }, 'Console') : null, a.console ? ' ' : null,
        a.relay ? h('button', { class: 'link', onclick: async () => {
          try { const r = await api('GET', `/api/apps/${a.id}/relay-code`); modal([h('h2', {}, `${a.title}: relay code`), relayCodeBox(r.code)]); } catch (e) { err.show(e); }
        } }, 'Relay code') : null, a.relay ? ' ' : null, h('button', { class: 'link', onclick: () => appBackupsDialog(a) }, 'Backups'), ' ', h('button', { class: 'link', onclick: async () => {
        try { const l = await api('GET', `/api/apps/${a.id}/logs`); modal([h('h2', {}, `${a.title}: recent log`), h('div', { class: 'log' }, l.logs || '(empty)')]); } catch (e) { err.show(e); }
      } }, 'Log'), ' ',
      h('button', { class: 'link', style: 'color:var(--bad)', onclick: () => {
        const keep = h('input', { type: 'checkbox', checked: true });
        const close = modal([h('h2', {}, `Remove ${a.title}?`), h('p', {}, a.public ? `Players can't connect any more, and port ${a.public} closes.` : `${a.domain} stops answering.`),
          h('label', { class: 'check' }, keep, h('span', {}, 'Keep its data on the server', h('div', { class: 'hint' }, `In /srv/own/apps/${a.id}. Untick to delete everything, which can't be undone.`))),
          h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'), h('button', { class: 'danger', onclick: async () => {
            try { const r = await api('DELETE', `/api/apps/${a.id}${keep.checked ? '' : '?deleteData=1'}`); close(); await runJob(r.job, `Removing ${a.title}`); render(); } catch (e) { err.show(e); }
          } }, 'Remove'))]);
      } }, 'Remove'))))))) : null;
  const cats = {};
  d.catalog.forEach((a) => { (cats[a.category] = cats[a.category] || []).push(a); });
  const catalog = Object.entries(cats).map(([cat, list]) => h('div', {}, h('h2', {}, cat), h('div', { class: 'grid' }, list.map((a) => h('div', { class: 'card', style: 'margin:0' },
    h('div', { class: 'spread' }, h('strong', {}, a.title), d.installed.some((x) => x.name === a.name) ? h('span', { class: 'badge good' }, 'Installed')
      : a.noDisk ? h('span', { class: 'badge bad' }, 'Not enough disk') : a.fits ? null : h('span', { class: 'badge warn' }, 'Needs more memory')),
    h('p', { class: 'small' }, a.purpose),
    h('p', { class: 'small muted' }, `About ${fmtMB(a.memoryMb)} of memory · ${fmtMB(a.diskMb)} of disk · `, h('a', { href: a.homepage, target: '_blank', rel: 'noopener noreferrer' }, 'website')),
    a.blocked ? (a.single && d.installed.some((x) => x.name === a.name) ? null : h('p', { class: 'small muted' }, `Not yet: ${a.blocked}.`))
      : d.installed.some((x) => x.name === a.name) ? h('button', { onclick: () => installAppDialog(a, d.memTotalMb) }, 'Install another')
      : h('button', { class: a.fits ? 'primary' : '', onclick: () => installAppDialog(a, d.memTotalMb) }, 'Install'))))));
  const community = h('div', {}, h('h2', {}, 'Community apps'),
    h('p', { class: 'small muted' }, 'Templates anyone can add to, at ', h('a', { href: 'https://github.com/zaimzamzuri/own-community-apps', target: '_blank', rel: 'noopener noreferrer' }, 'own-community-apps'),
      '. Project OWN hasn\'t checked them like its own catalogue, so they install as your own apps, with the same safety rules.'),
    h('p', { class: 'small muted' }, h('span', { class: 'spinner' }), ' Loading...'));
  api('GET', '/api/apps/community').then((c) => {
    const cards = c.apps.map((a) => h('div', { class: 'card', style: 'margin:0' },
      h('div', { class: 'spread' }, h('strong', {}, a.title), h('span', { class: 'badge' }, 'Community')),
      h('p', { class: 'small' }, a.description),
      h('p', { class: 'small muted' }, a.memoryMb ? `About ${fmtMB(a.memoryMb)} of memory · ` : '', a.category || 'App', a.homepage ? ' · ' : '',
        a.homepage ? h('a', { href: a.homepage, target: '_blank', rel: 'noopener noreferrer' }, 'website') : null),
      h('button', { onclick: () => customAppDialog(a) }, 'Install')));
    community.replaceChildren(community.firstChild, community.children[1], cards.length ? h('div', { class: 'grid' }, cards) : h('div', { class: 'empty' }, 'No community apps yet.'));
  }).catch((e) => { community.lastChild.replaceWith(h('p', { class: 'small muted' }, e.message)); });
  return h('div', {}, pageTop('Apps', 'Popular open-source apps, installed with one click. Each runs in Docker and gets its own address with HTTPS. New versions show up here, and you choose when to update.',
    d.installed.length ? h('button', { onclick: async (e) => {
      e.target.disabled = true; err.show(null);
      try {
        const u = await api('POST', '/api/update/check', {});
        if (u.appList && u.appList.error) throw new Error(`The newest list of versions couldn't be had. ${u.appList.error}`);
        await render(); toast('These are the newest versions');
      } catch (e2) { e.target.disabled = false; err.show(e2); }
    } }, 'Check for updates') : null,
    h('button', { class: 'primary', onclick: () => customAppDialog(null) }, 'Your own app')),
    err, installed, catalog, community,
    h('p', { class: 'small muted' }, 'The first app also installs Docker. Apps only listen inside this server; visitors reach them through their own site.'));
}

// customAppDialog installs your own Docker app from a compose file, or a
// community template (prefilled from from).
function customAppDialog(from) {
  const err = errorBox();
  const title = h('input', { type: 'text', value: from ? from.title : '', placeholder: 'My app' });
  const domain = h('input', { type: 'text', placeholder: `${from ? from.name : 'app'}.example.com`, autocapitalize: 'off', spellcheck: 'false' });
  const compose = h('textarea', { rows: 12, spellcheck: 'false', class: 'mono', placeholder: 'services:\n  web:\n    image: nginx:1.27\n    volumes: ["./html:/usr/share/nginx/html:ro"]' });
  compose.value = from ? from.compose : '';
  const service = h('input', { type: 'text', value: from ? from.service : '', placeholder: 'web', autocapitalize: 'off', spellcheck: 'false' });
  const port = h('input', { type: 'number', min: 1, max: 65535, value: from ? from.port : 80 });
  // Quick start: an image from Docker Hub (or any registry) and its port
  // write a compose file with a data folder, which can then be edited.
  const image = h('input', { type: 'text', placeholder: 'such as louislam/uptime-kuma:2', autocapitalize: 'off', spellcheck: 'false' });
  const dataPath = h('input', { type: 'text', placeholder: 'such as /app/data (optional)', autocapitalize: 'off', spellcheck: 'false' });
  const quick = from ? null : h('details', { class: 'quick' }, h('summary', {}, 'Start from an image on Docker Hub'),
    h('div', { class: 'row' }, field('Image', image, 'Pin a version tag rather than latest.'), field('Its data folder', dataPath, 'Inside the container; kept in ./data, and backed up.')),
    h('button', { type: 'button', onclick: () => {
      const img = image.value.trim();
      if (!/^[a-z0-9][a-z0-9._\/:@-]{1,200}$/i.test(img)) { err.show(new Error('Enter an image, such as louislam/uptime-kuma:2')); return; }
      const svc = (img.split('/').pop().split(/[:@]/)[0].toLowerCase().replace(/[^a-z0-9_.-]/g, '-') || 'app');
      const vol = dataPath.value.trim() ? `\n    volumes: ["./data:${dataPath.value.trim()}"]` : '';
      compose.value = `services:\n  ${svc}:\n    image: ${img}\n    restart: unless-stopped${vol}\n`;
      service.value = svc;
      if (!title.value) title.value = svc;
      err.show(null);
    } }, 'Write the compose file'));
  const close = modal([h('h2', {}, from ? `Install ${from.title}` : 'Your own app'),
    from ? h('div', { class: 'notice small' }, 'From the community catalogue. Project OWN hasn\'t checked it like its own apps: before it runs, Docker reads it and the server holds it to the same rules as your own apps.') : null,
    quick,
    h('form', { onsubmit: async (e) => {
      e.preventDefault(); err.show(null);
      const custom = { title: title.value.trim(), compose: compose.value, service: service.value.trim(), port: Number(port.value), source: from ? `community:${from.name}` : '', folders: from ? from.folders : undefined };
      try {
        const r = await api('POST', '/api/apps', { name: 'custom', domain: domain.value, custom, anyway: true });
        close();
        const res = await runJob(r.job, `Installing ${custom.title}`);
        showAppReady({ title: custom.title, after: from && from.after ? from.after : 'Give the site a free certificate, then open it.' }, res);
      } catch (e2) { err.show(e2); }
    } },
    field('Name', title),
    field('Address', domain, 'A domain or subdomain for it, pointed at this server. It gets its own site with HTTPS.'),
    field('Compose file', compose, 'Images only. Folders it mounts must be inside its own folder (such as ./data). Privileged mode, extra capabilities, devices and the host network aren\'t allowed. Its own published ports are replaced by the web port below, behind its site.'),
    h('div', { class: 'row' }, field('Web service', service, 'The service that serves the page.'), field('Its port', port, 'Inside the container.')),
    err, h('div', { class: 'actions' }, h('button', { type: 'button', onclick: () => close() }, 'Cancel'), h('button', { class: 'primary', type: 'submit' }, 'Install'))),
  ]);
}

// ---------------------------------------------------------------- import from cPanel

// uploadFile sends a file as the request body, reporting progress.
function uploadFile(path, file, onProgress) {
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest();
    x.open('POST', path);
    x.setRequestHeader('X-CSRF-Token', state.csrf);
    x.setRequestHeader('Content-Type', 'application/octet-stream');
    x.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
    x.onload = () => {
      let data = null;
      try { data = JSON.parse(x.responseText); } catch (_) { /* not JSON */ }
      if (x.status >= 200 && x.status < 300) resolve(data);
      else reject(new Error((data && data.error) || `The upload failed (error ${x.status})`));
    };
    x.onerror = () => reject(new Error('The upload was cut off; check the connection and try again.'));
    x.send(file);
  });
}

async function importView() {
  const err = errorBox();
  const box = h('div', { class: 'card', style: 'max-width:760px' });
  const file = h('input', { type: 'file', accept: '.tar.gz,.tgz,application/gzip' });
  const bar = h('div', { class: 'meter', hidden: true }, h('span', { style: 'width:0%' }));
  const start = () => box.replaceChildren(h('h2', { style: 'margin-top:0' }, 'Bring an account over from cPanel'),
    h('p', {}, 'Each domain becomes a site with its files, and each database comes over with its users and their passwords, so WordPress and other apps keep working as they are.'),
    h('ol', { class: 'small' },
      h('li', {}, 'In cPanel, open Backup and download a full account backup (a .tar.gz file). In WHM it\'s a cpmove file.'),
      h('li', {}, 'Choose it here. Nothing changes until you\'ve seen what\'s in it.')),
    field('Account backup', file), bar,
    h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: async () => {
      err.show(null);
      const f = file.files[0];
      if (!f) { err.show(new Error('Choose the backup file first.')); return; }
      bar.hidden = false;
      try {
        const up = await uploadFile('/api/import/cpanel', f, (p) => { bar.firstChild.style.width = `${Math.round(p * 100)}%`; });
        const r = await api('POST', `/api/import/cpanel/${up.id}/inspect`);
        const plan = await runJob(r.job, 'Looking inside the backup');
        review(up.id, plan);
      } catch (e) { err.show(e); bar.hidden = true; }
    } }, 'Upload and look inside')));
  const review = (id, plan) => {
    const acct = plan.account;
    const domBoxes = plan.domains.map((d) => {
      const cb = h('input', { type: 'checkbox', checked: !d.clash, disabled: !!d.clash, value: d.name });
      const php = d.phpVersion && d.phpVersion !== d.php ? `PHP ${d.php} (it had ${d.phpVersion}: check the site)` : `PHP ${d.php}`;
      return h('label', { class: 'check' }, cb, h('span', {}, d.name, h('div', { class: 'hint' },
        d.clash || `${d.kind === 'main' ? 'Main domain' : d.kind === 'addon' ? 'Addon domain' : 'Subdomain'} · ${php} · from ${d.docRoot}${d.aliases && d.aliases.length ? ' · also ' + d.aliases.join(', ') : ''}`)));
    });
    const dbBoxes = acct.databases.map((db) => {
      const clash = plan.dbClash[db];
      const cb = h('input', { type: 'checkbox', checked: !clash, disabled: clash, value: db });
      const users = acct.dbUsers.filter((u) => u.databases.includes(db));
      const reset = users.filter((u) => u.needsPassword).map((u) => u.name);
      return h('label', { class: 'check' }, cb, h('span', {}, db, h('div', { class: 'hint' },
        clash ? 'A database with this name is already here'
          : `${users.length ? 'Users: ' + users.map((u) => u.name).join(', ') : 'No users'}${plan.dbSites[db] ? ' · used by ' + plan.dbSites[db] : ''}${reset.length ? ' · new password for ' + reset.join(', ') + ' (its old one can\'t come over)' : ''}`)));
    });
    const accounts = acct.mailAccounts || [];
    const mailCb = h('input', { type: 'checkbox', checked: plan.mailInstalled && accounts.length > 0 });
    const reset = accounts.filter((m) => m.needsPassword).map((m) => m.address);
    let mailPart = null;
    if (accounts.length && plan.mailInstalled) {
      mailPart = h('div', {}, h('h3', {}, 'Email'),
        h('label', { class: 'check' }, mailCb, h('span', {}, `${plural(accounts.length, 'email account')}${(acct.forwards || []).length ? ' and ' + plural(acct.forwards.length, 'forward') : ''}, with their passwords and mail`,
          h('div', { class: 'hint' }, `For the domains you import: ${accounts.map((m) => m.address).join(', ')}${reset.length ? ' · new password for ' + reset.join(', ') + ' (its old one is of a kind that can\'t come over)' : ''}`))),
        h('p', { class: 'small muted' }, 'Mail that arrives on the old server after the backup isn\'t in it: point the domain\'s MX records here right after importing.'));
    } else if (acct.mailboxes) {
      mailPart = h('div', { class: 'notice warn small' }, `${plural(acct.mailboxes, 'email account')} ${acct.mailboxes === 1 ? 'isn\'t' : 'aren\'t'} brought over: email isn't installed on this server. Install it on the Email page and import again to bring them over with their mail, or keep them where they are for now.`);
    }
    box.replaceChildren(h('h2', { style: 'margin-top:0' }, `Account ${acct.user || ''}`),
      h('h3', {}, 'Domains'), ...(domBoxes.length ? domBoxes : [h('p', { class: 'muted' }, 'None found.')]),
      h('h3', {}, 'Databases'), ...(dbBoxes.length ? dbBoxes : [h('p', { class: 'muted' }, 'None.')]),
      mailPart,
      acct.skipped && acct.skipped.length ? h('div', { class: 'notice small' }, 'Left out: ', acct.skipped.join('; ')) : null,
      h('div', { class: 'actions' },
        h('button', { onclick: async () => { try { await api('DELETE', `/api/import/cpanel/${id}`); } catch (_) { /* gone already */ } start(); } }, 'Cancel'),
        h('button', { class: 'primary', onclick: async () => {
          err.show(null);
          const domains = domBoxes.map((l) => l.querySelector('input')).filter((c) => c.checked).map((c) => c.value);
          const databases = dbBoxes.map((l) => l.querySelector('input')).filter((c) => c.checked).map((c) => c.value);
          try {
            const r = await api('POST', `/api/import/cpanel/${id}/run`, { domains, databases, mail: mailCb.checked });
            done(await runJob(r.job, 'Importing'));
          } catch (e) { err.show(e); }
        } }, 'Import')));
  };
  const done = (res) => {
    const pw = (res.databases || []).flatMap((d) => (d.users || []).filter((u) => u.password).map((u) => ({ db: d.name, ...u })));
    box.replaceChildren(h('h2', { style: 'margin-top:0' }, 'Imported'),
      h('ul', {}, (res.sites || []).map((s) => h('li', {}, s.ok ? h('a', { href: `#/site/${s.siteId}` }, s.domain) : s.domain, s.ok ? ` · PHP ${s.php}` : ` · ${s.error}`))),
      (res.databases || []).length ? h('p', {}, 'Databases: ', res.databases.map((d) => d.ok ? d.name : `${d.name} (${d.error})`).join(', ')) : null,
      pw.length ? h('div', {}, h('p', { class: 'small' }, 'These users got new passwords, as their old ones couldn\'t come over. Put each in the site\'s settings (wp-config.php for WordPress). They aren\'t shown again.'),
        h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'User'), h('th', {}, 'Database'), h('th', {}, 'New password'))),
          h('tbody', {}, pw.map((u) => h('tr', {}, h('td', { class: 'mono' }, u.name), h('td', {}, u.db), h('td', {}, h('span', { class: 'mono' }, u.password), ' ', copyButton(u.password))))))) : null,
      (res.mail || []).length ? h('p', {}, 'Email: ', res.mail.map((m) => m.ok ? m.address : `${m.address} (${m.error})`).join(', '), ' · ', h('a', { href: '#/mail' }, 'Email page')) : null,
      (res.mail || []).some((m) => m.password) ? h('div', {}, h('p', { class: 'small' }, 'These mailboxes got new passwords, as their old ones couldn\'t come over. Give each to its owner for their mail app. They aren\'t shown again.'),
        h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Mailbox'), h('th', {}, 'New password'))),
          h('tbody', {}, res.mail.filter((m) => m.password).map((m) => h('tr', {}, h('td', {}, m.address), h('td', {}, h('span', { class: 'mono' }, m.password), ' ', copyButton(m.password))))))) : null,
      (res.mail || []).length ? h('p', { class: 'small' }, 'For email: add the DNS records shown on the Email page (MX first), so new mail comes here.') : null,
      h('p', { class: 'small' }, 'Next: try each site with this server\'s address in your computer\'s hosts file, or point its DNS here, then get it a free certificate from its page.'),
      h('div', { class: 'actions' }, h('a', { class: 'btn primary', href: '#/sites' }, 'Go to Sites')));
  };
  start();
  return h('div', {}, pageTop('Import from cPanel', 'Move a hosting account over: its sites, files, databases and their passwords.'), err, box);
}

// ---------------------------------------------------------------- email

const mailSize = (mb) => (mb >= 1024 ? `${+(mb / 1024).toFixed(1)} GB` : `${mb} MB`);
const MAIL_LIMITS = [['1024', '1 GB'], ['5120', '5 GB'], ['10240', '10 GB'], ['0', 'No limit']];

// showMailPassword shows a mailbox's new password, once.
function showMailPassword(address, password, domain) {
  const close = modal([h('h2', {}, address),
    h('p', { class: 'small' }, 'Save this password now: it isn\'t shown again. You can always make a new one.'),
    h('div', { class: 'secret' }, password),
    h('table', {}, h('tbody', {}, [['Username', address], ['Reading mail (IMAP)', `${domain}, port 993, SSL/TLS`], ['Sending mail (SMTP)', `${domain}, port 465, SSL/TLS (or 587, STARTTLS)`]]
      .map(([k, v]) => h('tr', {}, h('th', {}, k), h('td', {}, v))))),
    h('div', { class: 'actions' }, copyButton(password), h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))], { canClose: () => false });
}

async function mailView() {
  const [d, sites] = await Promise.all([api('GET', '/api/mail'), api('GET', '/api/sites')]);
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const err = errorBox();
  const top = pageTop('Email', 'Mailboxes and forwards for your sites\' domains, read and sent with any mail app.');
  if (!d.installed) {
    return h('div', {}, top, err, h('div', { class: 'card' },
      h('p', {}, 'Email isn\'t installed on this server yet. It adds Postfix (sends and receives mail), Dovecot (keeps the mailboxes) and OpenDKIM (signs mail so it arrives), about 40 MB of memory.'),
      h('p', { class: 'small muted' }, 'Mail this server sends only arrives if other servers trust it. Before you rely on it, run Doctor\'s email check: many cloud providers block port 25 at first, and the server\'s address needs a reverse DNS name.'),
      admin ? h('div', { class: 'actions', style: 'justify-content:flex-start' },
        h('button', { class: 'primary', onclick: async () => {
          try { const r = await api('POST', '/api/packages/install', { names: ['mail'] }); await runJob(r.job, 'Installing email'); render(); } catch (e) { err.show(e); }
        } }, 'Install email'), h('a', { class: 'btn', href: '#/doctor' }, 'Open Doctor'))
        : h('p', { class: 'small' }, 'Ask an owner or admin to install it.')));
  }
  const withMail = new Set(d.domains.map((x) => x.domain));
  const free = sites.filter((s) => s.level === 'manage' && !withMail.has(s.domain));
  const pick = h('select', { style: 'width:auto' }, free.map((s) => h('option', { value: s.id }, s.domain)));
  const enable = free.length ? h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Turn on email for a site'),
    h('p', { class: 'small muted' }, 'Its domain gets mailboxes. Mail apps connect to the domain itself, with the site\'s certificate.'),
    h('div', { class: 'actions', style: 'justify-content:flex-start;margin-top:0' }, pick, h('button', { class: 'primary', onclick: async () => {
      try { await api('POST', '/api/mail/domains', { siteId: pick.value }); toast('Email is on. Add the DNS records shown, so mail finds its way.'); render(); } catch (e) { err.show(e); }
    } }, 'Turn on'))) : null;
  const host = h('input', { type: 'text', value: d.host, placeholder: 'mail.example.com' });
  const settings = admin ? h('details', { class: 'card' }, h('summary', {}, 'Mail server name'),
    h('form', { onsubmit: async (e) => {
      e.preventDefault();
      try { await api('PUT', '/api/mail/settings', { host: host.value.trim() }); toast('Saved'); render(); } catch (e2) { err.show(e2); }
    } }, field('Name', host, 'The name this server gives when it sends mail. Ask your server provider to set the reverse DNS (PTR) of its IP address to this name: many mail services distrust mail without it. Empty: the first domain with email.'),
    h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Save')))) : null;
  return h('div', {}, top, err,
    d.domains.length ? null : h('div', { class: 'card' }, h('div', { class: 'empty' }, free.length ? 'No domain has email yet.' : 'No domain has email yet. Add a site first: each site\'s domain can have email.')),
    d.domains.map((dom) => mailDomainCard(dom, err)), enable, mailExtras(d, admin, err), settings);
}

// The spam filter and webmail: whether they're here, and how to add them.
function mailExtras(d, admin, err) {
  const spam = d.spam
    ? [h('span', { class: 'badge good' }, 'Spam filter on'), ' Rspamd checks the mail that arrives: what looks like spam goes to each mailbox\'s Junk folder, and obvious spam is refused.']
    : [h('span', { class: 'badge' }, 'Spam filter off'), ' Every message that arrives lands in the inbox.'];
  const install = !d.spam && admin ? h('div', { class: 'actions', style: 'justify-content:flex-start;margin-top:0' }, h('button', { onclick: async () => {
    try { const r = await api('POST', '/api/packages/install', { names: ['spam'] }); await runJob(r.job, 'Installing the spam filter'); render(); } catch (e) { err.show(e); }
  } }, 'Install the spam filter'), h('span', { class: 'small muted' }, 'Rspamd, about 125 MB of memory. It learns from what people mark as spam.')) : null;
  const webmail = d.webmail
    ? ['Webmail: ', h('a', { href: d.webmail, target: '_blank', rel: 'noopener noreferrer' }, d.webmail), h('span', { class: 'small muted' }, ' (Roundcube). Sign in with a mailbox\'s full address and its password.')]
    : admin ? ['No webmail yet. ', h('a', { href: '#/apps' }, 'Add Roundcube from Apps'), h('span', { class: 'small muted' }, ' to read and send mail in the browser.')]
      : ['No webmail on this server.'];
  const l = d.spam && d.learned;
  const learn = l ? h('p', { class: 'small muted' }, 'It learns: from mail that is clearly spam or clearly not, and from what people move into Junk (spam) or out of it (not spam), in any mail app. ',
    l.spam >= l.needed && l.ham >= l.needed ? `It's using what it learned from ${l.spam} spam and ${l.ham} good messages.`
      : `So far ${l.spam} spam and ${l.ham} good messages; it starts using what it learned after ${l.needed} of each.`) : null;
  return h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Spam filter and webmail'), h('p', {}, ...spam), learn, install, h('p', {}, ...webmail));
}

function mailDomainCard(dom, err) {
  const manage = dom.manage;
  const statusCells = new Map();
  const records = h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Type'), h('th', {}, 'Name'), h('th', {}, 'Value'), h('th', {}, ''))),
    h('tbody', {}, dom.records.map((r) => {
      const st = h('td', { class: 'small' });
      statusCells.set(r.name + r.type + r.value.slice(0, 8), st);
      return h('tr', {}, h('td', {}, r.type), h('td', { class: 'mono small' }, r.name),
        h('td', {}, h('div', { class: 'mono small', style: 'word-break:break-all' }, r.value), h('div', { class: 'small muted' }, r.why), copyButton(r.value)), st);
    })));
  const checkDNS = h('button', { onclick: async () => {
    try {
      const res = await api('GET', `/api/mail/domains/${dom.domain}/dns`);
      for (const c of res) {
        const cell = statusCells.get(c.name + c.type + c.value.slice(0, 8));
        if (!cell) continue;
        const [cls, text] = { ok: ['good', 'Found'], missing: ['bad', 'Missing'], different: ['warn', 'Different'] }[c.status];
        cell.replaceChildren(h('span', { class: 'badge ' + cls }, text), c.found ? h('div', { class: 'muted mono', style: 'word-break:break-all' }, c.found) : null);
      }
    } catch (e) { err.show(e); }
  } }, 'Check DNS');

  const boxes = dom.mailboxes.length ? h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Mailbox'), h('th', {}, 'Used'), h('th', {}, ''))),
    h('tbody', {}, dom.mailboxes.map((m) => h('tr', {}, h('td', {}, m.address),
      h('td', { class: 'small' }, `${mailSize(m.usedMb)} of ${m.quotaMb ? mailSize(m.quotaMb) : 'no limit'}`),
      h('td', {}, manage ? [
        h('button', { class: 'link', onclick: async () => {
          if (!(await confirmBox(`New password for ${m.address}?`, 'The old one stops working at once, in every mail app that uses it.', 'Make a new one'))) return;
          try { const r = await api('PATCH', `/api/mail/mailboxes/${m.address}`, { newPassword: true }); showMailPassword(m.address, r.password, dom.domain); } catch (e) { err.show(e); }
        } }, 'New password'), ' ',
        h('button', { class: 'link', onclick: () => {
          const sel = h('select', {}, MAIL_LIMITS.map(([v, t]) => h('option', { value: v, selected: +v === (m.quotaMb || 0) ? 'selected' : null }, t)));
          const close = modal([h('h2', {}, `Size limit for ${m.address}`), field('Limit', sel), h('div', { class: 'actions' },
            h('button', { onclick: () => close() }, 'Cancel'),
            h('button', { class: 'primary', onclick: async () => { try { await api('PATCH', `/api/mail/mailboxes/${m.address}`, { quotaMb: +sel.value }); close(); render(); } catch (e) { err.show(e); } } }, 'Save'))]);
        } }, 'Size limit'), ' ',
        h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => {
          if (!(await confirmBox(`Delete ${m.address}?`, 'Its mail is deleted too (the site\'s backups still have it). Mail sent to it afterwards bounces.', 'Delete', true))) return;
          try { await api('DELETE', `/api/mail/mailboxes/${m.address}`); render(); } catch (e) { err.show(e); }
        } }, 'Delete')] : null))))) : h('div', { class: 'empty' }, 'No mailboxes yet.');

  const local = h('input', { type: 'text', placeholder: 'alice', autocapitalize: 'off', spellcheck: 'false', style: 'width:auto' });
  const limit = h('select', { style: 'width:auto' }, MAIL_LIMITS.map(([v, t]) => h('option', { value: v }, t)));
  const addBox = manage ? h('form', { class: 'actions', style: 'justify-content:flex-start', onsubmit: async (e) => {
    e.preventDefault();
    try {
      const r = await api('POST', '/api/mail/mailboxes', { address: `${local.value.trim()}@${dom.domain}`, quotaMb: +limit.value });
      showMailPassword(r.address, r.password, dom.domain);
    } catch (e2) { err.show(e2); }
  } }, local, h('span', {}, '@' + dom.domain), limit, h('button', { class: 'primary', type: 'submit' }, 'Add mailbox')) : null;

  const forwards = dom.aliases.length ? h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Address'), h('th', {}, 'Goes to'), h('th', {}, ''))),
    h('tbody', {}, dom.aliases.map((a) => h('tr', {}, h('td', {}, a.address), h('td', { class: 'small' }, a.to.join(', ')),
      h('td', {}, manage ? h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => {
        if (!(await confirmBox(`Remove the forward ${a.address}?`, 'Mail sent to it afterwards bounces.', 'Remove', true))) return;
        try { await api('DELETE', `/api/mail/aliases/${a.address}`); render(); } catch (e) { err.show(e); }
      } }, 'Remove') : null))))) : null;
  const fLocal = h('input', { type: 'text', placeholder: 'info', autocapitalize: 'off', spellcheck: 'false', style: 'width:auto' });
  const fTo = h('input', { type: 'text', placeholder: 'alice@' + dom.domain + ', you@gmail.com', autocapitalize: 'off', spellcheck: 'false' });
  const addForward = manage ? h('details', {}, h('summary', {}, 'Add a forward'),
    h('form', { onsubmit: async (e) => {
      e.preventDefault();
      try { await api('POST', '/api/mail/aliases', { address: `${fLocal.value.trim()}@${dom.domain}`, to: fTo.value.split(',') }); render(); } catch (e2) { err.show(e2); }
    } }, h('div', { class: 'actions', style: 'justify-content:flex-start' }, fLocal, h('span', {}, '@' + dom.domain)),
    field('Goes to', fTo, 'One or more addresses, separated by commas: mailboxes here or anywhere else. The mailboxes here can also send as this address.'),
    h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Add forward')))) : null;

  const off = manage ? h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => {
    const del = h('input', { type: 'checkbox' });
    const close = modal([h('h2', {}, `Turn off email for ${dom.domain}?`),
      h('p', {}, 'Its mailboxes and forwards are removed, and mail sent to the domain bounces.'),
      h('label', { class: 'check' }, del, h('span', {}, 'Also delete its mail now (otherwise it stays on the server, and comes back if you turn email on again)')),
      h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'), h('button', { class: 'danger', onclick: async () => {
        try { await api('DELETE', `/api/mail/domains/${dom.domain}${del.checked ? '?deleteMail=1' : ''}`); close(); render(); } catch (e) { err.show(e); }
      } }, 'Turn off'))]);
  } }, 'Turn off email') : null;
  const log = manage ? h('button', { onclick: async () => {
    try { const l = await api('GET', `/api/mail/log?domain=${dom.domain}`); modal([h('h2', {}, `${dom.domain}: mail log`), h('div', { class: 'log' }, l.text || '(nothing yet)'),
      h('p', { class: 'small muted' }, 'What the mail servers did with mail to and from this domain, newest at the bottom.')]); } catch (e) { err.show(e); }
  } }, 'Mail log') : null;

  return h('div', { class: 'card' },
    h('div', { class: 'topline' }, h('h2', { style: 'margin-top:0' }, dom.domain), h('div', { class: 'row' }, log, h('a', { class: 'btn', href: `#/site/${dom.siteId}` }, 'Its site'))),
    h('p', { class: 'small muted' }, `Mail apps: reading (IMAP) ${dom.domain} port 993, sending (SMTP) ${dom.domain} port 465 or 587. The username is the whole address.`),
    h('h3', {}, 'Mailboxes'), boxes, addBox,
    h('h3', {}, 'Forwards'), forwards || h('div', { class: 'empty small' }, 'No forwards.'), addForward,
    h('details', {}, h('summary', {}, 'DNS records'),
      h('p', { class: 'small' }, 'Add these at the company that runs the domain\'s DNS, then check them here. Mail needs the MX record; the others make sure mail from this domain arrives instead of landing in spam.'),
      records, h('div', { class: 'actions', style: 'justify-content:flex-start' }, checkDNS)),
    h('div', { class: 'actions' }, off));
}

// ---------------------------------------------------------------- backups

// protectionNote says whether a hacked server could delete the offsite copies.
function protectionNote(pr) {
  const how = h('details', { class: 'small' }, h('summary', {}, 'How to protect them'),
    h('p', {}, 'Use storage that keeps old versions with Object Lock, in Compliance mode, for as many days as you\'d need to notice trouble (30 is a good start). Then this server\'s key can hide files but not delete them, and a site can be brought back as it was before.'),
    h('p', {}, 'Backblaze B2: make the bucket with Object Lock on, then set its default retention (Compliance, 30 days) and the lifecycle rule "Keep prior versions for this number of days: 31". AWS S3 and Wasabi: Object Lock on the bucket with a default retention in Compliance mode, and a rule that expires old versions after the lock ends. Cloudflare R2 doesn\'t keep versions, so it can\'t do this.'),
    h('p', {}, 'See ', h('a', { href: 'https://zaimzamzuri.my/project-own/docs/backups.html#locked', target: '_blank', rel: 'noopener' }, 'Backups that can\'t be deleted'), '.'));
  if (!pr) return h('div', { class: 'small muted' }, 'Couldn\'t tell whether these copies can be deleted from this server.', how);
  if (!pr.checked) return h('div', { class: 'notice small' }, pr.problem || 'Couldn\'t read the bucket\'s settings.', how);
  if (pr.protected) return h('div', { class: 'notice good small' }, h('b', {}, 'Protected. '), `Each copy is locked for ${pr.days} days (Compliance mode), so even a hacked server can't delete it in that time.`,
    pr.restoreAt ? '' : ' This server\'s rclone is too old to bring sites back as they were at an earlier time (Ubuntu 22.04); a newer system can.');
  if (pr.partly) return h('div', { class: 'notice warn small' }, h('b', {}, 'Partly protected. '), `Copies are locked for ${pr.days} days in Governance mode, which a key allowed to bypass it can still delete. Backblaze's Read and Write keys can. Switch the default retention to Compliance mode.`, how);
  const why = pr.versioning !== 'Enabled' ? 'The bucket doesn\'t keep old versions' : !pr.locked ? 'Object Lock is off' : 'Object Lock has no default retention';
  return h('div', { class: 'notice warn small' }, h('b', {}, 'Not protected. '), `${why}, so anyone with this server's key could delete the copies too.`, how);
}

function offsiteWhere(o) {
  if (!o) return '';
  if (o.kind === 'drive' || o.kind === 'onedrive') return `${o.kind === 'drive' ? 'Google Drive' : 'OneDrive'} · folder ${o.path}`;
  return o.kind === 's3' ? `${o.endpoint ? o.endpoint.replace(/^https?:\/\//, '') : 'Amazon S3'} · bucket ${o.bucket}${o.path ? ' / ' + o.path : ''}`
    : `${o.user}@${o.host}${o.port && o.port !== 22 ? ':' + o.port : ''}:${o.path || '(home folder)'}`;
}

// offsiteForm connects (or changes) where offsite copies go.
function offsiteForm(cur, err, server) {
  const kind = h('select', {}, h('option', { value: 's3' }, 'S3-compatible storage (AWS, Backblaze B2, Cloudflare R2, Wasabi, MinIO)'),
    h('option', { value: 'sftp' }, 'Another server, NAS or PC, over SFTP'),
    h('option', { value: 'drive' }, 'Google Drive'), h('option', { value: 'onedrive' }, 'OneDrive'));
  kind.value = (cur && cur.kind) || 's3';
  const v = (k, d = '') => (cur && cur[k]) || d;
  const inp = (k, ph, d) => h('input', { type: 'text', value: v(k, d), placeholder: ph || '', autocapitalize: 'off', spellcheck: 'false' });
  const endpoint = inp('endpoint', 'https://s3.eu-central-003.backblazeb2.com');
  const region = inp('region', 'us-east-1');
  const bucket = inp('bucket', 'my-backups');
  const access = inp('accessKey', '');
  const secret = h('input', { type: 'password', placeholder: cur && cur.kind === 's3' ? 'Leave empty to keep the saved one' : '', autocomplete: 'off' });
  const host = inp('host', 'backup.example.com or 192.168.1.20');
  const port = h('input', { type: 'number', min: 1, max: 65535, value: v('port', 22) });
  const user = inp('user', 'backup');
  const path = inp('path', '', `project-own/${server || 'server'}`.toLowerCase().replace(/[^a-z0-9._/-]/g, '-'));
  const keyBox = h('div');
  const token = h('textarea', { rows: 4, class: 'mono', spellcheck: 'false', placeholder: (cur && (cur.kind === 'drive' || cur.kind === 'onedrive')) ? 'Leave empty to keep the saved one' : '{"access_token":"...","refresh_token":"...",...}' });
  const authCmd = h('span', { class: 'mono' });
  const cloud = h('div', {}, h('p', { class: 'small' }, 'Connect it from your own computer, where you can sign in with a browser: install ',
      h('a', { href: 'https://rclone.org/downloads/', target: '_blank', rel: 'noopener noreferrer' }, 'rclone'), ', then run ', authCmd, ' ', copyButton(() => authCmd.textContent),
      '. Your browser opens; allow access, and rclone prints a token. Paste all of it here.'),
    field('Token', token, 'Kept only on this server, readable only by root. With Google Drive, Project OWN can only see the files it made itself, never the rest of your Drive.'));
  const s3 = h('div', {}, field('Endpoint', endpoint, 'Leave empty for Amazon S3. For others, it\'s on the provider\'s bucket page.'),
    field('Region', region, 'Optional for most providers.'), field('Bucket', bucket, 'Create it first at the provider. Turning on versioning there protects the copies even if this server is broken into.'),
    field('Access key', access), field('Secret key', secret, 'Kept only on this server, readable only by root.'));
  const sftp = h('div', {}, field('Host', host), field('Port', port), field('User', user,
    'A user on that machine that can write to the folder below.'), keyBox);
  const show = async () => {
    s3.hidden = kind.value !== 's3'; sftp.hidden = kind.value !== 'sftp';
    cloud.hidden = kind.value !== 'drive' && kind.value !== 'onedrive';
    authCmd.textContent = `rclone authorize "${kind.value === 'onedrive' ? 'onedrive' : 'drive'}"`;
    if (!cloud.hidden && !path.value.trim()) path.value = 'Project-OWN-backups';
    if (kind.value === 'sftp' && !keyBox.childNodes.length) {
      try {
        const k = await api('GET', '/api/backups/offsite/key');
        keyBox.replaceChildren(h('p', { class: 'small' }, 'Add this server\'s key to ', h('span', { class: 'mono' }, '~/.ssh/authorized_keys'), ' for that user on the other machine:'),
          h('div', { class: 'row' }, h('span', { class: 'mono small', style: 'word-break:break-all' }, k.publicKey), copyButton(k.publicKey)));
      } catch (e) { err.show(e); }
    }
  };
  kind.onchange = show; show();
  return h('form', { onsubmit: async (e) => {
    e.preventDefault(); err.show(null);
    const body = kind.value === 's3'
      ? { kind: 's3', endpoint: endpoint.value.trim(), region: region.value.trim(), bucket: bucket.value.trim(), accessKey: access.value.trim(), secretKey: secret.value.trim(), path: path.value.trim() }
      : kind.value === 'sftp' ? { kind: 'sftp', host: host.value.trim(), port: Number(port.value) || 22, user: user.value.trim(), path: path.value.trim() }
        : { kind: kind.value, token: token.value.trim(), path: path.value.trim() };
    try { const r = await api('PUT', '/api/backups/offsite', body); await runJob(r.job, 'Connecting offsite copies'); render(); } catch (e2) { err.show(e2); }
  } }, field('Where to', kind), s3, sftp, cloud, field('Folder', path, 'Each site\'s backups go in a folder of its own inside this one.'),
  h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, cur ? 'Save and check' : 'Connect')));
}

async function backupsView() {
  const d = await api('GET', '/api/backups/offsite');
  const err = errorBox();
  const owner = state.me.role === 'owner';
  const o = d.offsite;
  const off = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Offsite copies'));
  if (!o) {
    off.append(h('p', {}, 'Backups are kept on this server. If the server itself is lost, so are they. Copy them somewhere else as well: they\'re encrypted before they leave, so the place they go can\'t read them.'),
      owner ? offsiteForm(null, err, d.server) : h('p', { class: 'small muted' }, 'Only an owner can set this up.'));
  } else {
    const changing = h('div');
    off.append(h('p', {}, h('span', { class: 'badge good' }, 'On'), ' ', offsiteWhere(o)),
      h('p', { class: 'small muted' }, `Connected ${ago(o.connectedAt)}${o.connectedBy ? ' by ' + o.connectedBy : ''}. Each site's backups are copied right after they're taken; what the keep rule removes here is removed there too.`),
      d.sites.length ? h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Site'), h('th', {}, 'Last copied'))),
        h('tbody', {}, d.sites.map((s) => h('tr', {}, h('td', {}, s.domain),
          h('td', {}, s.offsiteErr ? h('span', { class: 'badge bad', title: s.offsiteErr }, 'Failed') : s.lastOffsite ? ago(s.lastOffsite) : h('span', { class: 'muted' }, 'not yet')),
        )))) : null,
      d.sites.some((s) => s.offsiteErr) ? h('div', { class: 'notice bad small' }, d.sites.filter((s) => s.offsiteErr).map((s) => h('div', {}, `${s.domain}: ${s.offsiteErr}`))) : null,
      o.kind === 's3' ? protectionNote(d.protection) : null,
      h('div', { class: 'actions' },
        h('button', { class: 'primary', onclick: async () => { try { const r = await api('POST', '/api/backups/offsite/copy'); await runJob(r.job, 'Copying backups offsite'); render(); } catch (e) { err.show(e); render(); } } }, 'Copy now'),
        owner ? h('button', { onclick: () => changing.replaceChildren(offsiteForm(o, err, d.server)) }, 'Change') : null,
        owner ? h('button', { class: 'danger', onclick: async () => {
          if (!(await confirmBox('Turn offsite copies off?', 'Backups stay on this server. What was already copied stays where it is; delete it there if you no longer want it.', 'Turn off', true))) return;
          try { await api('DELETE', '/api/backups/offsite'); toast('Offsite copies are off'); render(); } catch (e) { err.show(e); }
        } }, 'Turn off') : null),
      changing);
  }

  const kit = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Recovery kit'),
    h('p', {}, 'Each site\'s backups are locked with a key that lives on this server. If the server is lost, the offsite copies can only be opened with these keys. Download the recovery kit and keep it somewhere safe, off this server: a password manager is ideal.'),
    d.kitAt ? h('p', { class: 'small muted' }, `Last downloaded ${ago(d.kitAt)}.`) : null,
    d.kitMissing ? h('div', { class: 'notice warn small' }, d.kitAt
      ? `${plural(d.kitMissing, 'site')} ${d.kitMissing === 1 ? 'is' : 'are'} newer than your kit. Download it again.` : 'You haven\'t downloaded the recovery kit yet.') : null,
    owner ? h('button', { class: 'primary', onclick: async () => {
      try {
        const k = await api('GET', '/api/backups/kit');
        const blob = new Blob([JSON.stringify(k, null, 2) + '\n'], { type: 'application/json' });
        const a = h('a', { href: URL.createObjectURL(blob), download: `project-own-recovery-kit-${(k.server || 'server').replace(/[^A-Za-z0-9.-]/g, '-')}-${k.created.slice(0, 10)}.json` });
        document.body.append(a); a.click(); a.remove();
        toast('Recovery kit downloaded: keep it safe');
        render();
      } catch (e) { err.show(e); }
    } }, 'Download the recovery kit') : h('p', { class: 'small muted' }, 'Only an owner can download it.'));

  const recover = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Bring sites back'),
    h('p', {}, 'On a new server after losing the old one: connect offsite copies to the same place the old server used (or put the backup stores from a copy on your PC in /var/backups/own), then choose its recovery kit. Each site comes back with its files, databases and passwords.'));
  if (owner) {
    const list = h('div');
    const file = h('input', { type: 'file', accept: '.json,application/json', onchange: async () => {
      err.show(null); list.replaceChildren();
      let k;
      try { k = JSON.parse(await file.files[0].text()); } catch (_) { err.show(new Error('That file isn\'t a recovery kit.')); return; }
      if (k.kind !== 'project-own-recovery-kit' || !Array.isArray(k.sites)) { err.show(new Error('That file isn\'t a Project OWN recovery kit.')); return; }
      let there = [];
      try { there = (await api('GET', '/api/backups/offsite/sites')).ids; } catch (e) { err.show(e); return; }
      const kinds = { php: (s) => 'PHP ' + s.phpVersion, static: () => 'Static', node: () => 'Node.js app', python: () => 'Python app', ruby: () => 'Ruby app', balancer: (s) => `Load balancer to ${(s.backends || []).length} backends` };
      const boxes = k.sites.map((s) => {
        const ok = there.includes(s.id) || s.kind === 'balancer'; // a balancer is just its settings
        const box = h('input', { type: 'checkbox', checked: ok, disabled: !ok && !(o && o.kind === 's3'), value: s.id });
        return h('label', { class: 'check' }, box, h('span', {}, s.domain, h('div', { class: 'hint' }, ok
          ? `${(kinds[s.kind] || (() => s.kind))(s)}${s.databases && s.databases.length ? ', with ' + plural(s.databases.length, 'database') : ''}`
          : o && o.kind === 's3' ? 'Not in the offsite copy now: it may be there at an earlier time' : 'No copy of this site at the offsite place or on this server')));
      }).concat((k.apps || []).map((a) => {
        const ok = there.includes(a.id);
        const box = h('input', { type: 'checkbox', checked: ok, disabled: !ok && !(o && o.kind === 's3'), value: a.id });
        return h('label', { class: 'check' }, box, h('span', {}, a.domain || a.name, h('div', { class: 'hint' }, ok
          ? `App: ${a.name}` : 'No backups of this app at the offsite place (its backups may be off)')));
      }));
      const when = h('input', { type: 'datetime-local', 'aria-label': 'As they were at' });
      const goBack = o && o.kind === 's3' ? h('details', { style: 'margin:.6rem 0' }, h('summary', {}, 'As they were at an earlier time'),
        field('As they were at', when, 'Your time. For when the old server was hacked and its last copies are spoiled: pick a time before the trouble began. It needs storage that keeps versions (Object Lock), and works on Debian 12, Ubuntu 24.04 and newer.')) : null;
      list.replaceChildren(h('p', { class: 'small muted' }, `Kit from ${k.server || 'a server'}, made ${fmtDate(k.created)}.`), ...boxes, goBack,
        h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: async () => {
          const sites = boxes.map((b) => b.querySelector('input')).filter((b) => b.checked).map((b) => b.value);
          let at;
          if (when.value) { at = new Date(when.value); if (isNaN(at)) { err.show(new Error('That time isn\'t right.')); return; } }
          try {
            const r = await api('POST', '/api/backups/recover', { kit: k, sites, at: at ? at.toISOString() : undefined });
            const res = await runJob(r.job, 'Bringing them back');
            const bad = (res && res.sites || []).filter((s) => s.ok && !s.loads);
            toast(bad.length ? `Back, but check: ${bad.map((s) => s.domain).join(', ')}` : 'All back');
            location.hash = '#/sites';
          } catch (e) { err.show(e); }
        } }, 'Bring them back')));
    } });
    recover.append(field('Recovery kit', file));
    recover.append(list);
  } else {
    recover.append(h('p', { class: 'small muted' }, 'Only an owner can do this.'));
  }
  return h('div', {}, pageTop('Backups', 'Each site\'s own backups are on its Backups tab. Here: copies off this server, and getting sites back if it\'s lost.'), err, off, kit, recover);
}

// ---------------------------------------------------------------- security

const jailNames = { sshd: 'SSH logins', 'own-panel': 'Sign-ins to this panel', 'own-wordpress': 'WordPress and webmail logins', 'own-mail-send': 'Sending mail', 'own-mail-read': 'Reading mail' };

async function securityView() {
  const [sec, pk] = await Promise.all([api('GET', '/api/security'), api('GET', '/api/packages')]);
  const err = errorBox();
  const p = pk.packages.find((x) => x.name === 'fail2ban');
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Stop password guessing (fail2ban)'));
  if (!sec.fail2ban) {
    card.append(h('p', {}, 'Bots try thousands of passwords on SSH, this panel and WordPress login pages. fail2ban notices an address that keeps failing and bans it for an hour, longer if it comes back.'),
      h('p', { class: 'small muted' }, 'The server itself and your own devices on Tailscale are never banned. ', p ? `About ${fmtMB(p.memoryMb)} of memory.` : ''),
      h('button', { class: 'primary', onclick: async () => {
        try { const r = await api('POST', '/api/packages/install', { names: ['fail2ban'] }); await runJob(r.job, 'Installing fail2ban'); render(); } catch (e) { err.show(e); }
      } }, 'Install fail2ban'));
  } else if (!sec.running) {
    card.append(h('div', { class: 'notice bad' }, 'fail2ban is installed but not running. Doctor shows how to start it.'));
  } else {
    const banned = sec.jails.reduce((n, j) => n + j.banned.length, 0);
    card.append(h('p', {}, h('span', { class: 'badge good' }, 'On'), ' ', banned ? `${plural(banned, 'address')} banned right now.` : 'Nobody is banned right now.'),
      h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Watching'), h('th', {}, 'Banned now'), h('th', {}, 'Bans so far'))),
        h('tbody', {}, sec.jails.map((j) => h('tr', {}, h('td', {}, jailNames[j.name] || j.name),
          h('td', {}, j.banned.length ? j.banned.map((ip) => h('div', { class: 'row' }, h('span', { class: 'mono' }, ip),
            h('button', { class: 'link', onclick: async () => {
              if (!(await confirmBox(`Unban ${ip}?`, 'It can try again straight away. If it keeps guessing, it gets banned again.', 'Unban'))) return;
              try { await api('POST', '/api/security/unban', { ip }); toast(`${ip} unbanned`); render(); } catch (e) { err.show(e); }
            } }, 'Unban'))) : h('span', { class: 'muted' }, 'none')),
          h('td', {}, j.total))))),
      h('p', { class: 'small muted' }, 'Banned yourself by mistake? Sign in from another network (or your phone\'s data), or run ', h('span', { class: 'mono' }, 'sudo fail2ban-client unban YOUR-IP'), ' on the server.'));
  }
  const run = (kind, title) => h('button', { class: 'primary', onclick: async () => {
    try { const r = await api('POST', `/api/security/${kind}`); await runJob(r.job, title); render(); } catch (e) { err.show(e); }
  } }, title);
  const weekly = h('input', { type: 'checkbox', checked: !!sec.weekly, onchange: async () => {
    try { await api('PUT', '/api/security/settings', { weekly: weekly.checked }); toast(weekly.checked ? 'Weekly checks on' : 'Weekly checks off'); } catch (e) { weekly.checked = !weekly.checked; err.show(e); }
  } });
  const extras = (sec.lynis || sec.clamav) ? h('div', { class: 'card' }, h('label', { class: 'check' }, weekly,
    h('span', {}, 'Run these every week', h('div', { class: 'hint' }, 'At night (between 2 and 5 am server time), the check-up and the malware scan run by themselves. Doctor and the Dashboard show anything they find.')))) : null;
  return h('div', {}, pageTop('Security', 'Extra protection for this server. Everything here is optional.'), err, card,
    auditCard(sec, pk, err, run), malwareCard(sec, pk, err, run), extras, syslogCard());
}

// syslogCard sends the server's logs to a log server (syslog).
function syslogCard() {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Send logs to a log server'));
  const err = errorBox();
  const draw = (d) => {
    const cur = d.syslog;
    const host = h('input', { type: 'text', placeholder: 'logs.example.com', value: cur ? cur.host : '', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Log server' });
    const port = h('input', { type: 'number', min: 1, max: 65535, placeholder: '514', value: cur ? cur.port : '', style: 'max-width:8rem', 'aria-label': 'Port' });
    const proto = h('select', { 'aria-label': 'How' }, [['tls', 'TLS (encrypted, port 6514)'], ['tcp', 'TCP (port 514)'], ['udp', 'UDP (port 514)']].map(([v, t]) => h('option', { value: v, selected: cur ? cur.protocol === v : v === 'tls' }, t)));
    const what = h('select', { 'aria-label': 'What' }, [['all', 'All the server\'s logs'], ['security', 'Only security: sign-ins, the activity log, bans']].map(([v, t]) => h('option', { value: v, selected: cur ? cur.what === v : v === 'all' }, t)));
    const ca = h('textarea', { rows: 4, placeholder: '-----BEGIN CERTIFICATE-----', spellcheck: 'false', 'aria-label': 'CA certificate' });
    const caField = field('Its CA certificate (only if it isn\'t from a public CA)', ca, 'For a log server with a certificate from your own CA, as on many office networks.');
    const sync = () => { caField.hidden = proto.value !== 'tls'; port.placeholder = proto.value === 'tls' ? '6514' : '514'; };
    proto.addEventListener('change', sync); sync();
    const act = (fn) => async () => { err.show(null); try { draw(await fn()); } catch (e) { err.show(e); } };
    card.replaceChildren(h('h2', { style: 'margin-top:0' }, 'Send logs to a log server'),
      h('p', { class: 'small' }, 'Keeps a copy of the server\'s logs on a log server (syslog), such as Graylog, Wazuh, Splunk or your own rsyslog: every service, SSH sign-ins, and this panel\'s activity log. Lines wait on the server while the log server can\'t be reached.'),
      cur ? h('p', {}, h('span', { class: 'badge good' }, 'On'), ' ', `${cur.host}:${cur.port} over ${cur.protocol.toUpperCase()}, ${cur.what === 'all' ? 'all the logs' : 'security only'}`,
        h('span', { class: 'small muted' }, ` · since ${ago(cur.since)}${cur.by ? ' by ' + cur.by : ''}`)) : null,
      cur ? h('div', { class: 'actions', style: 'justify-content:flex-start' },
        h('button', { onclick: async () => { err.show(null); try { const r = await api('POST', '/api/syslog/test', {}); toast(r.running ? 'Sent: look for "' + r.line + '"' : 'Written, but rsyslog isn\'t running'); } catch (e) { err.show(e); } } }, 'Send a test line'),
        h('button', { class: 'danger', onclick: async () => { if (await confirmBox('Stop sending logs?', 'The log server keeps what it has.', 'Stop', true)) act(() => api('DELETE', '/api/syslog'))(); } }, 'Stop sending')) : null,
      h('details', { open: !cur }, h('summary', {}, cur ? 'Change' : 'Set it up'),
        h('form', { onsubmit: (e) => { e.preventDefault(); act(() => api('PUT', '/api/syslog', { host: host.value, port: +port.value || 0, protocol: proto.value, what: what.value, ca: proto.value === 'tls' ? ca.value : '' }))(); } },
          field('Log server', host, 'Its host name or IP address. With TLS, its certificate must be for this name.'),
          h('div', { class: 'field' }, h('label', {}, 'How'), h('div', { class: 'row' }, proto, port)),
          field('What', what), caField,
          h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, cur ? 'Save' : 'Start sending')))),
      err);
  };
  card.append(h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Loading...'));
  api('GET', '/api/syslog').then(draw).catch((e) => card.append(h('div', { class: 'notice bad' }, e.message)));
  return card;
}

// installPrompt is a package's pitch and Install button, or why this server
// is too small for it.
function installPrompt(pk, name, err, what) {
  const p = pk.packages.find((x) => x.name === name);
  if (!p) return null;
  const small = p.minMemoryMb && pk.memTotalMb && pk.memTotalMb < p.minMemoryMb * 0.9;
  return h('div', {}, h('p', {}, p.purpose),
    small ? h('div', { class: 'notice warn small' }, `${p.title} needs a server with at least ${fmtMB(p.minMemoryMb)} of memory; this one has ${fmtMB(pk.memTotalMb)}.`)
      : h('div', {}, h('p', { class: 'small muted' }, p.memoryMb ? `About ${fmtMB(p.memoryMb)} of memory and ${fmtMB(p.diskMb)} of disk.` : `Uses memory only while it works, and ${fmtMB(p.diskMb)} of disk.`),
        h('button', { class: 'primary', onclick: async () => {
          try { const r = await api('POST', '/api/packages/install', { names: [name] }); await runJob(r.job, `Installing ${what}`); render(); } catch (e) { err.show(e); }
        } }, `Install ${what}`)));
}

function finding(f, cls) {
  return h('li', {}, h('span', { class: `badge ${cls}` }, f.id), ' ', f.text,
    f.detail ? h('div', { class: 'small muted' }, f.detail) : null,
    f.solution ? h('div', { class: 'small' }, f.solution) : null,
    h('div', { class: 'small' }, h('a', { href: `https://cisofy.com/lynis/controls/${encodeURIComponent(f.id)}/`, target: '_blank', rel: 'noopener noreferrer' }, 'What this means')));
}

function auditCard(sec, pk, err, run) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Security check-up (Lynis)'));
  if (!sec.lynis) {
    card.append(installPrompt(pk, 'lynis', err, 'Lynis'));
    return card;
  }
  const a = sec.audit;
  if (!a) {
    card.append(h('p', {}, 'Lynis looks at hundreds of settings, from SSH to file permissions, and gives the server a score out of 100 with a list of what to improve. It takes a minute or two.'), run('audit', 'Run the check-up'));
    return card;
  }
  const cls = a.score >= 70 ? 'meter' : a.score >= 55 ? 'meter warn' : 'meter bad';
  const bar = h('div', { class: cls, role: 'meter', 'aria-valuenow': a.score, 'aria-valuemin': 0, 'aria-valuemax': 100, 'aria-label': 'Security score' });
  bar.append(h('span', { style: `width:${a.score}%` }));
  card.append(h('div', { class: 'spread' }, h('div', {}, h('div', { class: 'stat' }, `${a.score}`, h('span', { class: 'small muted' }, ' / 100')),
    h('div', { class: 'small muted' }, `Checked ${a.finished} (server time), Lynis ${a.version}`)), run('audit', 'Run again')),
  bar,
  a.warnings.length ? h('div', {}, h('h3', {}, `Warnings (${a.warnings.length})`), h('ul', { class: 'findings' }, a.warnings.map((f) => finding(f, 'bad'))))
    : h('p', {}, h('span', { class: 'badge good' }, 'No warnings')),
  a.suggestions.length ? h('details', {}, h('summary', {}, `Suggestions (${a.suggestions.length})`),
    h('p', { class: 'small muted' }, 'General advice from Lynis. Not every suggestion fits every server: some are for machines with many users, or need a separate disk partition. Pick the ones that make sense, then run the check-up again to see the score change.'),
    h('ul', { class: 'findings' }, a.suggestions.map((f) => finding(f, 'warn')))) : null);
  return card;
}

function malwareCard(sec, pk, err, run) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Malware scan (ClamAV)'));
  if (!sec.clamav) {
    card.append(installPrompt(pk, 'clamav', err, 'ClamAV'));
    return card;
  }
  if (!sec.definitions) {
    card.append(h('div', { class: 'notice warn' }, 'ClamAV is downloading its virus definitions. This takes a few minutes after installing; then you can scan.'));
    return card;
  }
  const sc = sec.scan;
  card.append(h('div', { class: 'spread' }, h('div', {},
    sc ? h('p', { style: 'margin:0' }, sc.found.length ? h('span', { class: 'badge bad' }, `${plural(sc.found.length, 'file')} found`) : h('span', { class: 'badge good' }, 'Nothing found'),
      ` in ${sc.files.toLocaleString()} files, ${ago(sc.finished)}.`) : h('p', { style: 'margin:0' }, 'Not scanned yet. A scan reads every file of every site, at low priority so the sites stay fast.'),
    h('div', { class: 'small muted' }, `Virus definitions updated ${ago(sec.definitionsAt)}.`)), run('scan', sc ? 'Scan again' : 'Scan now')));
  if (sc && sc.found.length) {
    card.append(h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'File'), h('th', {}, 'Looks like'))),
      h('tbody', {}, sc.found.map((f) => h('tr', {}, h('td', {}, h('span', { class: 'mono' }, f.path)), h('td', {}, f.signature))))),
    h('div', { class: 'notice bad small' }, 'What to do: restore the site from a backup made before the file appeared, or delete the file over SFTP if you\'re sure it isn\'t yours. Then update the site\'s plugins and themes and change its passwords, since that\'s usually how it got in.'));
  }
  return card;
}

// ---------------------------------------------------------------- remote access

// applyPanelAccess changes who can reach the panel, then confirms the change
// from this page (if the page can't reach the panel any more, the old rules
// come back by themselves after 90 seconds).
async function applyPanelAccess(tailscaleOnly) {
  await api('PUT', '/api/remote/panel-access', { tailscaleOnly });
  await api('POST', '/api/firewall/confirm', {});
}

function tailscaleConnect() {
  let how = 'link';
  const err = errorBox();
  const key = h('input', { type: 'password', placeholder: 'tskey-auth-...', autocomplete: 'off' });
  const server = h('input', { type: 'text', placeholder: 'https://headscale.example.com' });
  const keyBox = h('div', { hidden: true }, field('Auth key', key, 'Make one in the Tailscale admin console, under Settings, then Keys.'));
  const body = h('div', {});
  let polling = false;
  const go = h('button', { class: 'primary', type: 'submit' }, 'Connect');
  const close = modal([h('h2', {}, 'Connect to Tailscale'),
    h('form', { onsubmit: async (e) => {
      e.preventDefault(); err.show(null);
      try {
        const rv = await api('POST', '/api/remote/tailscale', { authKey: how === 'key' ? key.value : '', loginServer: server.value.trim() });
        if (rv.tailscale.state === 'Running') { close(); toast('Connected to Tailscale'); render(); return; }
        if (rv.tailscale.authUrl) {
          go.hidden = true;
          body.replaceChildren(h('p', {}, 'Open this link and sign in. On a phone, scan the code with the camera.'),
            h('img', { class: 'qr', src: rv.authQr, alt: 'QR code for the Tailscale sign-in link' }),
            h('p', {}, h('a', { href: rv.tailscale.authUrl, target: '_blank', rel: 'noopener noreferrer' }, rv.tailscale.authUrl)),
            h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Waiting for you to sign in...'));
          polling = true;
          const poll = async () => {
            if (!polling) return;
            try {
              const now = await api('GET', '/api/remote');
              if (now.tailscale.state === 'Running') { polling = false; close(); toast('Connected to Tailscale'); render(); return; }
            } catch (_) { /* try again */ }
            setTimeout(poll, 3000);
          };
          setTimeout(poll, 3000);
        }
      } catch (e2) { err.show(e2); }
    } },
    choiceCards([{ value: 'link', title: 'Sign in with a link', text: 'Sign in with your Tailscale account in the browser or on your phone.', recommended: true },
      { value: 'key', title: 'Use an auth key', text: 'For servers you set up for others, or many at once.' }], how, (v) => { how = v; keyBox.hidden = v !== 'key'; }),
    keyBox,
    h('details', {}, h('summary', {}, 'Use your own control server (Headscale)'),
      field('Control server address', server, 'Leave empty to use Tailscale\'s own. Headscale is a free control server you can host yourself.')),
    body, err, h('div', { class: 'actions' }, h('button', { type: 'button', onclick: () => close() }, 'Cancel'), go)),
  ], { onClose: () => { polling = false; } });
}

async function remoteView() {
  const [rv, pk] = await Promise.all([api('GET', '/api/remote'), api('GET', '/api/packages')]);
  const err = errorBox();
  const ts = rv.tailscale, tu = rv.tunnel;
  // Element.append() would print null as text; h() skips it, so this does too.
  const put = (el, ...kids) => el.append(...kids.flat().filter((k) => k !== null && k !== undefined && k !== false));
  const install = (name, title) => h('button', { class: 'primary', onclick: async () => {
    try { const r = await api('POST', '/api/packages/install', { names: [name] }); await runJob(r.job, `Installing ${title}`); render(); } catch (e) { err.show(e); }
  } }, `Install ${title}`);
  const cost = (name) => {
    const p = pk.packages.find((x) => x.name === name);
    return p ? (p.memoryMb ? `About ${fmtMB(p.memoryMb)} of memory, ${fmtMB(p.diskMb)} of disk.` : `Uses memory only while it runs. ${fmtMB(p.diskMb)} of disk.`) : '';
  };

  // Tailscale: private access for your own devices
  const tsCard = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Your devices, from anywhere (Tailscale)'));
  if (!ts.installed) {
    put(tsCard, h('p', {}, 'Tailscale joins this server, your laptop and your phone in a private network. You can open the panel and your sites from anywhere, and nothing is opened to the internet. Good for a server at home or in an office.'),
      h('p', { class: 'small muted' }, 'Free for personal use; you sign in with Google, Microsoft, GitHub or an email address. ', cost('tailscale')),
      install('tailscale', 'Tailscale'));
  } else if (ts.state === 'Running') {
    put(tsCard, h('p', {}, h('span', { class: 'badge good' }, 'Connected'), ' as ', h('strong', {}, ts.name || (ts.ips || [])[0] || 'this server'), ts.tailnet ? ` in ${ts.tailnet}` : ''),
      (ts.problems || []).length ? h('div', { class: 'notice warn small' }, 'Tailscale says: ', ts.problems.join(' ')) : null);
    if (rv.panelUrl) {
      put(tsCard, h('div', { class: 'row', style: 'align-items:flex-start;gap:1.2rem' },
        h('img', { class: 'qr', src: rv.panelQr, alt: 'QR code for the panel\'s Tailscale address' }),
        h('div', { style: 'flex:1;min-width:14rem' }, h('p', {}, 'Open the panel from any of your devices that have Tailscale:'),
          h('p', {}, h('span', { class: 'mono' }, rv.panelUrl), ' ', copyButton(rv.panelUrl)),
          h('p', { class: 'small muted' }, 'On a phone, scan the code with the camera. Your sites answer on this address too.'))));
    }
    if (rv.tailscaleOnly) {
      put(tsCard, h('div', { class: 'notice good' }, 'The panel only accepts connections through Tailscale, so it can\'t be reached from the internet.'),
        h('button', { onclick: async () => {
          try { await applyPanelAccess(false); toast('The panel can be reached from anywhere again'); render(); } catch (e) { err.show(e); }
        } }, 'Allow the panel from anywhere again'));
    } else {
      put(tsCard, h('h3', {}, 'Hide the panel from the internet'),
        h('p', { class: 'small' }, 'Then only your own devices with Tailscale can open the panel. Your sites stay public as they are.'),
        rv.viaTailscale ? h('button', { onclick: async () => {
          if (!(await confirmBox('Only allow the panel through Tailscale?', 'You\'ll need Tailscale on any device you use to manage this server. If something goes wrong, the old rules come back by themselves after 90 seconds.', 'Hide the panel'))) return;
          try { await applyPanelAccess(true); toast('The panel is now hidden from the internet'); render(); } catch (e) { err.show(e); }
        } }, 'Only allow the panel through Tailscale')
          : h('p', { class: 'small muted' }, 'To turn this on, first open the panel through its Tailscale address above, so you can\'t lock yourself out.'));
    }
    put(tsCard, h('div', { class: 'actions' }, h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => {
      if (!(await confirmBox('Disconnect from Tailscale?', 'Your devices won\'t reach this server through Tailscale until you connect again.', 'Disconnect', true))) return;
      try { await api('POST', '/api/remote/tailscale/logout', {}); toast('Disconnected'); render(); } catch (e) { err.show(e); }
    } }, 'Disconnect')));
  } else {
    put(tsCard, h('p', {}, h('span', { class: 'badge warn' }, 'Not connected'), ' Sign in to add this server to your Tailscale network.'),
      h('button', { class: 'primary', onclick: () => tailscaleConnect() }, 'Connect'));
  }

  // Cloudflare Tunnel: public sites without opening ports
  const cfCard = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Sites online without opening ports (Cloudflare Tunnel)'));
  if (!tu.installed) {
    put(cfCard, h('p', {}, 'Put your sites on the internet from a home PC or an office network: no router settings, no fixed IP address. Visitors reach Cloudflare, which passes them through a connection this server opens itself.'),
      h('p', { class: 'small muted' }, 'Share links need no account. Your own domain needs a free Cloudflare account. ', cost('cloudflared')),
      install('cloudflared', 'Cloudflare Tunnel'));
  } else {
    put(cfCard, h('h3', {}, 'Share links'),
      h('p', { class: 'small' }, 'A temporary public address for one site, to show someone your work. Make one from the site\'s page. Links stop after 24 hours.'),
      rv.shares.length ? h('table', {}, h('tbody', {}, rv.shares.map((s) => h('tr', {}, h('td', {}, h('a', { href: `#/site/${s.siteId}` }, s.domain)),
        h('td', {}, h('a', { href: s.url, target: '_blank', rel: 'noopener noreferrer', class: 'mono' }, s.url.replace('https://', ''))),
        h('td', {}, copyButton(s.url), ' ', h('button', { class: 'link', onclick: async () => { try { await api('DELETE', `/api/sites/${s.siteId}/share`); render(); } catch (e) { err.show(e); } } }, 'Stop'))))))
        : h('p', { class: 'muted small' }, 'No share links right now.'));

    put(cfCard, h('h3', {}, 'Your own domain'));
    if (tu.configured) {
      put(cfCard, h('p', {}, tu.connected ? h('span', { class: 'badge good' }, 'Connected') : tu.running ? h('span', { class: 'badge warn' }, 'Connecting') : h('span', { class: 'badge bad' }, 'Not running'),
        ' ', h('span', { class: 'small muted' }, `Tunnel ${tu.tunnelId}`)),
        !tu.connected && tu.log ? h('details', {}, h('summary', {}, 'Why isn\'t it connected?'), h('div', { class: 'log' }, tu.log),
          h('p', { class: 'small' }, 'Check that the token is right and the tunnel still exists in Cloudflare.')) : null,
        h('p', { class: 'small' }, 'In Cloudflare, add a public hostname to the tunnel for each site (Cloudflare may call it a published application route):'),
        rv.sites.length ? h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Hostname'), h('th', {}, 'Service'), h('th', {}, 'URL'))),
          h('tbody', {}, rv.sites.map((d) => h('tr', {}, h('td', { class: 'mono' }, d), h('td', {}, 'HTTP'), h('td', { class: 'mono' }, 'localhost:80')))))
          : h('p', { class: 'muted small' }, 'Add a site first.'),
        h('p', { class: 'small muted' }, 'Cloudflare gives visitors a certificate, so these sites don\'t need one from Let\'s Encrypt.'),
        h('div', { class: 'actions' }, h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => {
          if (!(await confirmBox('Turn off the tunnel?', 'Sites served through it stop answering until you set it up again.', 'Turn off', true))) return;
          try { await api('DELETE', '/api/remote/tunnel'); toast('Tunnel turned off'); render(); } catch (e) { err.show(e); }
        } }, 'Turn off the tunnel')));
    } else {
      const token = h('textarea', { rows: 3, placeholder: 'Paste the install command or just the token', autocomplete: 'off', spellcheck: 'false' });
      put(cfCard, h('ol', { class: 'small' },
        h('li', {}, 'Your domain must use Cloudflare for its DNS (free). Sign in at ', h('a', { href: 'https://dash.cloudflare.com', target: '_blank', rel: 'noopener noreferrer' }, 'dash.cloudflare.com'), '.'),
        h('li', {}, 'Open Zero Trust, then Networks, then Tunnels, and create a tunnel of type Cloudflared. Give it any name.'),
        h('li', {}, 'Cloudflare shows an install command with a long token at the end. Copy it and paste it below.'),
        h('li', {}, 'Then add a public hostname for each site: the site\'s domain, service HTTP, URL localhost:80.')),
        h('form', { onsubmit: async (e) => {
          e.preventDefault(); err.show(null);
          try {
            const r = await api('PUT', '/api/remote/tunnel', { token: token.value });
            toast(r.tunnel.connected ? 'Tunnel connected' : 'Tunnel saved; still connecting'); render();
          } catch (e2) { err.show(e2); }
        } }, field('Tunnel token', token, 'It\'s kept in a file only the system can read, never in the activity log.'),
        h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Connect the tunnel'))));
    }
  }
  return h('div', {}, pageTop('Remote access', 'Reach this server from anywhere, even at home behind a router, without opening ports.'), err, tsCard, cfCard);
}

// DEPLOY_PRESETS are the quick settings each kind of site offers when it's
// connected to Git: [title, folder it serves, build commands, kept between
// deploys]. An app's build sees its own settings (DATABASE_URL, ...).
const DEPLOY_PRESETS = {
  php: [
    ['Laravel', 'public', 'composer install --no-dev --optimize-autoloader\nphp artisan migrate --force', '.env, storage'],
    ['WordPress', '', '', 'wp-content/uploads, wp-config.php'],
    ['Built front-end (dist)', 'dist', 'npm ci\nnpm run build', ''],
    ['Plain files', '', '', ''],
  ],
  // Rails keeps its SQLite databases and uploads in storage, so it's kept.
  ruby: [
    ['Rails', '', 'bundle config set --local without \'development test\'\nbundle install\nbin/rails assets:precompile\nbin/rails db:prepare', 'storage'],
    ['Sinatra or Rack', '', 'bundle config set --local without \'development test\'\nbundle install', ''],
  ],
  python: [
    ['Django', '', 'pip install -r requirements.txt\npython manage.py migrate --noinput', ''],
    ['Flask or FastAPI', '', 'pip install -r requirements.txt', ''],
  ],
  node: [['Node.js app', '', 'npm ci\nnpm run build --if-present', '']],
  bun: [['Bun app', '', 'bun install', '']],
  go: [['Go app', '', 'go build -o app .', '']],
};
DEPLOY_PRESETS.static = DEPLOY_PRESETS.php;
const deployPresets = (kind) => DEPLOY_PRESETS[kind] || (['deno', 'java', 'command'].includes(kind) ? [] : DEPLOY_PRESETS.php);

// A kept path with a dot in its last part is a file (.env, wp-config.php);
// the rest are folders (storage, uploads), as deploys treat them.
const isKeptFile = (p) => p.split('/').pop().includes('.');

// editKeptFile opens a kept file, such as .env, to read and change.
async function editKeptFile(site, path) {
  let cur;
  try { cur = await api('GET', `/api/sites/${site.id}/deploy/files?path=${encodeURIComponent(path)}`); } catch (e) { toast(e.message); return; }
  const text = h('textarea', { rows: 16, spellcheck: 'false', class: 'mono' });
  text.value = cur.content || '';
  const err = errorBox();
  const close = modal([h('h2', {}, `${path} on ${site.domain}`),
    h('p', { class: 'small muted' }, cur.exists ? 'Kept between deploys, readable by the site\'s user and the web server only. Only its name goes in the activity log.' : 'Not there yet: what you save here is what the first deploy uses.'),
    text, err,
    h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'), h('button', { class: 'primary', onclick: async () => {
      err.show(null);
      try { await api('PUT', `/api/sites/${site.id}/deploy/files`, { path, content: text.value }); toast(`Saved ${path}`); close(); } catch (e) { err.show(e); }
    } }, 'Save'))]);
}

// deployCard connects a site to a Git repository: deploy now, on every push,
// or from CI, with one-click rollback.
function deployCard(site, level) {
  const manage = level === 'manage', deploy = manage || level === 'deploy';
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Deploy from Git'));
  const body = h('div', {}, h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Checking...'));
  const err = errorBox();
  card.append(body, err);
  const reload = () => api('GET', `/api/sites/${site.id}/deploy`).then(draw).catch((e) => err.show(e));

  const settingsForm = (d) => {
    const repo = h('input', { type: 'text', value: d.repo || '', placeholder: 'git@github.com:you/app.git', spellcheck: 'false' });
    const branch = h('input', { type: 'text', value: d.branch || 'main', style: 'max-width:14rem' });
    const web = h('input', { type: 'text', value: d.webDir || '', placeholder: 'leave empty for the top folder', style: 'max-width:20rem' });
    const build = h('textarea', { rows: 3, placeholder: 'composer install --no-dev --optimize-autoloader', spellcheck: 'false' });
    build.value = d.build || '';
    const shared = h('input', { type: 'text', value: (d.shared || []).join(', '), placeholder: '.env, storage' });
    const auto = h('input', { type: 'checkbox', checked: d.connected ? d.auto : true });
    const preset = (w, b, sh) => { web.value = w; build.value = b; shared.value = sh; };
    return h('form', { onsubmit: async (e) => {
      e.preventDefault(); err.show(null);
      try {
        draw(await api('PUT', `/api/sites/${site.id}/deploy`, { repo: repo.value, branch: branch.value, webDir: web.value, build: build.value,
          shared: shared.value.split(',').map((x) => x.trim()).filter(Boolean), auto: auto.checked }));
        toast('Saved');
      } catch (e2) { err.show(e2); }
    } },
    field('Repository', repo, 'The SSH address (git@...) works for private repositories, with the deploy key shown after saving. Public ones can use https://.'),
    field('Branch', branch),
    deployPresets(site.kind).length ? h('div', { class: 'row small' }, 'Quick settings:', ...deployPresets(site.kind).map(([title, w, b, sh]) =>
      h('button', { type: 'button', class: 'link', onclick: () => preset(w, b, sh) }, title))) : null,
    field('Folder the site serves', web, 'Inside the repository, such as public (Laravel) or dist (a built front-end).'),
    field('Build commands', build, `Run in the new release, one per line, as the site's own user (${site.sysUser}). The deploy stops if one fails, and the site isn't changed.`),
    field('Kept between deploys', shared, 'Files and folders that aren\'t in Git and must survive each deploy, such as .env or uploads.'),
    h('label', { class: 'small' }, auto, ' Deploy when the branch gets a push (needs the webhook below)'),
    h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, d.connected ? 'Save' : 'Connect the repository')));
  };

  const draw = (d) => {
    if (!d.connected) {
      body.replaceChildren(h('p', { class: 'small' }, 'Deploy this site from GitHub, GitLab, Gitea or any Git server. Each deploy goes into its own release folder and switches over in one step, so visitors never see a half-finished site, and you can roll back with one click.'),
        manage ? h('details', {}, h('summary', {}, 'Connect a repository'), settingsForm(d)) : h('p', { class: 'small muted' }, 'Someone who manages this site can connect it.'));
      return;
    }
    const last = (d.history || [])[0];
    const rel = d.releases || { list: [], current: '' };
    body.replaceChildren(
      h('p', {}, h('span', { class: 'mono' }, d.repo), ' · ', h('strong', {}, d.branch), d.webDir ? ` · serves ${d.webDir}/` : '',
        last ? h('div', { class: 'small muted' }, last.ok ? h('span', { class: 'badge good' }, 'Live') : h('span', { class: 'badge bad' }, 'Last deploy failed'),
          ` ${(last.commit || '').slice(0, 7)} ${last.message || ''} · ${ago(last.finished || last.started)} by ${last.by}`) : h('div', { class: 'small muted' }, 'Not deployed yet.')),
      deploy ? h('button', { class: 'primary', onclick: async () => {
        err.show(null);
        try { const r = await api('POST', `/api/sites/${site.id}/deploy`, {}); await runJob(r.job, `Deploying ${site.domain}`); } catch (e) { err.show(e); }
        reload();
      } }, 'Deploy now') : null,
      last && !last.ok && last.error ? h('div', { class: 'notice bad small' }, last.error) : null,
      manage && (d.shared || []).some(isKeptFile) ? h('details', {}, h('summary', {}, 'Kept files (.env and the like)'),
        h('p', { class: 'small' }, 'Files kept between deploys, not in Git: the server\'s own settings. Edit one here; the next deploy (or the app\'s next start) uses it.'),
        h('div', { class: 'row' }, d.shared.filter(isKeptFile).map((f) => h('button', { onclick: () => editKeptFile(site, f) }, `Edit ${f}`)))) : null,
      manage && d.publicKey ? h('details', {}, h('summary', {}, 'Deploy key (for private repositories)'),
        h('p', { class: 'small' }, 'Add this key to the repository so this server can read it. On GitHub: the repository\'s Settings, Deploy keys, Add deploy key. Leave "Allow write access" off.'),
        h('div', { class: 'row' }, h('span', { class: 'mono small', style: 'word-break:break-all' }, d.publicKey), copyButton(d.publicKey))) : null,
      manage && d.webhookUrl ? h('details', {}, h('summary', {}, 'Deploy on every push (webhook)'),
        h('p', { class: 'small' }, 'On GitHub: the repository\'s Settings, Webhooks, Add webhook. Use these values, content type application/json, and just the push event. Because this panel\'s certificate is self-signed for now, choose "Disable SSL verification"; the secret still proves each request is genuine.'),
        h('table', {}, h('tbody', {},
          h('tr', {}, h('th', {}, 'Payload URL'), h('td', {}, h('span', { class: 'mono small' }, d.webhookUrl), ' ', copyButton(d.webhookUrl))),
          h('tr', {}, h('th', {}, 'Secret'), h('td', {}, h('span', { class: 'mono small' }, d.webhookSecret), ' ', copyButton(d.webhookSecret))))),
        h('p', { class: 'small muted' }, 'GitLab: Settings, Webhooks, with the secret as the "Secret token". Gitea and Forgejo: Settings, Webhooks. GitHub must be able to reach this panel; if it\'s only open to Tailscale, deploy from CI with an API token instead.')) : null,
      deploy && rel.list.length > 1 ? h('details', {}, h('summary', {}, 'Releases and rollback'),
        h('table', {}, h('tbody', {}, rel.list.map((name) => h('tr', {}, h('td', { class: 'mono small' }, name === 'before-git' ? 'before Git (the files from before)' : name),
          h('td', {}, name === rel.current ? h('span', { class: 'badge good' }, 'Live') : h('button', { class: 'link', onclick: async () => {
            if (!(await confirmBox(`Roll back to ${name}?`, 'The site switches to that release at once. You can switch again any time.', 'Roll back'))) return;
            try { draw(await api('POST', `/api/sites/${site.id}/deploy/rollback`, { release: name })); toast('Switched'); } catch (e) { err.show(e); }
          } }, 'Use this one'))))))) : null,
      (d.history || []).length ? h('details', {}, h('summary', {}, 'Recent deploys'),
        h('table', {}, h('tbody', {}, d.history.map((x) => h('tr', {}, h('td', { class: 'small nw' }, fmtDate(x.started)), h('td', { class: 'small' }, x.by),
          h('td', { class: 'small' }, x.ok ? h('span', { class: 'badge good' }, 'OK') : h('span', { class: 'badge bad' }, 'Failed')),
          h('td', { class: 'small' }, (x.commit || '').slice(0, 7), ' ', x.message || x.error || '')))))) : null,
      manage ? h('details', {}, h('summary', {}, 'Change settings'), settingsForm(d),
        h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => {
          if (!(await confirmBox('Disconnect the repository?', 'The site keeps serving its current files. Deploys and the webhook stop.', 'Disconnect', true))) return;
          try { draw(await api('DELETE', `/api/sites/${site.id}/deploy`)); } catch (e) { err.show(e); }
        } }, 'Disconnect')) : null);
  };
  reload();
  return card;
}

// sftpCard lets people upload a site's files with FileZilla, WinSCP or any
// SFTP app. A new password is shown once.
// limitsCard: the most of the server a site may use, and what it uses now.
const fmtMem = (b) => b >= 1 << 30 ? `${(b / (1 << 30)).toFixed(1)} GB` : `${Math.round(b / (1 << 20))} MB`;
const fmtCPU = (p) => p >= 95 ? `${(p / 100).toFixed(1)} cores` : `${Math.round(p)}% of a core`;
// bigUnit splits '56% of a core' or '251 MB' for a tile: the number big, its unit small.
const bigUnit = (t) => { const m = /^([0-9.]+%?)\s+(.*)$/.exec(t); return m ? [m[1], h('small', {}, m[2])] : [t]; };
const fmtMemMB = (mb) => mb >= 1024 ? `${+(mb / 1024).toFixed(1)} GB` : `${mb} MB`;
function limitChoices(values, current, label, none) {
  const vals = [...new Set([0, ...values, current || 0])].sort((a, b) => a - b);
  return h('select', { 'aria-label': none }, vals.map((v) => h('option', { value: v, selected: v === (current || 0) }, v ? label(v) : none)));
}
function limitsCard(site) {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Limits'));
  const err = errorBox();
  const draw = (d) => {
    const l = d.limits || {}, u = d.use || {}, srv = d.server || {};
    const php = site.kind === 'php', docker = !!site.appId;
    const parts = [docker
      ? h('p', { class: 'small' }, 'The most this app may use of the server, all its containers together (its database too). Over its memory limit, the kernel stops one of the app\'s own processes, never another site\'s. An app installed before Project OWN 0.30.0 restarts once when its limits are first saved, to move into its group.')
      : h('p', { class: 'small' }, 'The most this site may use of the server, counting everything it runs: ', php ? 'its PHP, ' : '', isApp(site.kind) ? 'its app, ' : '', 'its scheduled tasks and its SFTP sessions. Over its memory limit, the kernel stops one of the site\'s own processes, never another site\'s.')];
    if (!d.ready) parts.push(h('div', { class: 'notice warn small' }, 'This server can\'t group programs, so CPU, memory and process limits can\'t apply here. They need cgroups v2 under systemd, which containers such as LXC and OpenVZ often don\'t give.'));
    else if (php && !d.phpCounted) parts.push(h('div', { class: 'notice small' }, 'With Nginx or Apache, the site\'s PHP isn\'t counted here or held to its CPU and memory limits; PHP requests at once still applies.'));
    if (u.counted) {
      parts.push(h('div', { class: 'tiles' },
        h('div', { class: 'tile' }, h('div', { class: 'label' }, 'CPU, last minute'), h('div', { class: 'big' }, ...bigUnit(fmtCPU(u.cpu))), h('div', { class: 'sub' }, `busiest minute in the hour: ${fmtCPU(u.cpuHour)}`)),
        h('div', { class: 'tile' }, h('div', { class: 'label' }, 'Memory now'), h('div', { class: 'big' }, ...bigUnit(fmtMem(u.memory))), h('div', { class: 'sub' }, `most in the last hour: ${fmtMem(u.memoryHour)}`)),
        h('div', { class: 'tile' }, h('div', { class: 'label' }, 'Processes'), h('div', { class: 'big' }, String(u.processes)), h('div', { class: 'sub' }, 'and threads, now'))));
      if (u.oomHour) parts.push(h('div', { class: 'notice warn small' }, `In the last hour, ${u.oomHour === 1 ? 'one of its processes was' : u.oomHour + ' of its processes were'} stopped for going over the memory limit.`));
    } else if (d.ready) parts.push(h('p', { class: 'small muted' }, docker ? 'The app isn\'t counted yet: it\'s stopped, or was installed before Project OWN 0.30.0 and moves into its group when its limits are first saved.' : 'Nothing of the site\'s is running right now (PHP starts with the first visit).'));
    const cores = Math.max(1, srv.cpus || 1), memMB = srv.memoryMb || 0;
    const cpu = limitChoices([25, 50, 100, 200, 400, 800, 1600].filter((v) => v <= cores * 100), l.cpu, fmtCPU, 'No CPU limit');
    const mem = limitChoices([128, 256, 512, 1024, 2048, 4096, 8192, 16384].filter((v) => !memMB || v < memMB), l.memoryMb, fmtMemMB, 'No memory limit');
    const procs = limitChoices([64, 128, 256, 512, 1024], l.processes, (v) => `${v} processes`, 'No process limit');
    const usual = d.phpWorkers, now = l.phpWorkers || usual;
    const workers = php ? h('select', { 'aria-label': 'PHP requests at once' }, [...new Set([2, 4, 6, usual, 15, 20, 30, 50, now])].sort((a, b) => a - b)
      .map((v) => h('option', { value: v, selected: v === now }, v === usual ? `${v} (the usual)` : String(v)))) : null;
    if (admin) {
      parts.push(h('form', { onsubmit: async (e) => {
        e.preventDefault(); err.show(null);
        try {
          await api('PUT', `/api/sites/${site.id}/limits`, { cpu: +cpu.value, memoryMb: +mem.value, processes: +procs.value, phpWorkers: workers ? +workers.value : 0 });
          toast('Limits saved'); draw(await api('GET', `/api/sites/${site.id}/limits`));
        } catch (ex) { err.show(ex); }
      } },
        field('CPU', cpu, '100% is one core. Over it, the site slows down instead of slowing others.'),
        field('Memory', mem, docker ? 'All its containers together. Past it, nothing goes to swap.' : 'Its PHP, app and tasks together. Past it, nothing goes to swap.'),
        field('Processes', procs, 'Stops a runaway script from starting thousands of processes.'),
        workers ? field('PHP requests at once', workers, 'More wait their turn. Each can use up to PHP\'s memory limit (Optimize).') : null,
        h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Save limits'))));
    } else {
      const shown = [l.cpu ? `CPU ${fmtCPU(l.cpu)}` : '', l.memoryMb ? `memory ${fmtMemMB(l.memoryMb)}` : '', l.processes ? `${l.processes} processes` : '', php ? `${now} PHP requests at once` : ''].filter(Boolean);
      parts.push(h('p', { class: 'small' }, shown.length ? 'Limits: ' + shown.join(', ') + '. The server\'s admins set them.' : 'No limits. The server\'s admins set them.'));
    }
    card.replaceChildren(h('h2', { style: 'margin-top:0' }, 'Limits'), ...parts, err);
  };
  card.append(h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Checking...'));
  api('GET', `/api/sites/${site.id}/limits`).then(draw).catch((e) => card.append(h('div', { class: 'notice bad' }, e.message)));
  return card;
}

// usageCard: what each site uses, busiest first, to see which one slows the server.
function usageCard() {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'What each site uses'));
  const draw = (d) => {
    const sites = d.sites || [];
    const lim = (id) => { const l = (d.limits || {})[id] || {}; return [l.cpu ? fmtCPU(l.cpu) : '', l.memoryMb ? fmtMemMB(l.memoryMb) : '', l.processes ? `${l.processes} processes` : ''].filter(Boolean).join(', ') || 'none'; };
    card.replaceChildren(h('h2', { style: 'margin-top:0' }, 'What each site uses'),
      h('p', { class: 'small' }, 'Everything each site runs, counted together, busiest first. Set a site\'s limits on its page.'),
      !d.ready ? h('div', { class: 'notice warn small' }, 'This server can\'t group programs (it needs cgroups v2 under systemd), so sites can\'t be counted or limited here.') : null,
      d.ready && !d.phpCounted ? h('div', { class: 'notice small' }, 'With Nginx or Apache, PHP isn\'t counted here.') : null,
      sites.length ? h('div', { class: 'table-wrap' }, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Site'), h('th', {}, 'CPU, last minute'), h('th', {}, 'Busiest minute'), h('th', {}, 'Memory'), h('th', {}, 'Limits'))),
        h('tbody', {}, sites.map((u) => h('tr', {}, h('td', {}, h('a', { href: `#/site/${u.id}` }, u.domain)),
          h('td', {}, u.counted ? fmtCPU(u.cpu) : '-'), h('td', {}, u.counted ? fmtCPU(u.cpuHour) : '-'),
          h('td', {}, u.counted ? fmtMem(u.memory) : '-', u.oomHour ? h('span', { class: 'badge warn', style: 'margin-left:.4rem' }, 'over its limit') : null),
          h('td', { class: 'small' }, lim(u.id)))))))
        : h('p', { class: 'muted small' }, 'No sites yet.'));
  };
  card.append(h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Counting...'));
  api('GET', '/api/usage').then(draw).catch((e) => card.append(h('div', { class: 'notice bad' }, e.message)));
  return card;
}

// previewCard: an extra address to try the site at before its domain points here.
function previewCard(site) {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const card = h('div', { class: 'card' });
  const err = errorBox();
  const draw = (preview, base) => {
    const link = preview ? 'http://' + preview + '/' : '';
    const own = h('input', { type: 'text', value: base || '', placeholder: 'preview.example.com', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Your wildcard domain' });
    card.replaceChildren(h('h2', { style: 'margin-top:0' }, 'Preview address'),
      h('p', { class: 'small' }, 'Try the site before its domain points at this server, at an address of its own, over plain HTTP. ',
        base ? `It's under your own wildcard domain, ${base}.` : 'It uses sslip.io, a free public service whose names lead to the address in them: this server\'s public one.'),
      preview ? h('div', { class: 'row', style: 'flex-wrap:wrap' }, h('a', { class: 'mono', href: link, target: '_blank', rel: 'noopener' }, link),
        h('button', { class: 'link', onclick: () => { navigator.clipboard.writeText(link); toast('Copied'); } }, 'Copy')) : null,
      preview && site.kind === 'php' ? h('p', { class: 'small muted' }, 'Some apps, WordPress among them, send visitors on to the address they know (the domain), so they show fully only once it points here.') : null,
      h('div', { class: 'actions', style: 'justify-content:flex-start' },
        h('button', { class: preview ? '' : 'primary', onclick: async () => {
          err.show(null);
          try { const r = await api('POST', `/api/sites/${site.id}/preview`, { on: !preview }); draw(r.preview, base); } catch (e) { err.show(e); }
        } }, preview ? 'Turn off' : 'Make a preview address')),
      admin ? h('details', { class: 'small' }, h('summary', {}, 'Use your own wildcard domain'),
        h('p', {}, 'Point *.preview.example.com (any name you have) at this server, then enter preview.example.com here: preview addresses are then yours, and nothing goes through sslip.io. Leave it empty for sslip.io. It applies to every site\'s preview address.'),
        h('form', { class: 'row', onsubmit: async (e) => {
          e.preventDefault(); err.show(null);
          try { const r = await api('PUT', '/api/settings/preview', { domain: own.value }); const st = await api('GET', `/api/sites/${site.id}`); toast('Saved'); draw(st.preview, r.domain); } catch (ex) { err.show(ex); }
        } }, own, h('button', { type: 'submit' }, 'Save'))) : null,
      err);
  };
  api('GET', '/api/settings/preview').then((r) => draw(site.preview, r.domain)).catch(() => draw(site.preview, ''));
  return card;
}

// tasksCard: the site's own scheduled commands (cron jobs).
const TASK_EVERY = { minute: 'Every minute', '5m': 'Every 5 minutes', '15m': 'Every 15 minutes', '30m': 'Every 30 minutes', hourly: 'Every hour', daily: 'Every day at', weekly: 'Every Monday at' };
function tasksCard(site) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Scheduled tasks'));
  const err = errorBox();
  const base = `/api/sites/${site.id}/tasks`;
  const fmt = (t) => t ? new Date(t).toLocaleString() : '';
  const draw = (r) => {
    const tasks = r.tasks || [];
    const command = h('input', { type: 'text', placeholder: site.kind === 'php' ? 'php ../artisan schedule:run' : './backup.sh', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Command' });
    const every = h('select', { 'aria-label': 'How often' }, Object.entries(TASK_EVERY).map(([v, t]) => h('option', { value: v }, t)));
    const at = h('input', { type: 'time', value: '03:00', style: 'max-width:9rem', 'aria-label': 'At' });
    const sync = () => { at.hidden = every.value !== 'daily' && every.value !== 'weekly'; };
    every.addEventListener('change', sync); sync();
    const act = (fn) => async () => { err.show(null); try { draw(await fn()); } catch (e) { err.show(e); } };
    const when = (t) => TASK_EVERY[t.every] + (t.at ? ' ' + t.at : '');
    card.replaceChildren(h('h2', { style: 'margin-top:0' }, 'Scheduled tasks'),
      h('p', { class: 'small' }, 'Commands that run on a schedule (cron jobs), as the site\'s own user, in its public folder, with its ', site.kind === 'php' ? `PHP ${site.phpVersion}` : 'runtime', ' and settings. Times are the server\'s.'),
      tasks.length ? h('div', {}, tasks.map((t) => {
        const st = t.status || {};
        const badge = st.running ? h('span', { class: 'badge' }, 'Running') : st.lastExit === undefined || st.lastExit === null ? h('span', { class: 'badge' }, 'Not run yet')
          : st.lastExit === 0 ? h('span', { class: 'badge good' }, 'Last run OK') : h('span', { class: 'badge bad' }, `Last run failed (${st.result === 'timeout' ? 'took too long' : 'exit ' + st.lastExit})`);
        return h('div', { class: 'card', style: 'margin:.5rem 0' },
          h('div', { class: 'spread' }, h('span', { class: 'mono small', style: 'word-break:break-all' }, t.command), t.off ? h('span', { class: 'badge' }, 'Off') : badge),
          h('div', { class: 'small muted' }, when(t), st.lastRun ? ` · last ran ${fmt(st.lastRun)}` : '', !t.off && st.next ? ` · next ${fmt(st.next)}` : ''),
          st.output ? h('details', {}, h('summary', { class: 'small' }, 'Its last output'), h('pre', { class: 'mono small', style: 'white-space:pre-wrap;max-height:16rem;overflow:auto' }, st.output)) : null,
          h('div', { class: 'row', style: 'margin-top:.4rem' },
            h('button', { class: 'link', onclick: act(async () => { await api('POST', `${base}/${t.id}/run`, {}); toast('Started'); await new Promise((ok) => setTimeout(ok, 1500)); return api('GET', base); }) }, 'Run now'),
            h('button', { class: 'link', onclick: act(() => api('PUT', `${base}/${t.id}`, { off: !t.off })) }, t.off ? 'Turn on' : 'Turn off'),
            h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => { if (await confirmBox('Delete this task?', t.command, 'Delete', true)) act(() => api('DELETE', `${base}/${t.id}`))(); } }, 'Delete')));
      })) : h('p', { class: 'muted small' }, 'No tasks yet.'),
      h('details', {}, h('summary', {}, 'Add a task'),
        h('form', { onsubmit: (e) => { e.preventDefault(); act(() => api('POST', base, { command: command.value, every: every.value, at: at.hidden ? '' : at.value }))(); } },
          field('Command', command, 'One line. It runs in the site\'s public folder: a Laravel app deployed from Git runs its scheduler with php ../artisan schedule:run, every minute.'),
          h('div', { class: 'field' }, h('label', {}, 'When'), h('div', { class: 'row' }, every, at)),
          site.kind === 'php' ? h('p', { class: 'small' }, h('button', { type: 'button', class: 'link', onclick: () => { command.value = 'php ../artisan schedule:run'; every.value = 'minute'; sync(); } }, 'Laravel\'s scheduler')) : null,
          h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Add')))),
      err);
  };
  card.append(h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Checking...'));
  api('GET', base).then(draw).catch((e) => card.append(h('div', { class: 'notice bad' }, e.message)));
  return card;
}

// stagingCard: a copy of the site to try changes on, and pushing it back.
// On a copy, it says which site it copies and pushes to it.
function stagingCard(site) {
  const st = site.staging || {};
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const err = errorBox();
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Staging copy'));
  if (st.of) {
    const files = h('input', { type: 'checkbox', checked: true });
    const dbs = h('input', { type: 'checkbox', checked: (site.databases || []).length > 0, disabled: !(site.databases || []).length });
    card.append(h('p', { class: 'small' }, 'This is a staging copy of ', h('a', { href: `#/site/${st.of.id}` }, st.of.domain), ': try changes here, then push them to it.'),
      h('label', { class: 'check' }, files, h('span', {}, 'Its files', h('div', { class: 'hint' }, `${st.of.domain}'s files are replaced with these. Its .env or wp-config.php keeps pointing at its own databases.`))),
      h('label', { class: 'check' }, dbs, h('span', {}, 'Its databases', h('div', { class: 'hint' }, `${st.of.domain}'s databases are replaced with these copies; a WordPress site keeps its own address and search engine setting.`))),
      err,
      h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: async () => {
        err.show(null);
        const what = [files.checked ? 'files' : '', dbs.checked ? 'databases' : ''].filter(Boolean).join(' and ');
        if (!what) { err.show(new Error('Choose what to push.')); return; }
        if (!(await confirmBox(`Push to ${st.of.domain}?`, `${st.of.domain}'s ${what} are replaced with this copy's. A safety snapshot of it is taken first (see its Backups), and it's put back as it was if anything fails. Anything changed on ${st.of.domain} since the copy was made is replaced.`, 'Push to live', true))) return;
        try {
          const r = await api('POST', `/api/sites/${site.id}/staging/push`, { files: files.checked, database: dbs.checked });
          await runJob(r.job, `Pushing to ${st.of.domain}`);
          toast(`${st.of.domain} now has this copy's ${what}`);
        } catch (e) { err.show(e); }
      } }, `Push to ${st.of.domain}`)));
    return card;
  }
  const copies = st.copies || [];
  card.append(h('p', { class: 'small muted' }, 'A copy of this site at another domain, with its own copy of its databases, to try updates and changes on before they reach visitors. Push it back here when it\'s right.'));
  if (copies.length) card.append(h('p', { class: 'small' }, 'Copies: ', ...copies.flatMap((c, i) => [i ? ', ' : '', h('a', { href: `#/site/${c.id}` }, c.domain)])));
  if (!st.canCopy || !admin) return card;
  const domain = h('input', { type: 'text', value: 'staging.' + site.domain, autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'The copy\'s domain' });
  card.append(field('Its domain', domain, 'Point it at this server too. A WordPress copy asks search engines not to index it.'), err,
    h('div', { class: 'actions' }, h('button', { onclick: async () => {
      err.show(null);
      try {
        const r = await api('POST', `/api/sites/${site.id}/staging`, { domain: domain.value });
        const res = await runJob(r.job, `Copying ${site.domain}`);
        toast(`${res.domain || domain.value} is ready`);
        location.hash = `#/site/${res.siteId || r.siteId}`;
      } catch (e) { err.show(e); }
    } }, 'Make a staging copy')));
  return card;
}

function sftpCard(site, manage) {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Upload files (SFTP)'));
  const body = h('div', {}, h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Checking...'));
  const err = errorBox();
  card.append(body, err);
  const showPassword = (st) => {
    const close = modal([h('h2', {}, 'SFTP sign-in'),
      h('p', { class: 'small' }, 'Save the password now: it isn\'t shown again. You can always make a new one.'),
      h('table', {}, h('tbody', {}, [['Host', st.host], ['Port', String(st.port)], ['Username', st.user], ['Password', st.password]].map(([k, v]) =>
        h('tr', {}, h('th', {}, k), h('td', {}, h('span', { class: 'mono' }, v), ' ', k === 'Password' || k === 'Username' ? copyButton(v) : null))))),
      h('p', { class: 'small muted' }, 'If the domain doesn\'t point here yet, use the server\'s IP address as the host.'),
      h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => close() }, 'Done'))], { canClose: () => false });
  };
  const draw = (st) => {
    if (!st.enabled) {
      body.replaceChildren(h('p', { class: 'small' }, 'Upload and edit this site\'s files with an app such as FileZilla or WinSCP. You can only reach this site\'s folder, and there\'s no shell.'),
        manage ? h('button', { class: 'primary', onclick: async () => {
          err.show(null);
          try { const r = await api('POST', `/api/sites/${site.id}/sftp`, {}); draw(r); showPassword(r); } catch (e) { err.show(e); }
        } }, 'Turn on SFTP') : h('p', { class: 'small muted' }, 'Someone who manages this site can turn it on.'));
      return;
    }
    const key = h('textarea', { rows: 2, placeholder: 'ssh-ed25519 AAAA... you@laptop', spellcheck: 'false' });
    body.replaceChildren(
      h('table', {}, h('tbody', {},
        h('tr', {}, h('th', {}, 'Host'), h('td', {}, h('span', { class: 'mono' }, st.host))),
        h('tr', {}, h('th', {}, 'Port'), h('td', {}, h('span', { class: 'mono' }, String(st.port)))),
        h('tr', {}, h('th', {}, 'Username'), h('td', {}, h('span', { class: 'mono' }, st.user), ' ', copyButton(st.user))),
        h('tr', {}, h('th', {}, 'Folder'), h('td', {}, h('span', { class: 'mono' }, st.folder), h('div', { class: 'small muted' }, 'Put the site\'s files in public. It opens here when you connect.'))),
        st.keys.length ? h('tr', {}, h('th', {}, 'SSH keys'), h('td', {}, st.keys.map((k) => h('div', { class: 'mono small' }, k)))) : null)),
      manage ? h('div', { class: 'row' },
        h('button', { onclick: async () => {
          if (!(await confirmBox('Make a new SFTP password?', 'The old password stops working at once.', 'Make a new password'))) return;
          try { const r = await api('POST', `/api/sites/${site.id}/sftp`, { newPassword: true }); draw(r); showPassword(r); } catch (e) { err.show(e); }
        } }, 'New password'),
        h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => {
          if (!(await confirmBox('Turn off SFTP?', 'Nobody can sign in over SFTP for this site until it\'s turned on again. Its SSH keys are removed.', 'Turn off', true))) return;
          try { draw(await api('DELETE', `/api/sites/${site.id}/sftp`)); toast('SFTP turned off'); } catch (e) { err.show(e); }
        } }, 'Turn off')) : null,
      manage ? h('details', {}, h('summary', {}, 'Sign in with an SSH key instead'),
        field('Public key', key, 'Paste the contents of your .pub file. Keys are safer than passwords.'),
        h('button', { onclick: async () => {
          err.show(null);
          try { draw(await api('POST', `/api/sites/${site.id}/sftp`, { key: key.value.trim() })); toast('Key added'); } catch (e) { err.show(e); }
        } }, 'Add key')) : null);
  };
  api('GET', `/api/sites/${site.id}/sftp`).then(draw).catch(() => card.remove());
  return card;
}

// shareCard shows a site's temporary public link, loading after the page.
function shareCard(site, manage) {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Share link'));
  const body = h('div', {}, h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Checking...'));
  card.append(body);
  const err = errorBox();
  const draw = (sh) => {
    if (!sh.available) {
      if (!admin) { card.remove(); return; }
      body.replaceChildren(h('p', { class: 'small' }, 'To make a temporary public link to this site, install Cloudflare Tunnel on the ', h('a', { href: '#/remote' }, 'Remote access'), ' page.'));
      return;
    }
    if (sh.url) {
      body.replaceChildren(h('div', { class: 'row', style: 'align-items:flex-start;gap:1.2rem' },
        h('img', { class: 'qr', src: sh.qr, alt: 'QR code for the share link' }),
        h('div', { style: 'flex:1;min-width:14rem' },
          h('p', {}, h('a', { href: sh.url, target: '_blank', rel: 'noopener noreferrer', class: 'mono' }, sh.url), ' ', copyButton(sh.url)),
          h('p', { class: 'small muted' }, 'Anyone with this link can open the site until you stop sharing, or for 24 hours. On a phone, scan the code.'),
          manage ? h('button', { onclick: async () => { try { draw(await api('DELETE', `/api/sites/${site.id}/share`)); toast('Stopped sharing'); } catch (e) { err.show(e); } } }, 'Stop sharing') : null)), err);
      return;
    }
    if (!manage) { card.remove(); return; }
    body.replaceChildren(h('p', { class: 'small' }, 'Make a temporary public address for this site, to show someone, even if this server is at home behind a router. No account needed.'),
      h('p', { class: 'small muted' }, 'Apps that send visitors to their own address, such as WordPress, may jump to the real domain instead.'),
      h('button', { class: 'primary', onclick: async () => { err.show(null); try { draw(await api('POST', `/api/sites/${site.id}/share`, {})); } catch (e) { err.show(e); } } }, 'Make a share link'), err);
  };
  api('GET', `/api/sites/${site.id}/share`).then(draw).catch(() => card.remove());
  return card;
}

// outsideBox asks an outside service whether the open ports can be reached
// from the internet: a cloud firewall or a home router can still block them.
function outsideBox(status) {
  const box = h('div', { style: 'margin-top:.8rem' });
  const err = errorBox();
  const run = async () => {
    btn.disabled = true; err.show(null);
    res.replaceChildren(h('p', { class: 'small muted' }, h('span', { class: 'spinner' }), ' Asking three places on the internet to connect...'));
    try {
      const r = await api('POST', '/api/firewall/outside', {});
      const blocked = r.ports.filter((x) => !x.limited && x.tried && !x.reached);
      res.replaceChildren(h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Port'), h('th', {}, 'For'), h('th', {}, `From the internet, to ${r.ip}`))),
        h('tbody', {}, r.ports.map((x) => h('tr', {}, h('td', { class: 'mono' }, x.port), h('td', {}, x.what),
          h('td', {}, x.limited ? h('span', { class: 'badge' }, 'Closed on purpose (who can reach the panel)')
            : !x.tried ? h('span', { class: 'badge warn', title: (x.errors || []).join('; ') }, 'Couldn\'t tell')
            : x.reached ? h('span', { class: 'badge good' }, x.reached === x.tried ? 'Reachable' : `Reachable from ${x.reached} of ${x.tried}`)
            : h('span', { class: 'badge bad', title: (x.errors || []).join('; ') }, 'Not reachable')))))),
        blocked.length ? h('div', { class: 'notice warn small' }, h('b', {}, 'Something outside this server blocks ' + blocked.map((x) => x.port).join(', ') + '. '),
          status && status.cloud ? `Open them in ${status.cloud.firewall} at ${status.cloud.name}.`
            : 'If the server is at home, your router must forward these ports to it, or use Cloudflare Tunnel (Remote access) instead. On a cloud server, open them in the provider\'s firewall too.') : null,
        h('p', { class: 'small muted' }, `Checked by ${r.by} just now.`));
    } catch (e) { err.show(e); res.replaceChildren(); }
    btn.disabled = false;
  };
  const btn = h('button', { onclick: run }, 'Check from the internet');
  const res = h('div');
  box.append(h('div', { class: 'spread' }, h('span', { class: 'small muted' }, 'Asks check-host.net, a free outside service, to connect to each open TCP port. It learns this server\'s address.'), btn), res, err);
  return box;
}

// cloudNote reminds people that their cloud provider has a firewall too.
function cloudNote(status) {
  const c = status && status.cloud;
  return c ? h('div', { class: 'notice warn' }, h('strong', {}, `This server runs on ${c.name}, which has a firewall of its own. `),
    `Open the same ports in ${c.firewall} too, or visitors (and you) can't reach them.`) : null;
}

// ---------------------------------------------------------------- doctor and activity

// checkList draws Doctor-style findings, worst first.
function checkList(checks) {
  const order = { bad: 0, warn: 1, info: 2, ok: 3 };
  const badge = { bad: ['bad', 'Fix'], warn: ['warn', 'Check'], info: ['', 'Note'], ok: ['good', 'OK'] };
  return checks.slice().sort((a, b) => order[a.level] - order[b.level]).map((c) => h('div', { class: 'finding' },
    h('div', {}, h('strong', {}, c.title), c.detail ? h('div', { class: 'small muted' }, c.detail) : null, c.fix && c.level !== 'ok' ? h('div', { class: 'small' }, c.fix) : null),
    h('span', { class: `badge ${badge[c.level][0]}` }, badge[c.level][1])));
}

// alertsCard: where Doctor's findings go, when they turn bad and when
// they're fixed.
const ALERT_KINDS = {
  email: { title: 'Email', placeholder: 'you@example.com', hint: 'Sent through this server\'s own email, or the SMTP server below.' },
  discord: { title: 'Discord', placeholder: 'https://discord.com/api/webhooks/…', hint: 'In the channel\'s settings: Integrations, Webhooks, New Webhook, Copy Webhook URL.' },
  slack: { title: 'Slack', placeholder: 'https://hooks.slack.com/services/…', hint: 'An Incoming Webhook from your Slack app\'s settings.' },
  telegram: { title: 'Telegram', placeholder: '123456789:AA…', hint: 'A bot token from @BotFather, and the chat to send to (add the bot to it first).' },
  ntfy: { title: 'ntfy', placeholder: 'https://ntfy.sh/a-long-random-topic', hint: 'A topic to subscribe to in the ntfy app. Anyone who knows its name can read it: make it long and random, or use your own ntfy server.' },
  webhook: { title: 'Webhook', placeholder: 'https://example.com/alerts', hint: 'Gets a JSON POST: subject, text, problems and fixed.' },
};
function alertsCard() {
  const card = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Alerts'));
  const err = errorBox();
  const draw = (a) => {
    const kind = h('select', { 'aria-label': 'Where alerts go' }, Object.entries(ALERT_KINDS).map(([k, v]) => h('option', { value: k }, v.title)));
    const target = h('input', { type: 'text', placeholder: ALERT_KINDS.email.placeholder, autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Address' });
    const chat = h('input', { type: 'text', placeholder: '-1001234567890 or @channel', autocapitalize: 'off', spellcheck: 'false', 'aria-label': 'Telegram chat' });
    const chatField = field('Chat', chat);
    const targetField = field('Address', target);
    const hint = h('div', { class: 'hint' }, ALERT_KINDS.email.hint);
    const sync = () => { const k = ALERT_KINDS[kind.value]; target.placeholder = k.placeholder; hint.textContent = k.hint; chatField.hidden = kind.value !== 'telegram';
      const lab = targetField.querySelector('label'); if (lab) lab.textContent = { email: 'Email address', telegram: 'Bot token', ntfy: 'Topic address' }[kind.value] || 'Webhook address'; };
    kind.addEventListener('change', sync); sync();
    const act = (fn) => async () => { err.show(null); try { draw(await fn()); } catch (e) { err.show(e); } };
    const warnings = h('input', { type: 'checkbox', checked: !!a.warnings });
    warnings.addEventListener('change', act(() => api('PUT', '/api/alerts', { warnings: warnings.checked })));
    const sm = a.smtp || {};
    const own = h('input', { type: 'radio', name: 'alert-smtp', checked: !a.smtp });
    const other = h('input', { type: 'radio', name: 'alert-smtp', checked: !!a.smtp });
    const host = h('input', { type: 'text', value: sm.host || '', placeholder: 'smtp.example.com', autocapitalize: 'off', spellcheck: 'false' });
    const port = h('input', { type: 'number', value: sm.port || 587, style: 'max-width:8rem' });
    const user = h('input', { type: 'text', value: sm.username || '', autocapitalize: 'off', spellcheck: 'false', autocomplete: 'off' });
    const pass = h('input', { type: 'password', placeholder: sm.password ? '(saved; leave empty to keep it)' : '', autocomplete: 'new-password' });
    const from = h('input', { type: 'text', value: sm.from || '', placeholder: 'Server <alerts@example.com>' });
    const smtpBox = h('div', { hidden: !a.smtp }, field('Mail server', host), field('Port', port, '587 with STARTTLS, or 465.'), field('Username', user), field('Password', pass), field('From', from));
    [own, other].forEach((x) => x.addEventListener('change', () => { smtpBox.hidden = !other.checked; }));
    const fmt = (t) => t ? new Date(t).toLocaleString() : '';
    card.replaceChildren(h('h2', { style: 'margin-top:0' }, 'Alerts'),
      h('p', {}, 'A message when Doctor finds a problem on this server, and again when it\'s fixed: a site that doesn\'t answer, a service that stopped, a backup that failed, a certificate about to run out, a disk filling up. Doctor looks every five minutes; a problem is sent once it\'s been seen twice in a row, so a blip wakes no one.'),
      (a.open || []).length ? h('div', { class: 'notice warn small' }, 'Open now: ', a.open.map((o) => o.title).join('; ')) : null,
      a.channels.length ? h('table', {}, h('tbody', {}, a.channels.map((c) => h('tr', {},
        h('td', {}, h('strong', {}, c.title)), h('td', { class: 'mono small' }, c.target),
        h('td', { class: 'small' }, c.lastErr ? h('span', { class: 'badge bad', title: c.lastErr }, 'Last one failed') : c.lastOk ? h('span', { class: 'muted' }, 'Last sent ' + fmt(c.lastOk)) : h('span', { class: 'muted' }, 'Nothing sent yet')),
        h('td', {}, h('button', { class: 'link', style: 'color:var(--bad)', onclick: act(() => api('DELETE', `/api/alerts/channels/${c.id}`)) }, 'Remove')))))) : h('p', { class: 'muted small' }, 'No alerts yet: add where they go.'),
      a.channels.some((c) => c.lastErr) ? h('div', { class: 'notice bad small' }, a.channels.filter((c) => c.lastErr).map((c) => `${c.title}: ${c.lastErr}`).join(' · ')) : null,
      h('details', { open: !a.channels.length }, h('summary', {}, 'Add where alerts go'),
        h('form', { onsubmit: (e) => { e.preventDefault(); act(() => api('POST', '/api/alerts/channels', { kind: kind.value, target: target.value, chatId: chat.value }))(); } },
          field('Send to', kind), targetField, hint, chatField,
          h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Add')))),
      h('label', { class: 'check' }, warnings, h('span', {}, 'Warnings too', h('div', { class: 'hint' }, 'Such as memory nearly used up or a Cloudflare Tunnel that isn\'t connected, not only problems.'))),
      a.channels.some((c) => c.kind === 'email') ? h('details', {}, h('summary', {}, 'How alert emails are sent'),
        h('label', { class: 'check' }, own, h('span', {}, 'Through this server\'s own email', h('div', { class: 'hint' }, 'Needs Email installed. Mail from a new server often lands in spam at first.'))),
        h('label', { class: 'check' }, other, h('span', {}, 'Through an SMTP server', h('div', { class: 'hint' }, 'Your mail provider\'s, or a sending service\'s. Arrives more reliably.'))),
        smtpBox,
        h('div', { class: 'actions' }, h('button', { onclick: act(() => api('PUT', '/api/alerts', { smtp: own.checked ? { own: true } : { host: host.value, port: +port.value, username: user.value, password: pass.value, from: from.value } })) }, 'Save'))) : null,
      err,
      a.channels.length ? h('div', { class: 'actions', style: 'justify-content:flex-start' },
        h('button', { onclick: async () => { err.show(null); try { const r = await api('POST', '/api/alerts/test', {}); toast(r.failed ? `${r.sent} sent, ${r.failed} failed` : 'Test sent'); draw(r); } catch (e) { err.show(e); } } }, 'Send a test'),
        h('button', { onclick: async () => { err.show(null); try { const r = await api('POST', '/api/alerts/check', {}); toast(r.problems || r.fixed ? `Sent: ${r.problems} new, ${r.fixed} fixed` : 'Nothing new to send'); draw(r); } catch (e) { err.show(e); } } }, 'Check now')) : null,
      (a.log || []).length ? h('details', {}, h('summary', {}, 'Recent alerts'),
        h('table', {}, h('tbody', {}, a.log.slice(0, 15).map((ev) => h('tr', {}, h('td', { class: 'small nw' }, fmt(ev.at)),
          h('td', { class: 'small' }, ev.test ? 'A test' : [...(ev.problems || []).map((p) => 'Problem: ' + p), ...(ev.fixed || []).map((f) => 'Fixed: ' + f)].join('; ')),
          h('td', { class: 'small' }, ev.failed ? h('span', { class: 'badge bad' }, `${ev.sent} sent, ${ev.failed} failed`) : h('span', { class: 'muted' }, `${ev.sent} sent`))))))) : null);
  };
  card.append(h('p', { class: 'muted small' }, h('span', { class: 'spinner' }), ' Loading...'));
  api('GET', '/api/alerts').then(draw).catch((e) => card.append(h('div', { class: 'notice bad' }, e.message)));
  return card;
}

async function doctorView() {
  const checks = await api('GET', '/api/doctor');
  const mailBody = h('div', {}, h('p', { class: 'small' }, 'Can this server send email that arrives, such as WordPress password resets and contact forms? This check asks a few outside services: OpenDNS (for this server\'s public address), Gmail\'s mail server and three spam blocklists.'),
    h('button', { onclick: async () => {
      try { mailBody.replaceChildren(...checkList(await api('POST', '/api/doctor/mail', {}))); } catch (e) { mailBody.append(h('div', { class: 'notice bad' }, e.message)); }
    } }, 'Check email sending'));
  return h('div', {}, pageTop('Doctor', 'A check-up of this server, with the fix for each problem.', h('button', { onclick: () => render() }, 'Check again')),
    h('div', { class: 'card' }, checkList(checks)),
    usageCard(),
    alertsCard(),
    h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Email'), mailBody));
}

// What each logged action means, in plain words (internal/web/actions_test.go
// checks that none is missing).
const actionNames = {
  'backup.plan': 'Changed a backup schedule', 'backup.restore': 'Restored a backup', 'backup.run': 'Backed up',
  'db.create': 'Created a database', 'db.drop': 'Deleted a database', 'db.password': 'Made a new database password',
  denied: 'Was refused', 'firewall.set': 'Changed the firewall', 'firewall.panel': 'Changed who can reach the panel', 'firewall.keep': 'Kept ports the old firewall allowed', 'update.install': 'Updated Project OWN', 'update.undone': "Undid an update that didn't work", 'update.undone.dismiss': 'Hid the note about an undone update', 'security.unban': 'Unbanned an address', 'app.install': 'Installed an app', 'app.update': 'Updated an app', 'app.remove': 'Removed an app', 'phpapp.install': 'Installed a PHP app', 'phpapp.update': 'Updated a PHP app', 'runtime.update': 'Updated a language version', 'sftp.set': 'Changed SFTP', 'sftp.off': 'Turned off SFTP', 'deploy.set': 'Connected a Git repository', 'deploy.remove': 'Disconnected a Git repository', 'deploy.run': 'Deployed', 'deploy.rollback': 'Rolled back a deploy', 'deploy.hook': 'Refused a webhook', 'update.settings': 'Changed update checks', login: 'Signed in',
  'remote.tailscale.connect': 'Connected to Tailscale', 'remote.tailscale.disconnect': 'Disconnected from Tailscale',
  'remote.tunnel.set': 'Set up a Cloudflare Tunnel', 'remote.tunnel.remove': 'Turned off the Cloudflare Tunnel',
  'site.share.start': 'Made a share link', 'site.share.stop': 'Stopped a share link',
  'pkg.install': 'Installed', 'pkg.remove': 'Removed',
  'setup.begin': 'Started setup', 'setup.finish': 'Finished setup', 'setup.owner': 'Created the owner account', 'setup.preset': 'Picked a starting set',
  'site.create': 'Added a site', 'site.delete': 'Moved a site to the bin', 'site.purge': 'Deleted a site for good',
  'site.restore': 'Brought a site back from the bin', 'site.update': 'Changed a site',
  'ssl.issue': 'Got a certificate', 'ssl.renew': 'Renewed a certificate',
  'token.create': 'Made an API token', 'token.delete': 'Deleted an API token',
  'user.create': 'Added a person', 'user.delete': 'Removed a person', 'user.password': 'Changed a password',
  'user.totp': 'Set up two-factor sign-in', 'user.update': 'Changed a person',
  'user.reset': 'Set a new password with a reset link', 'user.resetlink': 'Made a password reset link', 'desktop.link': 'Opened the panel from the desktop app',
  'alerts.channel.add': 'Added where alerts go', 'alerts.channel.remove': 'Removed where alerts go', 'alerts.sent': 'Sent an alert', 'alerts.settings': 'Changed when alerts are sent', 'alerts.test': 'Sent a test alert',
  'app.backup': 'Backed up an app', 'app.backup-plan': "Changed an app's backup schedule", 'app.restore': 'Restored an app', 'app.command': 'Sent a command to a game server',
  'app.start': "Changed how a site's app starts", 'app.restart': "Restarted a site's app", 'app.stop': "Stopped a site's app", 'app.env': "Changed a site's app settings",
  'backup.kit': 'Downloaded the recovery kit', 'backup.recover': 'Recovered from offsite backups',
  'offsite.connect': 'Set up offsite backups', 'offsite.copy': 'Copied backups offsite', 'offsite.remove': 'Turned off offsite backups',
  'balancer.check': 'Tried out a load balancer', 'balancer.update': 'Changed a load balancer',
  'db.export': 'Downloaded a database', 'db.import': 'Loaded a dump into a database', 'deploy.file': 'Changed a file deploys keep',
  'firewall.outside': 'Checked the ports from the internet',
  'import.upload': 'Uploaded a backup to import', 'import.site': 'Imported a site', 'import.database': 'Imported a database', 'import.mailbox': 'Imported a mailbox',
  'mail.domain.enable': 'Turned on email for a domain', 'mail.domain.disable': 'Turned off email for a domain', 'mail.settings': 'Changed email settings',
  'mail.mailbox.add': 'Added a mailbox', 'mail.mailbox.change': 'Changed a mailbox', 'mail.mailbox.delete': 'Deleted a mailbox', 'mail.alias.add': 'Added an email forward', 'mail.alias.delete': 'Removed an email forward',
  'security.audit': 'Ran the security check-up', 'security.scan': 'Scanned for malware', 'security.settings': 'Changed security settings',
  'site.limits': "Changed a site's limits", 'site.optimize': "Changed a site's tune-ups", 'site.preview': "Changed a site's preview address", 'settings.preview': 'Changed the domain preview addresses are under',
  'staging.make': 'Made a staging copy', 'staging.push': 'Pushed a staging copy to its live site',
  'syslog.set': 'Set up log forwarding', 'syslog.off': 'Turned off log forwarding',
  'task.add': 'Added a scheduled task', 'task.update': 'Changed a scheduled task', 'task.delete': 'Deleted a scheduled task', 'task.run': 'Ran a scheduled task now',
  'web.switch': 'Switched the web server', 'wordpress.healurl': "Corrected a WordPress site's address",
};

async function activityView() {
  const items = await api('GET', '/api/audit');
  return h('div', {}, pageTop('Activity', 'Who did what, and when. This log is only ever added to.'),
    h('div', { class: 'card' }, items.length === 0 ? h('div', { class: 'empty' }, 'Nothing yet.') : h('table', {},
      h('thead', {}, h('tr', {}, h('th', {}, 'When'), h('th', {}, 'Who'), h('th', {}, 'What'), h('th', {}, ''))),
      h('tbody', {}, items.map((e) => h('tr', {}, h('td', { class: 'small nw' }, fmtDate(e.time)), h('td', {}, e.actor, h('div', { class: 'small muted' }, e.via, e.ip ? ` · ${e.ip}` : '')),
        h('td', {}, e.action === 'login' && !e.ok ? 'Tried to sign in' : actionNames[e.action] || e.action, e.target ? h('div', { class: 'small muted' }, e.target) : null,
          !e.ok && e.detail ? h('div', { class: 'small', style: 'color:var(--bad)' }, e.detail) : null),
        h('td', {}, e.ok ? h('span', { class: 'badge good' }, 'OK') : h('span', { class: 'badge bad' }, e.action === 'denied' ? 'Refused' : 'Failed'))))))));
}

// ---------------------------------------------------------------- people and tokens

function levelPicker(sites, current) {
  const sel = {};
  const rows = sites.map((s) => {
    const select = h('select', { style: 'max-width:9rem' }, ['none', 'view', 'deploy', 'manage'].map((l) => h('option', { value: l, selected: (current[s.id] || 'none') === l ? 'selected' : null }, l === 'none' ? 'No access' : l[0].toUpperCase() + l.slice(1))));
    sel[s.id] = select;
    return h('tr', {}, h('td', {}, s.domain), h('td', {}, select));
  });
  const el = sites.length ? h('table', {}, h('tbody', {}, rows)) : h('p', { class: 'muted small' }, 'Add a site first.');
  el.value = () => Object.fromEntries(Object.entries(sel).map(([id, s]) => [id, s.value]).filter(([, v]) => v !== 'none'));
  return el;
}

async function peopleView() {
  const [users, sites] = await Promise.all([api('GET', '/api/users'), api('GET', '/api/sites')]);
  const err = errorBox();
  const userDialog = (u) => {
    const name = h('input', { type: 'text', value: u ? u.username : '', disabled: !!u });
    const pass = h('input', { type: 'password', autocomplete: 'new-password', placeholder: u ? 'leave empty to keep' : '' });
    const role = h('select', {}, [['member', 'Member: only the sites you choose'], ['admin', 'Admin: everything except owners'], ['owner', 'Owner: everything']].map(([v, t]) =>
      h('option', { value: v, selected: (u ? u.role : 'member') === v ? 'selected' : null }, t)));
    const levels = levelPicker(sites, (u && u.sites) || {});
    const levelBox = h('div', {}, h('label', {}, 'Access to sites'), h('p', { class: 'hint' }, 'Manage: all settings. Deploy: files, backups and restarts. View: status only.'), levels);
    const sync = () => { levelBox.hidden = role.value !== 'member'; };
    role.onchange = sync; sync();
    const e2 = errorBox();
    const close = modal([h('h2', {}, u ? `Edit ${u.username}` : 'Add a person'),
      field('Username', name), field(u ? 'New password' : 'Password', pass, u ? null : 'They can change it after signing in. Owners and admins set up two-factor sign-in at first sign-in.'),
      field('Role', role), levelBox, e2,
      h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'), h('button', { class: 'primary', onclick: async () => {
        try {
          if (u) {
            const body = { role: role.value, sites: levels.value() };
            if (pass.value) body.password = pass.value;
            await api('PATCH', `/api/users/${u.id}`, body);
          } else await api('POST', '/api/users', { username: name.value, password: pass.value, role: role.value, sites: levels.value() });
          close(); render();
        } catch (e) { e2.show(e); }
      } }, 'Save'))]);
  };
  return h('div', {}, pageTop('People', 'Everyone has their own sign-in. Members only see the sites you give them.', h('button', { class: 'primary', onclick: () => userDialog(null) }, 'Add a person')),
    err, h('div', { class: 'card' }, h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Name'), h('th', {}, 'Role'), h('th', {}, 'Two-factor'), h('th', {}, ''))),
      h('tbody', {}, users.map((u) => h('tr', {}, h('td', {}, u.username, u.disabled ? h('span', { class: 'badge bad', style: 'margin-left:.4rem' }, 'disabled') : null),
        h('td', {}, u.role, u.role === 'member' ? h('div', { class: 'small muted' }, plural(Object.keys(u.sites || {}).length, 'site')) : null),
        h('td', {}, u.totpEnabled ? h('span', { class: 'badge good' }, 'On') : h('span', { class: 'badge warn' }, 'Off')),
        h('td', {}, h('button', { class: 'link', onclick: () => userDialog(u) }, 'Edit'),
          u.id !== state.me.id ? h('button', { class: 'link', onclick: async () => { try { await api('PATCH', `/api/users/${u.id}`, { disabled: !u.disabled }); render(); } catch (e) { err.show(e); } } }, u.disabled ? 'Enable' : 'Disable') : null,
          u.id !== state.me.id ? h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => { if (await confirmBox(`Remove ${u.username}?`, 'They are signed out everywhere and their API tokens stop working.', 'Remove', true)) { try { await api('DELETE', `/api/users/${u.id}`); render(); } catch (e) { err.show(e); } } } }, 'Remove') : null)))))));
}

async function tokensView() {
  const [tokens, sites] = await Promise.all([api('GET', '/api/tokens'), api('GET', '/api/sites')]);
  const err = errorBox();
  const name = h('input', { type: 'text', placeholder: 'GitHub deploy' });
  const scope = h('select', {}, h('option', { value: 'all' }, 'Same access as me'), h('option', { value: 'some' }, 'Only chosen sites'));
  const levels = levelPicker(sites.filter((s) => s.level), {});
  const levelBox = h('div', { hidden: true }, levels);
  scope.onchange = () => { levelBox.hidden = scope.value !== 'some'; };
  const days = h('select', {}, [['30', '30 days'], ['90', '90 days'], ['365', '1 year'], ['0', 'Never']].map(([v, t]) => h('option', { value: v, selected: v === '90' ? 'selected' : null }, t)));
  const readOnly = h('input', { type: 'checkbox' });
  const form = h('details', { class: 'card' }, h('summary', {}, 'Make a token'), h('form', { onsubmit: async (e) => {
    e.preventDefault();
    try {
      const body = { name: name.value, expiresDays: +days.value, readOnly: readOnly.checked };
      if (scope.value === 'some') body.sites = levels.value();
      const r = await api('POST', '/api/tokens', body);
      const close = modal([h('h2', {}, 'Your new token'), h('p', {}, r.note), h('div', { class: 'secret' }, r.token), h('div', { class: 'actions' }, copyButton(r.token),
        h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))], { canClose: () => false });
    } catch (e2) { err.show(e2); }
  } }, field('Name', name, 'What it\'s for, so you recognise it later.'), field('Access', scope, 'A token never has more access than you.'), levelBox,
  h('label', { class: 'check' }, readOnly, h('span', {}, 'Read-only: it can look at everything it can reach, but not change anything')),
  field('Expires after', days), err,
  h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Make token'))));
  return h('div', {}, pageTop('API tokens', 'For scripts, CI and other tools. Send it as: Authorization: Bearer <token>'), form, aiCard(),
    h('div', { class: 'card' }, tokens.length === 0 ? h('div', { class: 'empty' }, 'No tokens yet.') : h('table', {},
      h('thead', {}, h('tr', {}, h('th', {}, 'Name'), h('th', {}, 'Access'), h('th', {}, 'Last used'), h('th', {}, ''))),
      h('tbody', {}, tokens.map((t) => h('tr', {}, h('td', {}, t.name, h('div', { class: 'small muted' }, t.user)),
        h('td', { class: 'small' }, t.sites ? plural(Object.keys(t.sites).length, 'site') : 'Same as its owner', t.readOnly ? [' ', h('span', { class: 'badge' }, 'read-only')] : null,
          t.expiresAt ? h('div', { class: 'muted' }, 'expires ' + fmtDate(t.expiresAt)) : null),
        h('td', { class: 'small' }, ago(t.lastUsed)),
        h('td', {}, h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => { if (await confirmBox(`Revoke ${t.name}?`, 'Anything using it stops working at once.', 'Revoke', true)) { try { await api('DELETE', `/api/tokens/${t.id}`); render(); } catch (e) { err.show(e); } } } }, 'Revoke'))))))));
}

async function accountView() {
  const err = errorBox();
  const cur = h('input', { type: 'password', autocomplete: 'current-password' });
  const neu = h('input', { type: 'password', autocomplete: 'new-password' });
  return h('div', {}, pageTop('Your account', `${state.me.username} · ${state.me.role}`),
    h('form', { class: 'card', onsubmit: async (e) => {
      e.preventDefault();
      try { await api('POST', '/api/me/password', { current: cur.value, new: neu.value }); toast('Password changed. Please sign in again.'); state.me = null; render(); } catch (e2) { err.show(e2); }
    } }, h('h2', { style: 'margin-top:0' }, 'Change password'), field('Current password', cur), field('New password', neu, 'At least 12 characters.'), err,
    h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Change'))),
    h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Two-factor sign-in'),
      state.me.totpEnabled ? h('p', {}, h('span', { class: 'badge good' }, 'On'), ' Your account asks for a code from your authenticator app.')
        : h('div', {}, h('p', {}, 'Add a second step to signing in.'), h('button', { class: 'primary', onclick: () => { document.getElementById('app').replaceChildren(totpEnroll(false)); } }, 'Turn on'))),
    h('p', { class: 'small muted' }, `Project OWN ${state.me.version || ''}`));
}

boot();
