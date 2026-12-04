/* Nova web UI: vanilla JS, talks to /api/v1 with a bearer token kept in localStorage. */
(() => {
const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => [...el.querySelectorAll(s)];
const view = $('#view');
const state = {
  tab: location.hash.slice(1) || 'todos',
  token: localStorage.getItem('nova_token') || new URLSearchParams(location.search).get('token') || '',
  listId: +localStorage.getItem('nova_list') || 0,
  showDone: localStorage.getItem('nova_showdone') === '1',
  lists: [], items: [], tiles: [], apps: [], config: null,
};
if (new URLSearchParams(location.search).get('token')) {
  localStorage.setItem('nova_token', state.token);
  history.replaceState(null, '', location.pathname + location.hash);
}

let toastT;
function toast(msg, err) {
  const t = $('#toast');
  t.textContent = msg; t.className = 'toast show' + (err ? ' err' : '');
  clearTimeout(toastT); toastT = setTimeout(() => t.className = 'toast', err ? 4000 : 1800);
}

async function api(method, path, body, opts = {}) {
  const headers = { 'Authorization': 'Bearer ' + state.token };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  let res;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  } catch (e) { toast('Server unreachable', true); throw e; }
  if (res.status === 401) {
    const t = prompt('Nova API token (see nova.json next to nova.exe, or the server console):', state.token);
    if (t !== null && t.trim()) { state.token = t.trim(); localStorage.setItem('nova_token', state.token); return api(method, path, body, opts); }
    throw new Error('unauthorized');
  }
  if (res.status === 204) return null;
  const ct = res.headers.get('content-type') || '';
  const data = ct.includes('json') ? await res.json() : await res.blob();
  if (!res.ok) { if (!opts.quiet) toast(data.error || ('HTTP ' + res.status), true); throw new Error(data.error || res.status); }
  return data;
}

// ---------- tabs ----------
function setTab(tab) {
  state.tab = tab; location.hash = tab;
  $$('.tabs button').forEach(b => b.classList.toggle('active', b.dataset.tab === tab));
  view.innerHTML = '';
  view.appendChild($('#t-' + tab).content.cloneNode(true));
  ({ todos: renderTodos, notes: renderNotes, remote: renderRemote, setup: renderSetup })[tab]();
}
$$('.tabs button').forEach(b => b.onclick = () => setTab(b.dataset.tab));

// ---------- status bar ----------
async function pollStatus() {
  try {
    const s = await api('GET', '/api/v1/status', undefined, { quiet: true });
    const tv = s.tv, wd = s.watchdog;
    $('#tvstate').innerHTML = tv.reachable
      ? `<b>${esc(tv.name)}</b> · ${esc(tv.power_mode)}<br><span>${esc(wd.last_active_app || '')}${wd.enabled ? '' : ' · watchdog off'}</span>`
      : `<b>TV offline</b>`;
  } catch { $('#tvstate').textContent = 'server offline'; }
}

function esc(s) { return String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])); }
function fmtDue(iso) {
  const d = new Date(iso), now = new Date();
  const sameDay = d.toDateString() === now.toDateString();
  const tom = new Date(now); tom.setDate(tom.getDate() + 1);
  const t = d.getHours() || d.getMinutes() ? ' ' + d.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }) : '';
  if (sameDay) return 'today' + t;
  if (d.toDateString() === tom.toDateString()) return 'tomorrow' + t;
  return d.toLocaleDateString([], { month: 'short', day: 'numeric' }) + t;
}

// ---------- todos ----------
async function loadLists() {
  state.lists = (await api('GET', '/api/v1/lists')).lists;
  if (!state.lists.find(l => l.id === state.listId)) state.listId = state.lists[0]?.id || 0;
  localStorage.setItem('nova_list', state.listId);
}
async function loadItems() {
  if (!state.listId) { state.items = []; return; }
  state.items = (await api('GET', `/api/v1/lists/${state.listId}/items`)).items;
}
async function renderTodos() {
  await loadLists(); await loadItems();
  if (state.tab !== 'todos') return;
  const lists = $('#lists');
  lists.innerHTML = state.lists.map(l => `<button data-id="${l.id}" class="${l.id === state.listId ? 'sel' : ''}">${esc(l.name)}<span class="cnt">${l.open_count}</span></button>`).join('');
  $$('button', lists).forEach(b => b.onclick = async () => { state.listId = +b.dataset.id; localStorage.setItem('nova_list', state.listId); await loadItems(); paintItems(); $$('button', lists).forEach(x => x.classList.toggle('sel', x === b)); });
  $('#showdone').checked = state.showDone;
  $('#showdone').onchange = e => { state.showDone = e.target.checked; localStorage.setItem('nova_showdone', state.showDone ? '1' : '0'); paintItems(); };
  $('#addform').onsubmit = async e => {
    e.preventDefault();
    const raw = $('#addtitle').value.trim(); if (!raw) return;
    const body = parseQuickAdd(raw); body.list_id = state.listId;
    await api('POST', '/api/v1/items', body);
    $('#addtitle').value = '';
    await refreshTodos();
  };
  $('#cleardone').onclick = async () => { if (confirm('Delete all completed items in this list?')) { await api('POST', `/api/v1/lists/${state.listId}/clear-done`); await refreshTodos(); } };
  $('#newlist').onclick = async () => { const n = prompt('New list name'); if (n) { const l = await api('POST', '/api/v1/lists', { name: n }); state.listId = l.id; await renderTodos(); } };
  $('#renamelist').onclick = async () => { const cur = state.lists.find(l => l.id === state.listId); const n = prompt('Rename list', cur?.name); if (n) { await api('PATCH', `/api/v1/lists/${state.listId}`, { name: n }); await renderTodos(); } };
  $('#dellist').onclick = async () => { const cur = state.lists.find(l => l.id === state.listId); if (cur && confirm(`Delete list "${cur.name}" and its ${cur.open_count + cur.done_count} items?`)) { await api('DELETE', `/api/v1/lists/${state.listId}`); state.listId = 0; await renderTodos(); } };
  paintItems();
}
async function refreshTodos() { await loadLists(); await loadItems(); if (state.tab === 'todos') { $$('#lists button').forEach(b => { const l = state.lists.find(x => x.id === +b.dataset.id); if (l) b.querySelector('.cnt').textContent = l.open_count; }); paintItems(); } }

function parseQuickAdd(raw) {
  const body = { tags: [] };
  let title = raw;
  title = title.replace(/(^|\s)#([\w-]+)/g, (m, s, t) => { body.tags.push(t); return s; });
  title = title.replace(/(^|\s)!(high|med|medium|low|[123])\b/i, (m, s, p) => { body.priority = { high: 3, med: 2, medium: 2, low: 1 }[p.toLowerCase()] || +p; return s; });
  title = title.replace(/(^|\s)@(today|tomorrow|tmrw|\d{4}-\d{2}-\d{2}|mon|tue|wed|thu|fri|sat|sun)\b/i, (m, s, w) => {
    const d = new Date(); d.setHours(18, 0, 0, 0); w = w.toLowerCase();
    if (w === 'tomorrow' || w === 'tmrw') d.setDate(d.getDate() + 1);
    else if (/^\d{4}/.test(w)) { const [y, mo, da] = w.split('-').map(Number); d.setFullYear(y, mo - 1, da); }
    else if (w !== 'today') { const names = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat']; const want = names.indexOf(w); let add = (want - d.getDay() + 7) % 7 || 7; d.setDate(d.getDate() + add); }
    body.due_at = d.toISOString(); return s;
  });
  body.title = title.replace(/\s+/g, ' ').trim() || raw;
  return body;
}

function paintItems() {
  const ul = $('#items'); if (!ul) return;
  const items = state.items.filter(i => state.showDone || !i.done);
  if (!items.length) { ul.innerHTML = `<li class="muted small" style="justify-content:center">${state.items.length ? 'All done 🎉' : 'Nothing here yet'}</li>`; return; }
  const now = Date.now();
  ul.innerHTML = items.map(i => `<li data-id="${i.id}" class="${i.done ? 'done' : ''}" draggable="true">
    <button class="chk" aria-label="toggle">${i.done ? '✓' : ''}</button>
    <div class="body"><div class="title ${i.priority ? 'p' + i.priority : ''}">${i.priority === 3 ? '‼ ' : i.priority === 2 ? '! ' : ''}${esc(i.title)}</div>
      <div class="meta">${i.due_at ? `<span class="due ${!i.done && new Date(i.due_at) < now ? 'over' : ''}">⏰ ${fmtDue(i.due_at)}</span>` : ''}${i.tags.map(t => `<span class="tag">#${esc(t)}</span>`).join('')}${i.notes ? '<span>📝</span>' : ''}</div></div>
    <button class="edit" aria-label="edit">✎</button><button class="del" aria-label="delete">×</button></li>`).join('');
  $$('li', ul).forEach(li => {
    const id = +li.dataset.id;
    $('.chk', li).onclick = async () => { const it = await api('POST', `/api/v1/items/${id}/toggle`); Object.assign(state.items.find(x => x.id === id), it); await refreshTodos(); };
    $('.del', li).onclick = async () => { await api('DELETE', `/api/v1/items/${id}`); await refreshTodos(); };
    $('.edit', li).onclick = () => editItem(state.items.find(x => x.id === id));
    li.ondragstart = e => { e.dataTransfer.setData('text/plain', id); li.style.opacity = .5; };
    li.ondragend = () => li.style.opacity = 1;
    li.ondragover = e => e.preventDefault();
    li.ondrop = async e => {
      e.preventDefault(); const from = +e.dataTransfer.getData('text/plain'); if (from === id) return;
      const order = state.items.filter(x => !x.done).map(x => x.id); const fi = order.indexOf(from), ti = order.indexOf(id);
      if (fi < 0 || ti < 0) return; order.splice(fi, 1); order.splice(ti, 0, from);
      await api('POST', '/api/v1/items/reorder', { ids: order }); await refreshTodos();
    };
  });
}

function editItem(it) {
  const dlg = document.createElement('dialog');
  const due = it.due_at ? new Date(it.due_at) : null;
  const local = due ? new Date(due.getTime() - due.getTimezoneOffset() * 60000).toISOString().slice(0, 16) : '';
  dlg.innerHTML = `<form method="dialog">
    <h3 style="margin:0;color:var(--text);text-transform:none;letter-spacing:0">Edit todo</h3>
    <input name="title" value="${esc(it.title)}" required>
    <textarea name="notes" rows="3" placeholder="Notes">${esc(it.notes || '')}</textarea>
    <label class="small muted">Due <input type="datetime-local" name="due" value="${local}"></label>
    <label class="small muted">Priority <select name="priority"><option value="0">none</option><option value="1">low</option><option value="2">medium</option><option value="3">high</option></select></label>
    <input name="tags" placeholder="tags, comma separated" value="${esc(it.tags.join(', '))}">
    <label class="small muted">List <select name="list">${state.lists.map(l => `<option value="${l.id}" ${l.id === it.list_id ? 'selected' : ''}>${esc(l.name)}</option>`).join('')}</select></label>
    <div class="row"><button value="cancel">Cancel</button><button value="save" class="primary">Save</button></div></form>`;
  document.body.appendChild(dlg);
  dlg.querySelector('[name=priority]').value = it.priority;
  dlg.onclose = async () => {
    if (dlg.returnValue === 'save') {
      const f = dlg.querySelector('form');
      const body = { title: f.title.value, notes: f.notes.value, priority: +f.priority.value, tags: f.tags.value.split(',').map(s => s.trim()).filter(Boolean), list_id: +f.list.value };
      if (f.due.value) body.due_at = new Date(f.due.value).toISOString(); else body.clear_due = true;
      await api('PATCH', `/api/v1/items/${it.id}`, body); await refreshTodos();
    }
    dlg.remove();
  };
  dlg.showModal();
}

// ---------- notes ----------
async function renderNotes() {
  const [q, n] = await Promise.all([api('GET', '/api/v1/quicktext'), api('GET', '/api/v1/notes')]);
  if (state.tab !== 'notes') return;
  $('#quicktext').value = q.text || '';
  $('#savequick').onclick = async () => { await api('PUT', '/api/v1/quicktext', { text: $('#quicktext').value }); $('#quickstate').textContent = 'saved'; setTimeout(() => $('#quickstate').textContent = '', 1500); };
  $('#noteform').onsubmit = async e => { e.preventDefault(); await api('POST', '/api/v1/notes', { title: $('#notetitle').value, body: $('#notebody').value, pinned: $('#notepinned').checked }); $('#notetitle').value = ''; $('#notebody').value = ''; renderNotes(); };
  paintNotes(n.notes);
}
function paintNotes(notes) {
  const box = $('#notes');
  box.innerHTML = notes.length ? notes.map(n => `<div class="note ${n.pinned ? 'pinned' : ''}" data-id="${n.id}">${n.title ? `<h4>${esc(n.title)}</h4>` : ''}<pre>${esc(n.body)}</pre>
    <div class="row small"><button class="link pin">${n.pinned ? 'unpin' : 'pin to TV'}</button><button class="link edit">edit</button><button class="link danger del">delete</button></div></div>`).join('') : '<p class="muted small">No notes.</p>';
  $$('.note', box).forEach(el => {
    const id = +el.dataset.id, n = notes.find(x => x.id === id);
    $('.pin', el).onclick = async () => { await api('PATCH', `/api/v1/notes/${id}`, { pinned: !n.pinned }); renderNotes(); };
    $('.del', el).onclick = async () => { if (confirm('Delete note?')) { await api('DELETE', `/api/v1/notes/${id}`); renderNotes(); } };
    $('.edit', el).onclick = async () => { const t = prompt('Title', n.title); if (t === null) return; const b = prompt('Body', n.body); if (b === null) return; await api('PATCH', `/api/v1/notes/${id}`, { title: t, body: b }); renderNotes(); };
  });
}

// ---------- remote ----------
async function renderRemote() {
  $$('[data-key]').forEach(b => b.onclick = () => api('POST', '/api/v1/tv/key/' + b.dataset.key).then(() => b.dataset.key.startsWith('Power') && toast(b.textContent)));
  $('[data-act=dashboard]').onclick = () => api('POST', '/api/v1/tv/dashboard').then(() => toast('Dashboard'));
  $('#typeform').onsubmit = async e => { e.preventDefault(); const t = $('#typetext').value; if (t) { await api('POST', '/api/v1/tv/text', { text: t }); $('#typetext').value = ''; } };
  const d = await api('GET', '/api/v1/tv/tiles');
  if (state.tab !== 'remote') return;
  state.tiles = d.tiles;
  const mk = t => `<button data-action="${t.action}" title="${esc(t.id)}">${t.icon ? `<img src="${t.icon}?token=${encodeURIComponent(state.token)}" onerror="this.remove()">` : ''}${esc(t.label)}</button>`;
  $('#inputs').innerHTML = d.tiles.filter(t => t.kind === 'input').map(mk).join('');
  $('#apps').innerHTML = d.tiles.filter(t => t.kind === 'app').map(mk).join('') || '<span class="muted small">No pinned apps (Setup tab)</span>';
  $$('[data-action]').forEach(b => b.onclick = () => api('POST', b.dataset.action).then(() => toast(b.textContent.trim())));
  if (d.apps_error) toast(d.apps_error, true);
}

// ---------- setup ----------
async function renderSetup() {
  $('#baseurl').textContent = location.origin + '/api/v1';
  $('#tokchange').onclick = () => { const t = prompt('API token', state.token); if (t) { state.token = t.trim(); localStorage.setItem('nova_token', state.token); toast('Token saved'); } };
  $('#tokreveal').onclick = () => $('#tokshow').textContent = state.token;
  $('#install').onclick = async () => {
    $('#install').disabled = true; $('#installmsg').textContent = 'Uploading to the TV…';
    try { const r = await api('POST', '/api/v1/tv/install'); $('#installmsg').textContent = r.message; $('#installmsg').style.color = r.ok ? 'var(--ok)' : 'var(--danger)'; }
    catch (e) { $('#installmsg').textContent = e.message; $('#installmsg').style.color = 'var(--danger)'; }
    $('#install').disabled = false;
  };
  $('#uninstall').onclick = async () => { if (confirm('Remove the Nova channel from the TV and stop the watchdog?')) { const r = await api('POST', '/api/v1/tv/uninstall'); $('#installmsg').textContent = r.message; renderSetup(); } };
  $('#screenshot').onclick = async () => { const b = await api('GET', '/api/v1/tv/screenshot'); const img = $('#shot'); img.src = URL.createObjectURL(b); img.hidden = false; };
  $('#savepw').onclick = async () => { await api('PATCH', '/api/v1/config', { dev_password: $('#devpw').value }); $('#devpw').value = ''; toast('Saved'); renderSetup(); };
  $('#wdsave').onclick = async () => { await api('PATCH', '/api/v1/tv/watchdog', { enabled: $('#wden').checked, delay_ms: +$('#wddelay').value }); toast('Watchdog saved'); paintWd(); };
  $('#wdpause').onclick = async () => { await api('PATCH', '/api/v1/tv/watchdog', { pause_s: 300 }); toast('Paused 5 min'); paintWd(); };
  $('#savepins').onclick = async () => {
    const pinned = $$('#pinlist input:checked').map(i => ({ id: i.value, label: i.dataset.label }));
    await api('PATCH', '/api/v1/config', { pinned_apps: pinned, show_all_apps: $('#showall').checked }); toast('Tiles saved');
  };
  const [status, cfg] = await Promise.all([api('GET', '/api/v1/status'), api('GET', '/api/v1/config')]);
  if (state.tab !== 'setup') return;
  state.config = cfg;
  $('#tvinfo').innerHTML = status.tv.reachable
    ? Object.entries(status.tv).filter(([k]) => k !== 'reachable').map(([k, v]) => `${k}: ${esc(v)}`).join('<br>') + `<br>ip: ${esc(status.tv_ip)}`
    : 'TV unreachable: ' + esc(status.tv.error);
  if (status.tv.reachable && !status.tv.developer_enabled) $('#tvinfo').innerHTML += '<br><span style="color:var(--danger)">Developer mode is OFF. Remote: Home×3, Up×2, Right, Left, Right, Left, Right.</span>';
  if (status.tv.reachable && status.tv.ecp_mode === 'limited') $('#tvinfo').innerHTML += '<br><span style="color:var(--danger)">ECP Limited: set Control by mobile apps → Network access → Default.</span>';
  $('#pwstate').textContent = cfg.tv.dev_password_set ? 'set' : 'NOT SET';
  $('#wden').checked = cfg.watchdog.enabled; $('#wddelay').value = cfg.watchdog.delay_ms;
  $('#showall').checked = cfg.show_all_apps;
  paintWd();
  try {
    const apps = (await api('GET', '/api/v1/tv/apps', undefined, { quiet: true })).apps.filter(a => a.type === 'appl');
    const pinnedIds = new Set(cfg.pinned_apps.map(p => p.id));
    $('#pinlist').innerHTML = apps.map(a => `<label><input type="checkbox" value="${a.id}" data-label="${esc(a.name)}" ${pinnedIds.has(a.id) ? 'checked' : ''}><img src="/api/v1/tv/apps/${a.id}/icon?token=${encodeURIComponent(state.token)}" onerror="this.remove()">${esc(a.name)}</label>`).join('');
  } catch { $('#pinlist').innerHTML = '<span class="muted small">App list unavailable (ECP Limited mode). Pinned: ' + cfg.pinned_apps.map(p => esc(p.label)).join(', ') + '</span>'; }
}
async function paintWd() {
  const w = await api('GET', '/api/v1/tv/watchdog');
  if ($('#wdstate')) $('#wdstate').textContent = `${w.enabled ? 'on' : 'off'}${w.paused ? ' (paused)' : ''} · active: ${w.last_active_app || '?'} · relaunches: ${w.relaunch_count}${w.last_error ? ' · ' + w.last_error : ''}`;
}

// ---------- boot ----------
setTab(state.tab);
pollStatus(); setInterval(pollStatus, 5000);
setInterval(() => { if (state.tab === 'todos' && !document.querySelector('dialog[open]')) refreshTodos().catch(() => {}); }, 15000);
})();
