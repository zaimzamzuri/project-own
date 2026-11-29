// Project OWN panel. Plain JavaScript, no outside libraries.
// All text goes into the page with textContent (never innerHTML), so names
// typed by users can't inject markup.
'use strict';

const state = { me: null, csrf: '', status: null };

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
  return el;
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

const fmtMB = (mb) => mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${mb} MB`;
const fmtDate = (s) => s ? new Date(s).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' }) : '';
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

function copyButton(text) {
  return h('button', { onclick: async () => { try { await navigator.clipboard.writeText(text); toast('Copied'); } catch (_) { toast('Select the text and copy it'); } } }, 'Copy');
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
  if (!state.status.hasOwner) { app.replaceChildren(setupWizard(r.name === 'setup' ? r.arg : '')); return; }
  if (!state.me) { app.replaceChildren(loginView()); return; }
  if (state.me.needTotpSetup) { app.replaceChildren(totpEnroll(true)); return; }
  if (!state.me.setupDone && state.me.role === 'owner') { app.replaceChildren(await setupContinue()); return; }
  app.replaceChildren(await shell(r));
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
      (memTotal ? ` (this server has ${fmtMB(memTotal)})` : '') : 'Uses almost nothing until you add packages',
  })), pick, (v) => { pick = v; });
  const next = h('button', { class: 'primary', onclick: async () => {
    next.disabled = true; err.show(null);
    try {
      const r = await api('POST', '/api/setup/preset', { preset: pick });
      if (r.job) await runJob(r.job, 'Installing what this server needs');
      box.replaceChildren(firewallStep());
    } catch (e) { err.show(e); next.disabled = false; }
  } }, 'Install and continue');
  box.append(h('div', { class: 'card' }, stepsBar(4, 4), h('h1', {}, 'What will this server do?'),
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
      body.replaceChildren(h('div', { class: 'notice good' }, 'The firewall is on. Open to the internet: ', describePorts(r.firewall.ports), '.'));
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
  box.append(h('div', { class: 'card' }, h('div', { class: 'brand' }, h('img', { src: '/icon.svg', alt: '' }), 'Project OWN'),
    h('h1', {}, 'Sign in'), form));
  setTimeout(() => user.focus(), 0);
  return box;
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

const NAV = [
  ['', 'Dashboard'], ['sites', 'Sites'], ['databases', 'Databases'], ['sep'],
  ['packages', 'Packages', true], ['firewall', 'Firewall', true], ['doctor', 'Doctor', true], ['sep'],
  ['people', 'People', true], ['tokens', 'API tokens'], ['activity', 'Activity', true], ['account', 'Your account'],
];

async function shell(r) {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  // Drop admin-only links, then any divider left with nothing after it.
  const items = NAV.filter((n) => !n[2] || admin).filter((n, i, all) => n[0] !== 'sep' || (all[i + 1] && all[i + 1][0] !== 'sep'));
  const nav = h('nav', { class: 'nav', 'aria-label': 'Main' }, items.map((n) => n[0] === 'sep'
    ? h('div', { class: 'sep' })
    : h('a', { href: '#/' + n[0], class: (r.name === n[0] || (n[0] === 'sites' && (r.name === 'site' || r.name === 'add-site' || r.name === 'bin'))) ? 'active' : '' }, n[1])));
  const out = h('button', { class: 'link', onclick: async () => { await api('POST', '/api/logout', {}).catch(() => {}); state.me = null; render(); } }, 'Sign out');
  const side = h('aside', { class: 'side' }, h('div', { class: 'brand' }, h('img', { src: '/icon.svg', alt: '' }), 'Project OWN'), nav,
    h('div', { class: 'sep' }), h('div', { class: 'small muted', style: 'padding:.3rem .65rem' }, state.me.username, ' · ', state.me.role, h('br'), out));
  const main = h('main', { class: 'main' }, h('p', {}, h('span', { class: 'spinner' })));
  const views = { '': dashboard, sites: sitesView, site: siteView, 'add-site': addSiteWizard, bin: binView, databases: databasesView,
    packages: packagesView, firewall: firewallView, doctor: doctorView, people: peopleView, tokens: tokensView, activity: activityView, account: accountView };
  const view = views[r.name] || dashboard;
  view(r.arg).then((el) => main.replaceChildren(el)).catch((e) => main.replaceChildren(h('div', { class: 'notice bad' }, e.message)));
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
  const problems = checks.filter((c) => c.level !== 'ok');
  const memUsed = sys.memTotalMb - sys.memAvailMb, diskUsed = sys.diskTotalMb - sys.diskFreeMb;
  const attention = h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Needs attention'),
    problems.length === 0 ? h('p', {}, h('span', { class: 'badge good' }, 'All good'), ' Nothing needs your attention right now.')
      : problems.slice(0, 6).map((c) => h('div', { class: `notice ${c.level}` }, h('strong', {}, c.title), c.fix ? h('div', { class: 'small' }, c.fix) : null)),
    problems.length > 6 ? h('a', { href: '#/doctor' }, `See all ${problems.length}`) : null);
  return h('div', {}, pageTop('Dashboard', `${sys.hostname || 'This server'} · ${sys.os || ''}`,
    admin ? h('a', { class: 'btn', href: '#/add-site' }, 'Add a site') : null),
  admin ? attention : null,
  h('div', { class: 'grid' },
    h('div', { class: 'card' }, h('div', { class: 'spread' }, h('strong', {}, 'Memory'), h('span', { class: 'muted small' }, `${fmtMB(memUsed)} of ${fmtMB(sys.memTotalMb)}`)), meter(memUsed, sys.memTotalMb, 'Memory used')),
    h('div', { class: 'card' }, h('div', { class: 'spread' }, h('strong', {}, 'Disk'), h('span', { class: 'muted small' }, `${fmtMB(diskUsed)} of ${fmtMB(sys.diskTotalMb)}`)), meter(diskUsed, sys.diskTotalMb, 'Disk used')),
    h('div', { class: 'card' }, h('strong', {}, 'Sites'), h('p', { style: 'font-size:1.6rem;margin:.2rem 0' }, sites.length), h('a', { href: '#/sites' }, 'Open sites'))),
  sites.length === 0 && admin ? h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Next: add your first site'),
    h('p', {}, 'A site is a domain such as shop.example.com with its own folder, PHP version and database.'),
    h('a', { class: 'btn', href: '#/add-site' }, 'Add a site')) : null);
}

// ---------------------------------------------------------------- sites

async function sitesView() {
  const admin = state.me.role === 'owner' || state.me.role === 'admin';
  const sites = await api('GET', '/api/sites');
  const table = sites.length === 0 ? h('div', { class: 'empty' }, 'No sites yet.')
    : h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Site'), h('th', {}, 'Type'), h('th', {}, 'Backups'), h('th', {}, 'Your access'))),
      h('tbody', {}, sites.map((s) => h('tr', {},
        h('td', {}, h('a', { href: `#/site/${s.id}` }, s.domain), s.aliases && s.aliases.length ? h('div', { class: 'small muted' }, s.aliases.join(', ')) : null),
        h('td', {}, s.kind === 'php' ? `PHP ${s.phpVersion}` : 'Static'),
        h('td', { class: 'small' }, s.plan ? `${s.plan.schedule}, last ${ago(s.plan.lastOk)}` : 'off'),
        h('td', {}, h('span', { class: 'badge accent' }, s.level))))));
  return h('div', {}, pageTop('Sites', 'Each site has its own folder, its own PHP and its own backups.',
    admin ? h('a', { class: 'btn', href: '#/bin' }, 'Bin') : null, admin ? h('a', { class: 'btn primary', href: '#/add-site' }, 'Add a site') : null),
  h('div', { class: 'card' }, table));
}

async function addSiteWizard() {
  const [pk] = await Promise.all([api('GET', '/api/packages').catch(() => ({ installed: {} }))]);
  const phpVersions = ['8.5', '8.4', '8.3', '8.2', '8.1'].filter((v) => phpReady(pk, v));
  const data = { domain: '', www: true, kind: 'php', phpVersion: phpVersions[0] || '8.4', database: true };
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
      const d = h('input', { type: 'text', placeholder: 'shop.example.com', value: data.domain, autocapitalize: 'off', spellcheck: 'false' });
      const www = h('input', { type: 'checkbox', checked: data.www });
      box.replaceChildren(stepsBar(1, total), h('h1', {}, 'Which domain?'),
        h('form', { onsubmit: (e) => { e.preventDefault(); data.domain = d.value.trim().toLowerCase(); data.www = www.checked;
          if (!/^[a-z0-9.-]+\.[a-z]{2,}$/.test(data.domain)) { err.show(new Error('Enter a domain such as shop.example.com')); return; }
          step = 2; draw(); } },
        field('Domain', d, 'You can add the site now and point the domain at this server later.'),
        h('label', { class: 'check' }, www, h('span', {}, 'Also answer on the www. version')), err, nav(false)));
      d.focus();
    } else if (step === 2) {
      box.replaceChildren(stepsBar(2, total), h('h1', {}, 'What kind of site?'),
        h('form', { onsubmit: (e) => { e.preventDefault(); step = data.kind === 'php' ? 3 : 4; draw(); } },
          choiceCards([
            { value: 'php', title: 'PHP site', text: 'WordPress, Laravel, or any PHP app.', recommended: true },
            { value: 'static', title: 'Static site', text: 'Plain HTML, or a built React, Vue or Astro site. No PHP.' },
          ], data.kind, (v) => { data.kind = v; }), nav(true)));
    } else if (step === 3) {
      const sel = h('select', {}, ['8.5', '8.4', '8.3', '8.2', '8.1'].map((v) => h('option', { value: v, selected: v === data.phpVersion ? 'selected' : null },
        `PHP ${v}${phpVersions.includes(v) ? '' : ' (not installed)'}`)));
      const db = h('input', { type: 'checkbox', checked: data.database });
      box.replaceChildren(stepsBar(3, total), h('h1', {}, 'PHP and database'),
        h('form', { onsubmit: (e) => { e.preventDefault();
          if (!phpVersions.includes(sel.value)) { err.show(new Error(`PHP ${sel.value} isn't installed yet. Pick another version, or install it from Packages first.`)); return; }
          data.phpVersion = sel.value; data.database = db.checked; step = 4; draw(); } },
          field('PHP version', sel, 'The newest is usually best. Each site can have its own version.'),
          h('label', { class: 'check' }, db, h('span', {}, 'Create a database for this site', h('div', { class: 'hint' }, 'WordPress and Laravel need one. Its password is shown once at the end.'))),
          err, nav(true)));
    } else {
      const rows = [['Domain', data.domain + (data.www ? ` (and www.${data.domain})` : '')], ['Type', data.kind === 'php' ? `PHP ${data.phpVersion}` : 'Static'],
        ['Database', data.kind === 'php' && data.database ? 'Yes, created for you' : 'No'], ['Backups', 'Daily, keeping the last 14']];
      box.replaceChildren(stepsBar(4, total), h('h1', {}, 'Ready to add'),
        h('table', {}, h('tbody', {}, rows.map(([k, v]) => h('tr', {}, h('th', {}, k), h('td', {}, v))))),
        h('form', { onsubmit: async (e) => {
          e.preventDefault();
          try {
            const r = await api('POST', '/api/sites', { domain: data.domain, www: data.www, kind: data.kind, phpVersion: data.kind === 'php' ? data.phpVersion : '', database: data.kind === 'php' && data.database });
            const res = await runJob(r.job, `Adding ${data.domain}`);
            showSiteCreated(data.domain, r.siteId, res);
          } catch (e2) { err.show(e2); }
        } }, err, nav(true, true, 'Add the site')));
    }
  };
  draw();
  return h('div', {}, box);
}

function showSiteCreated(domain, id, res) {
  const db = res && res.database;
  // Secrets are shown once: only the button closes this, not a stray click.
  const close = modal([h('h2', {}, `${domain} is ready`),
    h('p', {}, 'Upload your files to its public folder, or install an app. Then point the domain\'s DNS at this server.'),
    db ? h('div', {}, h('h3', {}, 'Database details'), h('p', { class: 'small' }, 'Save these now. The password won\'t be shown again.'),
      h('table', {}, h('tbody', {}, [['Database', db.name], ['User', db.user], ['Password', db.password], ['Host', db.host]].map(([k, v]) =>
        h('tr', {}, h('th', {}, k), h('td', {}, h('span', { class: 'mono' }, v), ' ', k === 'Password' ? copyButton(v) : null)))))) : null,
    h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { close(); location.hash = `#/site/${id}`; } }, 'Open the site'))], { canClose: () => !db });
}

async function siteView(id) {
  const site = await api('GET', `/api/sites/${id}`);
  const manage = site.level === 'manage', deploy = manage || site.level === 'deploy';
  const err = errorBox();
  const info = h('div', { class: 'card' }, h('table', {}, h('tbody', {},
    h('tr', {}, h('th', {}, 'Address'), h('td', {}, h('a', { href: `http://${site.domain}`, target: '_blank', rel: 'noopener noreferrer' }, site.domain), site.aliases && site.aliases.length ? ` (also ${site.aliases.join(', ')})` : '')),
    h('tr', {}, h('th', {}, 'Type'), h('td', {}, site.kind === 'php' ? `PHP ${site.phpVersion}` : 'Static site')),
    h('tr', {}, h('th', {}, 'Folder'), h('td', {}, h('span', { class: 'mono' }, `${site.root}/public`))),
    h('tr', {}, h('th', {}, 'Certificate'), h('td', {},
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
        h('td', {}, h('span', { class: 'badge' + (b.kind === 'safety' ? ' warn' : '') }, b.kind === 'safety' ? 'before a restore' : b.kind)),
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
  return h('div', {}, pageTop(site.domain, `Your access: ${site.level}`), err, info, phpBox, backups, danger);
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
    choiceCards([{ value: 'all', title: 'Everything', text: 'Files and databases.', recommended: true }, { value: 'files', title: 'Files only', text: 'The site\'s folder. Databases stay as they are now.' }, { value: 'database', title: 'Databases only', text: 'Databases. Files stay as they are now.' }], what, (v) => { what = v; }),
    err, h('div', { class: 'actions' }, h('button', { onclick: () => close() }, 'Cancel'),
      h('button', { class: 'primary', onclick: async () => {
        try {
          const r = await api('POST', `/api/sites/${site.id}/restore`, { snapshot: b.id, what });
          close();
          const res = await runJob(r.job, `Restoring ${site.domain}`);
          if (res && res.safetySnapshot) toast('Restored. To undo, restore the newest "before a restore" backup.');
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
  const showCreds = (r) => { const close = modal([h('h2', {}, 'Database details'), h('p', { class: 'small' }, r.note),
    h('table', {}, h('tbody', {}, [['Database', r.name], ['User', r.user], ['Password', r.password], ['Host', r.host || 'localhost']].filter(([, v]) => v).map(([k, v]) =>
      h('tr', {}, h('th', {}, k), h('td', {}, h('span', { class: 'mono' }, v), ' ', k === 'Password' ? copyButton(v) : null))))),
    h('div', { class: 'actions' }, h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))], { canClose: () => false }); };
  const manageable = sites.filter((s) => s.level === 'manage');
  const name = h('input', { type: 'text', placeholder: 'shop_db' });
  const siteSel = h('select', {}, h('option', { value: '' }, '(not tied to a site)'), manageable.map((s) => h('option', { value: s.id }, s.domain)));
  const add = h('details', { class: 'card' }, h('summary', {}, 'Create a database'),
    h('form', { onsubmit: async (e) => { e.preventDefault(); try { showCreds(await api('POST', '/api/databases', { name: name.value, siteId: siteSel.value })); } catch (e2) { err.show(e2); } } },
      field('Name', name, 'Lower-case letters, digits and underscores. A user with the same name is made for it.'), field('Belongs to', siteSel), err,
      h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Create'))));
  return h('div', {}, pageTop('Databases', 'MariaDB databases. Each has its own user that can only reach that database.'),
    manageable.length || state.me.role !== 'member' ? add : null,
    h('div', { class: 'card' }, dbs.length === 0 ? h('div', { class: 'empty' }, 'No databases yet.')
      : h('table', {}, h('thead', {}, h('tr', {}, h('th', {}, 'Name'), h('th', {}, 'Site'), h('th', {}, ''))),
        h('tbody', {}, dbs.map((d) => h('tr', {}, h('td', { class: 'mono' }, d.name), h('td', {}, d.site || '—'),
          h('td', {}, h('button', { class: 'link', onclick: async () => { if (await confirmBox('New password?', `The old password for ${d.name} stops working at once. Update your app's settings after.`, 'Make a new password')) { try { showCreds(await api('POST', `/api/databases/${d.name}/password`, {})); } catch (e) { toast(e.message); } } } }, 'New password'),
            h('button', { class: 'link', style: 'color:var(--bad)', onclick: async () => { if (await confirmBox(`Delete ${d.name}?`, 'All its data is deleted now. Take a backup of its site first if you might need it.', 'Delete', true)) { try { await api('DELETE', `/api/databases/${d.name}`); render(); } catch (e) { toast(e.message); } } } }, 'Delete'))))))));
}

// ---------------------------------------------------------------- packages

async function packagesView() {
  const pk = await api('GET', '/api/packages');
  const groups = { web: 'Web server', php: 'PHP', database: 'Databases', cache: 'Cache', backup: 'Backups' };
  const cards = Object.entries(groups).map(([g, title]) => {
    const list = pk.packages.filter((p) => p.group === g);
    return h('div', {}, h('h2', {}, title), h('div', { class: 'grid' }, list.map((p) => {
      const inst = !!pk.installed[p.name];
      const basic = !inst && !!(pk.partial && pk.partial[p.name]);
      return h('div', { class: 'card', style: 'margin:0' }, h('div', { class: 'spread' }, h('strong', {}, p.title),
        inst ? h('span', { class: 'badge good' }, 'Installed') : basic ? h('span', { class: 'badge warn' }, 'Basic') : null),
        h('p', { class: 'small' }, p.purpose),
        basic ? h('p', { class: 'small' }, 'A basic version is already here (it came with another package). Installing adds the missing parts.') : null,
        h('p', { class: 'small muted' }, p.memoryMb ? `About ${fmtMB(p.memoryMb)} of memory` : 'Little memory when idle', `, ${fmtMB(p.diskMb)} of disk`, p.ports && p.ports.length ? `. Opens ${p.ports.join(', ')}` : '', '.'),
        inst ? h('button', { onclick: async () => { if (await confirmBox(`Remove ${p.title}?`, 'Sites or apps that use it will stop working.', 'Remove', true)) { try { const r = await api('POST', '/api/packages/remove', { name: p.name }); await runJob(r.job, `Removing ${p.title}`); render(); } catch (e) { toast(e.message); } } } }, 'Remove')
          : h('button', { class: 'primary', onclick: async () => { try { const r = await api('POST', '/api/packages/install', { names: [p.name] }); await runJob(r.job, `Installing ${p.title}`); render(); } catch (e) { toast(e.message); } } }, basic ? 'Install the rest' : 'Install'));
    })));
  });
  const used = pk.memTotalMb - pk.memAvailMb;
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
  const from = h('input', { type: 'text', value: (fw.panelFrom || []).join(', '), placeholder: 'leave empty to allow everyone' });
  const save = h('button', { class: 'primary', type: 'submit' }, 'Save and apply');
  const split = (s) => s.split(',').map((x) => x.trim()).filter(Boolean);
  const planned = fw.planned || {};
  return h('div', {}, pageTop('Firewall', 'Everything from the internet is blocked except what\'s listed here.'),
    h('div', { class: 'card' }, h('h2', { style: 'margin-top:0' }, 'Open now'),
      h('div', { class: 'row' }, h('span', { class: 'badge good' }, `SSH (${(fw.status.sshPorts || [22]).join(', ')})`), h('span', { class: 'badge good' }, `Panel (${planned.panelPort})`),
        (planned.ports || []).some((p) => ['80/tcp', '443/tcp', '443/udp'].includes(p)) ? h('span', { class: 'badge good' }, 'Web (80, 443)') : null,
        (planned.ports || []).filter((p) => !['80/tcp', '443/tcp', '443/udp'].includes(p)).map((p) => h('span', { class: 'badge good' }, p))),
      fw.status.active ? null : h('div', { class: 'notice bad' }, 'The firewall isn\'t active.')),
    h('form', { class: 'card', onsubmit: async (e) => {
      e.preventDefault(); save.disabled = true; err.show(null);
      try {
        await api('PUT', '/api/firewall', { extraPorts: split(extra.value), panelFrom: split(from.value) });
        await api('POST', '/api/firewall/confirm', {});
        toast('Firewall updated'); render();
      } catch (e2) { err.show(e2); save.disabled = false; }
    } }, h('h2', { style: 'margin-top:0' }, 'Change'),
    field('Extra ports to open', extra, 'For game servers or other apps, for example 25565/tcp. Web ports open by themselves when the web server is installed.'),
    field('Only allow the panel from these addresses', from, 'IP addresses or ranges, comma separated. Your current address must be in the list.'),
    h('p', { class: 'small muted' }, 'If the panel can\'t be reached after a change, the old rules return by themselves after 90 seconds.'),
    err, h('div', { class: 'actions' }, save)));
}

// ---------------------------------------------------------------- doctor and activity

async function doctorView() {
  const checks = await api('GET', '/api/doctor');
  const order = { bad: 0, warn: 1, ok: 2 };
  checks.sort((a, b) => order[a.level] - order[b.level]);
  return h('div', {}, pageTop('Doctor', 'A check-up of this server, with the fix for each problem.', h('button', { onclick: () => render() }, 'Check again')),
    h('div', { class: 'card' }, checks.map((c) => h('div', { class: 'spread', style: 'padding:.55rem 0;border-bottom:1px solid var(--border)' },
      h('div', {}, h('strong', {}, c.title), c.detail ? h('div', { class: 'small muted' }, c.detail) : null, c.fix && c.level !== 'ok' ? h('div', { class: 'small' }, c.fix) : null),
      h('span', { class: `badge ${c.level === 'ok' ? 'good' : c.level}` }, c.level === 'ok' ? 'OK' : c.level === 'warn' ? 'Check' : 'Fix')))));
}

// What each logged action means, in plain words. Unknown ones show as they are.
const actionNames = {
  'backup.plan': 'Changed a backup schedule', 'backup.restore': 'Restored a backup', 'backup.run': 'Backed up',
  'db.create': 'Created a database', 'db.drop': 'Deleted a database', 'db.password': 'Made a new database password',
  denied: 'Was refused', 'firewall.set': 'Changed the firewall', login: 'Signed in',
  'pkg.install': 'Installed', 'pkg.remove': 'Removed',
  'setup.begin': 'Started setup', 'setup.finish': 'Finished setup', 'setup.owner': 'Created the owner account', 'setup.preset': 'Picked a starting set',
  'site.create': 'Added a site', 'site.delete': 'Moved a site to the bin', 'site.purge': 'Deleted a site for good',
  'site.restore': 'Brought a site back from the bin', 'site.update': 'Changed a site',
  'ssl.issue': 'Got a certificate', 'ssl.renew': 'Renewed a certificate',
  'token.create': 'Made an API token', 'token.delete': 'Deleted an API token',
  'user.create': 'Added a person', 'user.delete': 'Removed a person', 'user.password': 'Changed a password',
  'user.totp': 'Set up two-factor sign-in', 'user.update': 'Changed a person',
};

async function activityView() {
  const items = await api('GET', '/api/audit');
  return h('div', {}, pageTop('Activity', 'Who did what, and when. This log is only ever added to.'),
    h('div', { class: 'card' }, items.length === 0 ? h('div', { class: 'empty' }, 'Nothing yet.') : h('table', {},
      h('thead', {}, h('tr', {}, h('th', {}, 'When'), h('th', {}, 'Who'), h('th', {}, 'What'), h('th', {}, ''))),
      h('tbody', {}, items.map((e) => h('tr', {}, h('td', { class: 'small' }, fmtDate(e.time)), h('td', {}, e.actor, h('div', { class: 'small muted' }, e.via, e.ip ? ` · ${e.ip}` : '')),
        h('td', {}, actionNames[e.action] || e.action, e.target ? h('div', { class: 'small muted' }, e.target) : null,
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
  const form = h('details', { class: 'card' }, h('summary', {}, 'Make a token'), h('form', { onsubmit: async (e) => {
    e.preventDefault();
    try {
      const body = { name: name.value, expiresDays: +days.value };
      if (scope.value === 'some') body.sites = levels.value();
      const r = await api('POST', '/api/tokens', body);
      const close = modal([h('h2', {}, 'Your new token'), h('p', {}, r.note), h('div', { class: 'secret' }, r.token), h('div', { class: 'actions' }, copyButton(r.token),
        h('button', { class: 'primary', onclick: () => { close(); render(); } }, 'Done'))], { canClose: () => false });
    } catch (e2) { err.show(e2); }
  } }, field('Name', name, 'What it\'s for, so you recognise it later.'), field('Access', scope, 'A token never has more access than you.'), levelBox, field('Expires after', days), err,
  h('div', { class: 'actions' }, h('button', { class: 'primary', type: 'submit' }, 'Make token'))));
  return h('div', {}, pageTop('API tokens', 'For scripts, CI and other tools. Send it as: Authorization: Bearer <token>'), form,
    h('div', { class: 'card' }, tokens.length === 0 ? h('div', { class: 'empty' }, 'No tokens yet.') : h('table', {},
      h('thead', {}, h('tr', {}, h('th', {}, 'Name'), h('th', {}, 'Access'), h('th', {}, 'Last used'), h('th', {}, ''))),
      h('tbody', {}, tokens.map((t) => h('tr', {}, h('td', {}, t.name, h('div', { class: 'small muted' }, t.user)),
        h('td', { class: 'small' }, t.sites ? plural(Object.keys(t.sites).length, 'site') : 'Same as its owner', t.expiresAt ? h('div', { class: 'muted' }, 'expires ' + fmtDate(t.expiresAt)) : null),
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
