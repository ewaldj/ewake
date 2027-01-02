'use strict';
const api = window.go.core.Service, native = window.go.main.App;
const $ = id => document.getElementById(id);
const key = s => (s || '').toLowerCase().replace(/[^0-9a-z]/g, '');
const cmp = new Intl.Collator('de', { numeric: true, sensitivity: 'base' }).compare;

let S = { groups: [], hosts: [], settings: {}, status: {} };
const selected = new Set();
const closed = new Set(JSON.parse(localStorage.getItem('closed') || '[]'));
let kids = {}, visible = [], rowEls = new Map();

// Always builds elements via textContent: imported text can never become HTML.
function el(tag, props = {}, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (k in e) e[k] = v;
    else e.setAttribute(k, v);
  }
  e.append(...children.filter(c => c != null));
  return e;
}
const msg = e => M(typeof e === 'string' ? e : (e && e.message) || String(e));
let toastTimer;
function toast(t) {
  const e = $('toast'); e.textContent = t; e.hidden = false;
  if (e.showPopover) { e.popover = 'manual'; e.hidePopover(); e.showPopover(); } // above open dialogs
  clearTimeout(toastTimer); toastTimer = setTimeout(() => $('toast').hidden = true, 5000);
}
const guard = fn => async (...a) => { try { return await fn(...a); } catch (e) { toast(msg(e)); } };

async function reload() {
  S = await api.GetState();
  setLang(S.settings.language);
  // A hidden filter must not hide hosts.
  showFilter('.filter', S.settings.searchFilter); showFilter('.cols', !S.settings.noColumnFilters);
  const ids = new Set(S.hosts.map(h => h.id));
  for (const id of selected) if (!ids.has(id)) selected.delete(id);
  render();
}

function showFilter(sel, on) {
  const e = document.querySelector(sel); e.hidden = !on;
  if (!on) for (const x of e.querySelectorAll('input,select')) x.value = '';
}

// Order of the hosts within a group; kept per computer or browser.
let sort = { by: 'name', desc: false };
try { const s = JSON.parse(localStorage.getItem('sort')); if (document.querySelector(`[data-sort="${s.by}"]`)) sort = { by: s.by, desc: !!s.desc }; } catch { /* default */ }
const states = ['online', 'waking', 'stopping', 'offline', 'error'];
const sortKey = {
  name: h => h.name,
  status: h => { const i = states.indexOf(stateOf(h)); return i < 0 ? '' : String(i); },
  mac: h => key(h.mac),
  address: h => h.address,
  description: h => [h.description, h.location].filter(Boolean).join(' · '),
};
function byColumn(a, b) {
  const x = sortKey[sort.by](a) || '', y = sortKey[sort.by](b) || '';
  if (!x !== !y) return x ? -1 : 1; // empty values always last
  const c = sort.by === 'mac' ? (x < y ? -1 : x > y ? 1 : 0) : cmp(x, y);
  return (sort.desc ? -c : c) || cmp(a.name, b.name);
}
function paintSort() {
  for (const b of document.querySelectorAll('[data-sort]')) { const on = b.dataset.sort === sort.by; b.dataset.dir = on ? (sort.desc ? 'desc' : 'asc') : ''; b.setAttribute('aria-pressed', on); }
}

function groupPath(id) {
  const p = [];
  for (let g = S.groups.find(g => g.id === id); g; g = S.groups.find(x => x.id === g.parentId)) p.unshift(g.name);
  return p.join(' / ');
}
const stateOf = h => (S.status[h.id] || {}).state || 'none';

function matcher() {
  const words = id => $(id).value.toLowerCase().split(/\s+/).filter(Boolean);
  const q = words('q'), name = words('fname'), mac = words('fmac'), addr = words('faddr'), desc = words('fdesc'), fs = $('fstate').value;
  if (!fs && ![q, name, mac, addr, desc].some(w => w.length)) return null;
  const has = (ws, ...texts) => { const t = texts.join('\n').toLowerCase(); return ws.every(w => t.includes(w)); };
  const paths = {};
  return h => {
    const st = stateOf(h);
    if (fs && (fs === 'other' ? ['online', 'offline', 'waking', 'stopping'].includes(st) : fs === 'busy' ? !['waking', 'stopping'].includes(st) : st !== fs)) return false;
    const path = paths[h.groupId] ??= groupPath(h.groupId);
    const hmac = key(h.mac);
    if (!has(name, h.name, path) || !has(addr, h.address) || !has(desc, h.description, h.location, h.notes) || !hmac.includes(key(mac.join('')))) return false;
    const text = [h.name, h.mac, h.address, h.description, h.location, h.notes, path].join('\n').toLowerCase();
    return q.every(w => text.includes(w) || (/^[0-9a-f:.\-]+$/.test(w) && key(w).length > 1 && hmac.includes(key(w)) && !/^\d{1,3}(\.\d{0,3}){1,3}$/.test(w)));
  };
}

function render() {
  const match = matcher();
  $('fclear').hidden = !match;
  kids = {};
  const at = id => kids[id] ??= { groups: [], hosts: [] };
  for (const g of S.groups) at(g.parentId).groups.push(g);
  for (const h of S.hosts) if (!match || match(h)) at(h.groupId).hosts.push(h);
  for (const k of Object.values(kids)) { k.groups.sort((a, b) => sort.by === 'name' && sort.desc ? cmp(b.name, a.name) : cmp(a.name, b.name)); k.hosts.sort(byColumn); }
  visible = []; rowEls = new Map();
  const frag = document.createDocumentFragment();
  const walk = (id, depth, show) => {
    const { groups, hosts } = at(id), mine = [];
    for (const g of groups) {
      const open = match ? true : !closed.has(g.id);
      const row = show ? groupRow(g, depth, open) : null;
      if (row) frag.append(row);
      const sub = walk(g.id, depth + 1, show && open);
      if (row) {
        if (match && !sub.length) row.remove();
        else { row._hosts = sub; row.querySelector('.count').textContent = sub.length; }
      }
      mine.push(...sub);
    }
    for (const h of hosts) {
      visible.push(h.id); mine.push(h.id);
      if (show) { const r = hostRow(h, depth); rowEls.set(h.id, r); frag.append(r); }
    }
    return mine;
  };
  walk('', 0, true);
  const tree = $('tree'), top = tree.scrollTop;
  if (!S.hosts.length && !S.groups.length) {
    frag.append(el('div', { className: 'empty' }, T('No hosts yet. Create a host or paste a MAC list.'), el('br'),
      el('button', { onclick: () => hostDialog() }, T('New host')), el('button', { onclick: () => listDialog() }, T('MAC list …'))));
  } else if (match && !visible.length) frag.append(el('div', { className: 'empty' }, T('No host matches the filter.')));
  tree.replaceChildren(frag); tree.scrollTop = top;
  syncSelection();
}

function groupRow(g, depth, open) {
  const row = el('div', { className: 'row group', draggable: true });
  const toggle = () => { closed.has(g.id) ? closed.delete(g.id) : closed.add(g.id); saveClosed(); render(); };
  row.append(
    el('input', { type: 'checkbox', 'aria-label': T('Select group %1', g.name), onchange: e => pick(row._hosts, e.target.checked) }),
    el('span', { style: `padding-left:${depth * 18}px`, title: g.name },
      el('button', { className: 'caret', 'aria-label': open ? T('Collapse') : T('Expand'), 'aria-expanded': open, onclick: toggle }, open ? '▾' : '▸'),
      g.name, el('span', { className: 'count' })),
    el('span'), el('span'), el('span'), el('span'),
    el('span'));
  row.addEventListener('dblclick', e => { if (!e.target.closest('button,input')) groupDialog(g); });
  row.addEventListener('contextmenu', e => openMenu(e, groupMenu(g, row._hosts)));
  row.addEventListener('dragstart', e => startDrag(e, { group: g.id }));
  dropTarget(row, g.id);
  return row;
}

function hostRow(h, depth) {
  const row = el('div', { className: 'row', draggable: true, ondblclick: e => { if (!e.target.closest('button,input')) hostDialog(h); } },
    el('input', { type: 'checkbox', 'aria-label': T('Select %1', h.name), onchange: e => pick([h.id], e.target.checked) }),
    el('span', { style: `padding-left:${depth * 18 + 18}px`, title: h.name }, h.name),
    el('span'),
    el('span', { className: 'mac' }, h.mac),
    el('span', { title: h.address, className: h.address ? '' : 'dim' }, h.address || T('by name')),
    el('span', { className: 'dim', title: [h.description, h.location, h.notes].filter(Boolean).join('\n') }, [h.description, h.location].filter(Boolean).join(' · ')),
    el('span', { className: 'acts' },
      el('button', { className: 'off', onclick: () => shutdownDialog([h.id]), 'aria-label': T('Shut down %1', h.name) }, T('Shut down')),
      el('button', { onclick: () => wake([h.id]), 'aria-label': T('Wake %1', h.name) }, T('Wake'))));
  row.addEventListener('contextmenu', e => openMenu(e, hostMenu(h)));
  paintStatus(row.children[2], S.status[h.id]);
  row.addEventListener('dragstart', e => startDrag(e, { hosts: selected.has(h.id) ? chosen() : [h.id] }));
  dropTarget(row, h.groupId);
  return row;
}

function paintStatus(cell, st) {
  cell.className = 'st ' + (st ? st.state : 'none'); cell.textContent = cell.title = st ? M(st.text) : T('Not checked');
}

// Actions only apply to hosts that are visible with the current filter.
const chosen = () => visible.filter(id => selected.has(id));
function pick(ids, on) { for (const id of ids) on ? selected.add(id) : selected.delete(id); syncSelection(); }
function tri(box, ids) {
  const n = ids.filter(id => selected.has(id)).length;
  box.checked = n > 0 && n === ids.length; box.indeterminate = n > 0 && n < ids.length; box.disabled = !ids.length;
}
function syncSelection() {
  for (const [id, r] of rowEls) { r.firstChild.checked = selected.has(id); r.classList.toggle('sel', selected.has(id)); }
  for (const r of $('tree').querySelectorAll('.group')) tri(r.firstChild, r._hosts);
  tri($('all'), visible);
  const n = chosen().length;
  $('wake').disabled = !n; $('wake').textContent = T('Wake') + (n ? ` (${n})` : '');
  $('off').disabled = !n; $('off').textContent = T('Shut down') + (n ? ` (${n}) …` : ' …');
  $('selbar').hidden = !n;
  summary();
}
function summary() {
  const on = S.hosts.filter(h => stateOf(h) === 'online').length, n = chosen().length, hid = selected.size - n;
  $('summary').textContent = T('%1 hosts · %2 online', S.hosts.length, on) + (visible.length < S.hosts.length ? T(' · %1 shown', visible.length) : '') +
    (n ? T(' · %1 selected', n) : '') + (hid ? T(' · %1 selected but hidden by the filter', hid) : '');
}

let drag = null;
function startDrag(e, d) { drag = d; e.dataTransfer.setData('text/plain', 'x'); e.dataTransfer.effectAllowed = 'move'; }
function dropTarget(node, groupId) {
  node.addEventListener('dragover', e => { if (drag) { e.preventDefault(); e.stopPropagation(); node.classList.add('drop'); } });
  node.addEventListener('dragleave', () => node.classList.remove('drop'));
  node.addEventListener('drop', guard(async e => {
    e.preventDefault(); e.stopPropagation(); node.classList.remove('drop');
    const d = drag; drag = null;
    if (!d || d.group === groupId) return;
    if (d.group) await api.SaveGroup({ ...S.groups.find(g => g.id === d.group), parentId: groupId });
    else await api.MoveHosts(d.hosts, groupId);
    await reload();
  }));
}
const saveClosed = () => localStorage.setItem('closed', JSON.stringify([...closed]));

const wake = guard(async ids => { const n = await api.WakeHosts(ids); toast(n === 1 ? T('Waking 1 host') : T('Waking %1 hosts', n)); });

// Empty list = all hosts
const check = guard(async ids => { await api.CheckHosts(ids); toast(!ids.length ? T('Checking all hosts') : ids.length === 1 ? T('Checking 1 host') : T('Checking %1 hosts', ids.length)); });

/* ---------- Context menu ---------- */
const copy = guard(async t => {
  if (window.runtime.ClipboardSetText) { if (!await window.runtime.ClipboardSetText(t)) throw T('Copying is not possible'); }
  else await navigator.clipboard.writeText(t);
  toast(T('Copied'));
});
// Right click on a selected host applies to the whole selection, otherwise only to that host.
function hostMenu(h) {
  const ids = selected.has(h.id) ? chosen() : [h.id], hs = S.hosts.filter(x => ids.includes(x.id)), one = ids.length === 1, n = one ? '' : ` (${ids.length})`;
  const addr = hs.map(x => x.address).filter(Boolean);
  return [
    [T('Wake') + n, () => wake(ids)], [T('Shut down') + n + ' …', () => shutdownDialog(ids)], [T('Check status') + n, () => check(ids)], null,
    [T('Edit …'), one && (() => hostDialog(h))], [T('Move') + n + ' …', () => moveDialog(ids)], [T('Assign') + n + ' …', () => bulkDialog(ids)], null,
    [T('Copy MAC address') + n, () => copy(hs.map(x => x.mac).join('\n'))], [T('Copy IP / DNS') + n, addr.length && (() => copy(addr.join('\n')))], null,
    [T('Delete') + n + ' …', () => deleteHosts(ids), true]];
}
function groupMenu(g, ids) {
  const has = ids.length, n = ` (${has})`;
  return [
    [T('Wake all') + n, has && (() => wake(ids))], [T('Shut down all') + n + ' …', has && (() => shutdownDialog(ids))], [T('Check all') + n, has && (() => check(ids))],
    [T('Select all') + n, has && (() => pick(ids, true))], null,
    [T('New host …'), () => hostDialog({ groupId: g.id })], [T('New subgroup …'), () => groupDialog({ parentId: g.id })], [T('Import MAC list …'), () => listDialog(g.id)], null,
    [T('Edit …'), () => groupDialog(g)], [T('Delete …'), () => deleteGroup(g), true]];
}
const treeMenu = () => [[T('New host …'), () => hostDialog()], [T('New group …'), () => groupDialog()], [T('MAC list …'), () => listDialog()], null,
  [T('Check all'), S.hosts.length && (() => check([]))], [T('Select all'), visible.length && (() => pick(visible, true))]];

let menuBack = null;
function closeMenu() { if ($('menu').hidden) return; $('menu').hidden = true; if (menuBack && menuBack.isConnected) menuBack.focus(); menuBack = null; }
function openMenu(e, items) {
  e.preventDefault(); e.stopPropagation();
  closeMenu(); menuBack = document.activeElement;
  const m = $('menu');
  m.replaceChildren(...items.map(i => i ? el('button', { role: 'menuitem', disabled: !i[1], className: i[2] ? 'danger' : '', onclick: () => { menuBack = null; closeMenu(); i[1](); } }, i[0]) : el('hr')));
  m.hidden = false;
  const box = e.currentTarget.getBoundingClientRect(), x = e.clientX || box.left + 40, y = e.clientY || box.bottom; // 0/0: opened by keyboard
  m.style.left = Math.max(4, Math.min(x, innerWidth - m.offsetWidth - 4)) + 'px';
  m.style.top = Math.max(4, Math.min(y, innerHeight - m.offsetHeight - 4)) + 'px';
  m.focus();
}

/* ---------- Dialogs ---------- */
let onStatus = null;
function dialog(title, body, buttons, wide, d = $('dlg')) {
  const err = el('p', { className: 'err', role: 'alert' });
  const close = () => d.close();
  const btns = buttons.map(b => b === 'grow' ? el('span', { className: 'grow' }) : el('button', {
    type: b.primary ? 'submit' : 'button', className: (b.primary ? 'primary' : '') + (b.danger ? ' danger' : ''),
    onclick: b.primary ? () => {} : () => run(b)
  }, b.label));
  async function run(b) {
    err.textContent = '';
    btns.forEach(x => 'disabled' in x && (x.disabled = true));
    try { if (!b.run || await b.run() !== false) close(); } catch (e) { err.textContent = msg(e); }
    btns.forEach(x => 'disabled' in x && (x.disabled = false));
  }
  const form = el('form', { onsubmit: e => { e.preventDefault(); const p = buttons.find(b => b.primary); if (p) run(p); } },
    el('h2', {}, title), ...body, err, el('div', { className: 'btns' }, ...btns));
  if (d.open) d.close();
  if (d.id === 'dlg') onStatus = null;
  d.className = wide ? 'wide' : ''; d.replaceChildren(form); d.showModal();
  return btns;
}
const cancel = { get label() { return T('Cancel'); } };
let fid = 0;
function field(label, input, hint) {
  input.id = 'f' + ++fid;
  return el('div', { className: 'f' }, el('label', { htmlFor: input.id }, label), input, hint && el('small', {}, hint));
}
function groupSelect(value, skip) {
  const opts = S.groups.filter(g => !skip || !inside(g.id, skip)).map(g => [g.id, groupPath(g.id)]).sort((a, b) => cmp(a[1], b[1]));
  const s = el('select', {}, el('option', { value: '' }, T('(top level)')), ...opts.map(([v, t]) => el('option', { value: v }, t)));
  s.value = value || ''; return s;
}
const inside = (id, root) => { for (let g = S.groups.find(x => x.id === id); g; g = S.groups.find(x => x.id === g.parentId)) if (g.id === root) return true; return false; };
const lines = t => t.split('\n').map(x => x.trim()).filter(Boolean);

const portsText = p => (p || [3389]).join(', ');
// Empty field = ICMP only. Invalid input is reported, not silently dropped.
function parsePorts(t) {
  return t.split(/[\s,;]+/).filter(Boolean).map(x => { if (!/^\d+$/.test(x)) throw T('Invalid TCP port “%1”', x); return +x; });
}
function osSelect(v) {
  const s = el('select', {}, el('option', { value: '' }, T('Not specified')), el('option', { value: 'windows' }, 'Windows'), el('option', { value: 'linux' }, 'Linux'));
  s.value = v || ''; return s;
}
function credSelect(v) {
  const s = el('select');
  fillCreds(s, v); return s;
}
function fillCreds(s, v) {
  s.replaceChildren(el('option', { value: '' }, T('(none)')), ...[...S.credentials].sort((a, b) => cmp(a.name, b.name)).map(c => el('option', { value: c.id }, c.name === c.username ? c.name : `${c.name} (${c.username})`)));
  s.value = v || '';
}
// Select with "New …": the open dialog stays below and keeps its input.
function credField(s) {
  const f = field(T('Credentials'), s), wrap = el('div', { className: 'pick' });
  const add = el('button', { type: 'button', 'aria-label': T('Create new credentials'), onclick: () => credDialog({}, id => { fillCreds(s, id); s.focus(); }) }, T('New …'));
  s.replaceWith(wrap); wrap.append(s, add);
  return { f, add };
}
// Method and port follow the system as long as the port is a default value.
function remoteFields(h) {
  const os = osSelect(h.os), port = el('input', { type: 'number', min: 1, max: 65535, value: h.sshPort || 22 });
  const method = el('select', {}, el('option', { value: 'winrm' }, T('WinRM (Windows Remote Management)')), el('option', { value: 'ssh' }, 'SSH'));
  method.value = h.os === 'windows' ? h.method || 'winrm' : 'ssh';
  const std = () => { if (['22', '5985', ''].includes(port.value)) port.value = method.value === 'winrm' ? 5985 : 22; };
  const mf = field(T('Method'), method, T('WinRM must be enabled once on the PC, as administrator in PowerShell: Enable-PSRemoting -Force'));
  const show = () => mf.hidden = os.value !== 'windows';
  os.addEventListener('change', () => { method.value = os.value === 'windows' ? 'winrm' : 'ssh'; std(); show(); });
  method.addEventListener('change', std); show();
  return { os, method, port, mf };
}
const portHint = () => T('Up to 3 ports, separated by commas. Empty: ICMP ping only.');

function hostDialog(h = {}) {
  const rf = remoteFields(h);
  const t = (v, ph) => el('input', { type: 'text', value: v || '', placeholder: ph || '', spellcheck: false, autocomplete: 'off' });
  const f = {
    mac: t(h.mac, '00:11:22:33:44:55, 0011.2233.4455, 001122334455 …'), name: t(h.name), address: t(h.address, T('192.168.1.10 or pc1.example.com')),
    group: groupSelect(h.groupId), description: t(h.description), location: t(h.location),
    ports: t(portsText(h.ports)), os: rf.os, cred: credSelect(h.credentialId), ssh: rf.port,
    notes: el('textarea', { rows: 2, value: h.notes || '' }), bc: el('textarea', { rows: 2, value: (h.broadcasts || []).join('\n'), placeholder: '192.168.20.255' })
  };
  // Spread a pasted list line over the empty fields.
  f.mac.addEventListener('change', guard(async () => {
    const [e] = await api.ParseList(f.mac.value);
    if (!e || e.error) return;
    f.mac.value = e.mac;
    for (const k of ['name', 'address', 'description']) if (!f[k].value) f[k].value = e[k];
  }));
  const save = async () => {
    await api.SaveHost({ id: h.id || '', groupId: f.group.value, mac: f.mac.value, name: f.name.value, address: f.address.value,
      description: f.description.value, location: f.location.value, notes: f.notes.value, broadcasts: lines(f.bc.value),
      ports: parsePorts(f.ports.value), os: f.os.value, credentialId: f.cred.value, method: rf.method.value, sshPort: +f.ssh.value });
    await reload();
  };
  dialog(h.id ? T('Edit host') : T('New host'), [
    field(T('MAC address'), f.mac, T('Any format. A whole line with IP or FQDN works too.')),
    field(T('Name'), f.name),
    field(T('IP or FQDN'), f.address, T('For checking and shutting down. Empty: the name is resolved via DNS.')),
    field(T('TCP check'), f.ports, portHint()),
    field(T('Group'), f.group), field(T('Description'), f.description), field(T('Location'), f.location), field(T('Notes'), f.notes),
    field(T('Own broadcasts'), f.bc, T('One address per line. Empty: the addresses from the settings apply.')),
    el('h3', {}, T('Shut down')), field(T('System'), f.os), rf.mf, credField(f.cred).f, field(T('Port'), f.ssh)
  ], [...(h.id ? [{ label: T('Delete …'), danger: true, run: () => { deleteHosts([h.id]); return false; } }] : []), 'grow', cancel, { label: T('Save'), primary: true, run: save }]);
  f.mac.focus();
}

function groupDialog(g = {}) {
  const name = el('input', { type: 'text', value: g.name || '' }), parent = groupSelect(g.parentId, g.id);
  dialog(g.id ? T('Edit group') : T('New group'), [field(T('Name'), name), field(T('Located in'), parent)], [
    ...(g.id ? [{ label: T('Delete …'), danger: true, run: () => { deleteGroup(g); return false; } }] : []), 'grow', cancel,
    { label: T('Save'), primary: true, run: async () => { await api.SaveGroup({ id: g.id || '', parentId: parent.value, name: name.value }); await reload(); } }]);
  name.focus();
}

function deleteHosts(ids) {
  const names = S.hosts.filter(h => ids.includes(h.id)).map(h => h.name);
  dialog(ids.length === 1 ? T('Delete “%1”?', names[0]) : T('Delete %1 hosts?', ids.length),
    [el('p', {}, (ids.length > 1 ? names.slice(0, 8).join(', ') + (names.length > 8 ? ' …' : '') + '. ' : '') + T('This cannot be undone.'))],
    ['grow', cancel, { label: T('Delete'), danger: true, run: async () => { await api.DeleteHosts(ids); await reload(); } }]);
}
function deleteGroup(g) {
  const hosts = S.hosts.filter(h => inside(h.groupId, g.id)).length, subs = S.groups.filter(x => x.id !== g.id && inside(x.id, g.id)).length;
  dialog(T('Delete group “%1”?', g.name), [el('p', {}, T('This also deletes the subgroups (%1) and hosts (%2) in it.', subs, hosts) + ' ' + T('This cannot be undone.'))],
    ['grow', cancel, { label: T('Delete'), danger: true, run: async () => { await api.DeleteGroup(g.id); await reload(); } }]);
}

function listDialog(groupId = '') {
  const text = el('textarea', { rows: 8, spellcheck: false, placeholder: '00:11:22:33:44:55\n0011.2233.4456  192.168.1.10\n001122334457;pc3.example.com;PC3;' + T('Reception'), 'aria-label': T('MAC list') });
  const info = el('span', { className: 'dim' }), body = el('tbody'), group = groupSelect(groupId), sub = el('input', { type: 'text', placeholder: T('New subgroup (optional)'), 'aria-label': T('New subgroup') });
  const upd = el('input', { type: 'checkbox', id: 'upd' });
  const prev = el('div', { className: 'prev', hidden: true }, el('table', {}, el('thead', {}, el('tr', {}, ...[T('Line'), T('MAC address'), T('IP / DNS'), T('Name'), T('Description'), T('Result')].map(t => el('th', {}, t)))), body));
  let cells = {}, good = 0, seq = 0, timer;
  const need = () => { if (!good) throw T('The list does not contain a valid MAC address'); };
  const parse = async () => {
    const my = ++seq, es = await api.ParseList(text.value);
    if (my !== seq) return;
    cells = {}; good = 0;
    const seen = new Set();
    body.replaceChildren(...es.map(e => {
      const dup = !e.error && seen.has(e.mac), c = el('td');
      if (e.error) { c.className = 'err'; c.textContent = M(e.error); }
      else if (dup) c.textContent = T('Duplicate in the list');
      else { seen.add(e.mac); good++; cells['list:' + e.mac] = c; c.textContent = e.existing ? T('Already exists: %1', e.existing) : T('New'); }
      return el('tr', {}, el('td', { className: 'dim' }, String(e.line)), el('td', { className: 'mac' }, e.error && !e.mac ? e.raw : e.mac), el('td', {}, e.address), el('td', {}, e.name), el('td', {}, e.description), c);
    }));
    prev.hidden = !es.length;
    const bad = es.filter(e => e.error).length;
    info.textContent = es.length ? T('Valid MAC addresses: %1', good) + (bad ? T(', lines with errors: %1', bad) : '') : '';
  };
  text.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(guard(parse), 200); });
  dialog(T('Wake or import a MAC list'), [
    el('p', { className: 'dim', style: 'margin:0 0 8px' }, T('One MAC address per line, in any format. An IP or FQDN on the same line is used for the check.')),
    el('div', { style: 'display:grid' }, text),
    el('div', { className: 'imp' }, el('button', { type: 'button', onclick: guard(async () => { const t = await native.OpenListFile(T('Open MAC list'), T('Lists'), T('All files')); if (t) { text.value = t; await parse(); } }) }, T('Open file …')), info),
    prev,
    el('div', { className: 'imp' }, el('label', {}, T('Import into')), group, sub, el('span', {}, upd, ' ', el('label', { htmlFor: 'upd' }, T('Update existing hosts'))))
  ], [{ label: T('Close') }, 'grow', {
    label: T('Import'), run: async () => {
      await parse(); need();
      const r = await api.ImportList(text.value, group.value, sub.value, upd.checked);
      await reload();
      toast(T('%1 imported', r.added) + (r.updated ? T(', %1 updated', r.updated) : '') + (r.skipped ? T(', %1 skipped (already exists)', r.skipped) : '') + (r.invalid ? T(', lines with errors: %1', r.invalid) : ''));
    }
  }, { label: T('Wake list'), primary: true, run: async () => { await parse(); need(); await api.WakeList(text.value); return false; } }], true);
  onStatus = st => { if (cells[st.key]) paintStatus(cells[st.key], st); };
  text.focus();
}

function settingsDialog() {
  const s = S.settings, num = v => el('input', { type: 'number', value: v, min: 0, step: 1 });
  const bc = el('textarea', { rows: 7, value: s.broadcasts.join('\n'), spellcheck: false }), wt = num(s.wakeTimeout), ci = num(s.checkInterval);
  const lg = el('select', {}, el('option', { value: 'en' }, 'English'), el('option', { value: 'de' }, 'Deutsch')); lg.value = s.language;
  const fc = el('input', { type: 'checkbox', checked: !s.noColumnFilters }), fq = el('input', { type: 'checkbox', checked: s.searchFilter });
  dialog(T('Settings'), [
    field(T('Language'), lg),
    el('div', { className: 'f', role: 'group', 'aria-label': T('Filter') }, el('label', {}, T('Filter')), el('div', { className: 'opts' },
      el('label', {}, fc, T('One field per column')), el('label', {}, fq, T('One field for all columns')))),
    field(T('Broadcast addresses'), bc, T('Any number, one per line. Allowed: 192.168.1.255, 192.168.1.255:7 (other port, default 9), 192.168.1.0/24 and a comment after #.')),
    el('div', { className: 'f' }, el('span'), el('div', {}, el('button', { type: 'button', onclick: guard(async () => {
      const have = lines(bc.value).map(l => l.split('#')[0].trim()), add = (await api.LocalBroadcasts()).filter(b => !have.includes(b.split('#')[0].trim()));
      bc.value = [...lines(bc.value), ...add].join('\n');
      if (!add.length) toast(T('All local networks are already listed'));
    }) }, T('Add local networks')))),
    field(T('Waiting time (s)'), wt, T('How long to wait for the host after waking or shutting down.')),
    field(T('Check interval (s)'), ci, T('Regular check of all hosts. 0 turns it off.')),
    el('div', { className: 'f' }, el('label', {}, T('Configuration')), el('div', { className: 'pick' },
      el('button', { type: 'button', onclick: guard(async () => { const p = await native.SaveBackupFile(T('Save backup'), T('ewake backup')); if (p) toast(T('Backup saved: %1', p)); }) }, T('Backup …')),
      el('button', { type: 'button', onclick: guard(async () => { const t = await native.OpenBackupFile(T('Open backup'), T('ewake backup'), T('All files')); if (t) await restoreDialog(t); }) }, T('Restore …'))),
      el('small', {}, T('Hosts, groups, settings and credentials without passwords.'))),
    field(T('Data file'), el('input', { type: 'text', value: S.dataPath, readOnly: true })),
    native.SignOut ? el('div', { className: 'f' }, el('label', {}, T('Account')), el('div', { className: 'pick' },
      el('button', { type: 'button', onclick: passwordDialog }, T('Change password …')), el('button', { type: 'button', onclick: guard(() => native.SignOut()) }, T('Sign out')))) : null,
    native.Certificate ? el('div', { className: 'f' }, el('label', {}, T('Certificate')), el('div', { className: 'pick' },
      el('button', { type: 'button', onclick: guard(certDialog) }, T('Certificate …')))) : null
  ].filter(Boolean), [{ label: T('About'), run: () => { $('about').showModal(); return false; } }, 'grow', cancel, { label: T('Save'), primary: true, run: async () => {
    await api.SaveSettings({ broadcasts: lines(bc.value), wakeTimeout: Math.trunc(+wt.value), checkInterval: Math.trunc(+ci.value), language: lg.value, searchFilter: fq.checked, noColumnFilters: !fc.checked }); await reload();
  } }]);
}

// ewake-server only
function passwordDialog() {
  const pw = a => el('input', { type: 'password', autocomplete: a, required: true });
  const old = pw('current-password'), one = pw('new-password'), two = pw('new-password');
  dialog(T('Change password'), [field(T('Current password'), old), field(T('New password'), one, T('All other browsers are signed out.')), field(T('Repeat'), two)],
    ['grow', cancel, { label: T('Save'), primary: true, run: async () => {
      if (one.value !== two.value) throw T('The new passwords are different');
      await native.ChangePassword(old.value, one.value); toast(T('Password changed'));
    } }], false, $('sub'));
}

// ewake-server only. The page reloads afterwards, so that the browser checks the new certificate.
async function certDialog() {
  const c = await native.Certificate(), until = new Date(c.notAfter);
  const files = el('input', { type: 'file', multiple: true, accept: '.pem,.crt,.cer,.key,.pfx,.p12' }), pw = el('input', { type: 'password', autocomplete: 'off' });
  const info = (label, value, cls = '') => el('div', { className: 'f info' }, el('label', {}, label), el('span', { className: cls }, value));
  const done = t => { toast(t); setTimeout(() => location.reload(), 2000); };
  dialog(T('Certificate'), [
    info(T('Type'), c.selfSigned ? T('Self-signed, created by ewake-server') : c.file ? T('From the file %1', c.file) : T('Installed by you')),
    info(T('Valid for'), c.names.join(', ')),
    c.host ? info('', T('It does not contain “%1”, so the browser warns at this address.', c.host), 'err') : null,
    info(T('Issuer'), c.issuer),
    info(T('Valid until'), until.toLocaleDateString(lang), until - Date.now() < 30 * 864e5 && !c.selfSigned ? 'err' : ''),
    info('SHA-256', c.fingerprint, 'mac'),
    el('h3', {}, T('Install another certificate')),
    field(T('Files'), files, T('One PFX file, or the certificate, its chain and the private key as PEM files (select all together).')),
    field(T('Password'), pw, T('Only for a PFX file with a password')),
  ].filter(Boolean), [c.selfSigned ? null : { label: T('Use self-signed'), danger: true, run: async () => { await native.ResetCertificate(); done(T('The self-signed certificate is used again. The page reloads.')); } },
    'grow', cancel, { label: T('Install'), primary: true, run: async () => {
      if (!files.files.length) throw T('Please choose the files');
      await native.InstallCertificate(files.files, pw.value); done(T('Certificate installed. The page reloads.'));
    } }].filter(Boolean), false, $('sub'));
}

// Opens above the settings, which close after a restore because their values are outdated.
async function restoreDialog(text) {
  const i = await api.CheckBackup(text), d = i.created && new Date(i.created);
  dialog(T('Restore this backup?'), [
    d && !isNaN(d) ? el('p', {}, T('Created: %1', d.toLocaleString(lang))) : null,
    el('p', {}, T('Contents: hosts (%1), groups (%2), credentials (%3)', i.hosts, i.groups, i.credentials)),
    el('p', {}, T('This replaces the current configuration with %1 hosts. The current data file is kept as a copy.', S.hosts.length)),
    el('p', { className: 'dim' }, T('Passwords are not part of the backup. On this computer, stored passwords keep working; on another computer, enter them again under “Credentials”.'))
  ].filter(Boolean), ['grow', cancel, { label: T('Restore'), danger: true, run: async () => {
    await api.RestoreBackup(text); selected.clear(); await reload(); $('dlg').close(); toast(T('Configuration restored'));
  } }], false, $('sub'));
}

function bulkDialog(ids) {
  const cb = on => el('input', { type: 'checkbox', checked: on });
  const sp = cb(false), sr = cb(true), ports = el('input', { type: 'text', value: '3389' }), rf = remoteFields({}), { os, method, port: ssh } = rf, cred = credSelect(''), cf = credField(cred);
  const sync = () => { ports.disabled = !sp.checked; os.disabled = method.disabled = cred.disabled = cf.add.disabled = ssh.disabled = !sr.checked; };
  sp.onchange = sr.onchange = sync; sync();
  dialog(T('Assign properties to hosts (%1)', ids.length), [
    el('label', { className: 'check' }, sr, T('Set up shutdown')), field(T('System'), os), rf.mf, cf.f, field(T('Port'), ssh),
    el('label', { className: 'check' }, sp, T('Replace TCP check')), field(T('Ports'), ports, portHint())
  ], ['grow', cancel, { label: T('Assign'), primary: true, run: async () => {
    await api.UpdateHosts(ids, { setPorts: sp.checked, ports: sp.checked ? parsePorts(ports.value) : [], setRemote: sr.checked, os: os.value, credentialId: cred.value, method: method.value, sshPort: +ssh.value });
    await reload();
  } }]);
}

function credsDialog() {
  const rows = [...S.credentials].sort((a, b) => cmp(a.name, b.name)).map(c => el('tr', {}, el('td', {}, c.name), el('td', {}, c.username), el('td', {}, c.keyPath ? T('SSH key') : T('Password')),
    el('td', {}, String(S.hosts.filter(h => h.credentialId === c.id).length)), el('td', {}, el('button', { type: 'button', onclick: () => credDialog(c) }, T('Edit')))));
  dialog(T('Credentials'), [
    el('p', { className: 'dim', style: 'margin:0' }, native.SignOut ? T('For shutting down hosts. Passwords are stored encrypted on the server, not in the host file.') : T('For shutting down hosts. Passwords are stored encrypted in the keychain (macOS) or Credential Manager (Windows), not in the host file.')),
    rows.length ? el('div', { className: 'prev' }, el('table', {}, el('thead', {}, el('tr', {}, ...[T('Name'), T('User'), T('Sign-in'), T('Hosts'), ''].map(t => el('th', {}, t)))), el('tbody', {}, ...rows))) : el('p', {}, T('No credentials yet.'))
  ], [{ label: T('Close') }, 'grow', { label: T('New …'), primary: true, run: () => { credDialog(); return false; } }]);
}
// With done (id) it opens above the current dialog, otherwise it belongs to the list.
function credDialog(c = {}, done) {
  const t = (v, ph) => el('input', { type: 'text', value: v || '', placeholder: ph || '', spellcheck: false, autocomplete: 'off' });
  const name = t(c.name, T('e.g. Server Vienna')), user = t(c.username, T('admin, root or COMPANY\\admin')), keyp = t(c.keyPath);
  const pw = el('input', { type: 'password', autocomplete: 'new-password', placeholder: c.id ? T('Unchanged') : '' });
  let touched = false; pw.oninput = () => touched = true;
  const sudo = el('input', { type: 'password', autocomplete: 'new-password', placeholder: c.hasSudo ? T('Unchanged') : '' });
  let sudoTouched = false; sudo.oninput = () => sudoTouched = true;
  const back = async () => { await reload(); credsDialog(); return false; };
  const keyRow = field(T('SSH key'), keyp, T('Optional. The password above is then the passphrase of the key.'));
  const wrap = el('div', { className: 'pick' }); keyp.replaceWith(wrap);
  wrap.append(keyp, el('button', { type: 'button', onclick: guard(async () => { const p = await native.OpenKeyFile(T('Choose SSH key')); if (p) keyp.value = p; }) }, T('Choose …')));
  dialog(c.id ? T('Edit credentials') : T('New credentials'), [field(T('Name'), name), field(T('User'), user), field(T('Password'), pw), field(T('sudo password'), sudo, T('Linux only. Empty: the password above is used for sudo. With an SSH key, enter it here if sudo requires a password.')), keyRow], [
    ...(c.id ? [{ label: T('Delete'), danger: true, run: async () => { await api.DeleteCredential(c.id); return back(); } }] : []), 'grow',
    done ? cancel : { label: T('Back'), run: () => { credsDialog(); return false; } },
    { label: T('Save'), primary: true, run: async () => { const saved = await api.SaveCredential({ id: c.id || '', name: name.value, username: user.value, keyPath: keyp.value }, pw.value, touched, sudo.value, sudoTouched); if (!done) return back(); await reload(); $('sub').close(); done(saved.id); } }], false, done ? $('sub') : $('dlg'));
  name.focus();
}

const shutdownDialog = guard(async ids => {
  dialog(ids.length === 1 ? T('Shut down 1 host') : T('Shut down %1 hosts', ids.length), [el('p', {}, T('Checking hosts …'))], [cancel]);
  const mine = $('dlg').firstChild, ps = await api.PrepareShutdown(ids);
  if (!$('dlg').open || $('dlg').firstChild !== mine) return; // cancelled in the meantime
  const boxes = [], order = { changed: 0, new: 1, ok: 2, error: 3 };
  const force = el('input', { type: 'checkbox' });
  const rows = ps.sort((a, b) => order[a.state] - order[b.state] || cmp(a.name, b.name)).map(p => {
    const box = el('input', { type: 'checkbox', checked: p.state === 'ok' || p.state === 'new', disabled: p.state === 'error', 'aria-label': p.name });
    if (p.state !== 'error') boxes.push([box, p]);
    box.onchange = () => count();
    return el('tr', {}, el('td', {}, box), el('td', {}, p.name), el('td', { className: p.state === 'changed' ? 'warn' : p.state === 'error' ? 'err' : '' }, M(p.text)), el('td', { className: 'mac' }, p.method === 'winrm' ? '–' : p.fingerprint));
  });
  const needRM = ps.some(p => p.state === 'error' && p.text.includes('not reachable') && p.method === 'winrm');
  const anyNew = ps.some(p => p.state === 'new' || p.state === 'changed'), win = S.hosts.some(h => ids.includes(h.id) && h.os === 'windows');
  const btns = dialog(ids.length === 1 ? T('Shut down 1 host') : T('Shut down %1 hosts', ids.length), [
    anyNew ? el('p', { className: 'dim', style: 'margin:0' }, T('For new hosts, shutting down confirms the SSH fingerprint shown. It is saved for next time.')) : null,
    el('div', { className: 'prev' }, el('table', {}, el('thead', {}, el('tr', {}, ...['', T('Host'), T('Check'), T('SSH fingerprint')].map(t => el('th', {}, t)))), el('tbody', {}, ...rows))),
    needRM ? el('div', { className: 'help' }, el('p', {}, T('WinRM is probably not enabled on the PC yet. Run this once on the PC itself, in PowerShell opened “as administrator”:')),
      el('code', {}, 'Enable-PSRemoting -Force'), el('p', {}, T('If Windows reports a “public” network, first change the network profile to “Private”.'))) : null,
    win ? el('label', { className: 'check' }, force, T('Windows: force open programs to close (unsaved work is lost)')) : null
  ].filter(Boolean), ['grow', cancel, { label: T('Shut down'), danger: true, run: async () => {
    const acc = Object.fromEntries(boxes.filter(([b]) => b.checked).map(([, p]) => [p.id, p.fingerprint]));
    if (!Object.keys(acc).length) throw T('No host selected');
    const n = await api.ShutdownHosts(acc, force.checked);
    toast(n === 1 ? T('Shutting down 1 host') : T('Shutting down %1 hosts', n));
    await reload();
  } }], true);
  const count = () => { const n = boxes.filter(([b]) => b.checked).length; btns[2].textContent = T('Shut down') + ` (${n})`; btns[2].disabled = !n; };
  count();
});

/* ---------- Wiring ---------- */
$('wake').onclick = () => wake(chosen());
$('off').onclick = () => shutdownDialog(chosen());
$('creds').onclick = credsDialog;
$('bulk').onclick = () => bulkDialog(chosen());
$('check').onclick = () => check(chosen());
$('addHost').onclick = () => hostDialog();
$('addGroup').onclick = () => groupDialog();
$('list').onclick = () => listDialog();
$('settings').onclick = settingsDialog;
// Links belong in the browser and mail program, not in the app window.
for (const a of document.querySelectorAll('#about a')) a.onclick = e => { e.preventDefault(); window.runtime.BrowserOpenURL(a.getAttribute('href')); };
$('del').onclick = () => deleteHosts(chosen());
$('move').onclick = () => moveDialog(chosen());
function moveDialog(ids) {
  const g = groupSelect(ids.length === 1 ? S.hosts.find(h => h.id === ids[0]).groupId : '');
  dialog(ids.length === 1 ? T('Move 1 host') : T('Move %1 hosts', ids.length), [field(T('To'), g)], ['grow', cancel, { label: T('Move'), primary: true, run: async () => { await api.MoveHosts(ids, g.value); await reload(); } }]);
}
$('all').onchange = e => pick(visible, e.target.checked);
const filters = ['q', 'fname', 'fmac', 'faddr', 'fdesc'];
let qt; for (const id of filters) $(id).oninput = () => { clearTimeout(qt); qt = setTimeout(render, 120); };
$('fclear').onclick = () => { for (const id of [...filters, 'fstate']) $(id).value = ''; render(); focusFilter(); };
const focusFilter = () => { const e = $(S.settings.searchFilter ? 'q' : 'fname'); e.focus(); e.select(); };
paintSort();
for (const b of document.querySelectorAll('[data-sort]')) b.onclick = () => {
  sort = { by: b.dataset.sort, desc: sort.by === b.dataset.sort && !sort.desc };
  localStorage.setItem('sort', JSON.stringify(sort)); paintSort(); render();
};
$('fstate').onchange = render;
$('expand').onclick = () => { closed.clear(); saveClosed(); render(); };
$('collapse').onclick = () => { S.groups.forEach(g => closed.add(g.id)); saveClosed(); render(); };
dropTarget($('tree'), '');
$('tree').addEventListener('contextmenu', e => openMenu(e, treeMenu()));
$('menu').addEventListener('contextmenu', e => e.preventDefault());
$('menu').addEventListener('keydown', e => {
  const bs = [...$('menu').querySelectorAll('button:enabled')], i = bs.indexOf(document.activeElement);
  if (e.key === 'ArrowDown') bs[(i + 1) % bs.length].focus();
  else if (e.key === 'ArrowUp') bs[i <= 0 ? bs.length - 1 : i - 1].focus();
  else if (e.key === 'Escape' || e.key === 'Tab') closeMenu();
  else return;
  e.preventDefault();
});
document.addEventListener('pointerdown', e => { if (!$('menu').contains(e.target)) closeMenu(); }, true);
$('tree').addEventListener('scroll', closeMenu);
window.addEventListener('blur', closeMenu);
window.addEventListener('resize', closeMenu);
document.addEventListener('dragend', () => { drag = null; document.querySelectorAll('.drop').forEach(n => n.classList.remove('drop')); });
document.addEventListener('keydown', e => { if ((e.metaKey || e.ctrlKey) && e.key === 'f' && !$('dlg').open) { e.preventDefault(); focusFilter(); } });

let pending = false;
window.runtime.EventsOn('status', st => {
  const before = (S.status[st.key] || {}).state;
  S.status[st.key] = st;
  if (onStatus) onStatus(st);
  const r = rowEls.get(st.key);
  if (r) paintStatus(r.children[2], st);
  if (!pending && before !== st.state) {
    pending = true;
    setTimeout(() => { pending = false; $('fstate').value || sort.by === 'status' ? render() : summary(); }, 200);
  }
});
guard(async () => { await reload(); if (S.warning) toast(M(S.warning)); })();
