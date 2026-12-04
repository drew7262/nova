/* Nova web UI: vanilla JS, talks to /api/v1 with a bearer token (localStorage) or a login cookie. */
(() => {
const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => [...el.querySelectorAll(s)];
const view = $('#view');
const state = {
  tab: location.hash.slice(1) || 'todos',
  token: localStorage.getItem('nova_token') || new URLSearchParams(location.search).get('token') || '',
  listId: +localStorage.getItem('nova_list') || 0,
  showDone: localStorage.getItem('nova_showdone') === '1',
  lists: [], items: [], tiles: [], apps: [], config: null, me: null, unread: 0, scripts: [],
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
function toLogin() { location.href = '/login.html?next=' + encodeURIComponent(location.pathname + location.hash); }

async function api(method, path, body, opts = {}) {
  const headers = {};
  if (state.token) headers['Authorization'] = 'Bearer ' + state.token;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  let res;
  try {
    res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  } catch (e) { toast('Server unreachable', true); throw e; }
  if (res.status === 401) { localStorage.removeItem('nova_token'); toLogin(); throw new Error('unauthorized'); }
  if (res.status === 204) return null;
  const ct = res.headers.get('content-type') || '';
  const data = ct.includes('json') ? await res.json() : await res.blob();
  if (!res.ok) { if (!opts.quiet) toast(data.error || ('HTTP ' + res.status), true); throw new Error(data.error || res.status); }
  return data;
}
// Query-string token for <img> and EventSource, which cannot send headers.
const tokq = (sep = '?') => state.token ? `${sep}token=${encodeURIComponent(state.token)}` : '';

// ---------- tabs ----------
const renderers = {};
function setTab(tab) {
  if (!$('#t-' + tab)) tab = 'todos';
  state.tab = tab; location.hash = tab;
  $$('.tabs button').forEach(b => b.classList.toggle('active', b.dataset.tab === tab));
  view.innerHTML = '';
  view.appendChild($('#t-' + tab).content.cloneNode(true));
  renderers[tab]().catch(e => console.warn(e));
}
$$('.tabs button').forEach(b => b.onclick = () => setTab(b.dataset.tab));
window.addEventListener('hashchange', () => { const t = location.hash.slice(1); if (t && t !== state.tab) setTab(t); });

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
function ago(iso) {
  if (!iso) return '';
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 45) return 'just now';
  if (s < 3600) return Math.floor(s / 60) + ' min ago';
  if (s < 86400) return Math.floor(s / 3600) + ' h ago';
  return Math.floor(s / 86400) + ' d ago';
}
// CSP forbids inline onerror handlers, so broken icons are hidden here.
function hideBrokenImages() { $$('img').forEach(img => { img.onerror = () => img.remove(); if (img.complete && img.naturalWidth === 0 && img.src) img.remove(); }); }
function fmtWhen(iso) { return iso ? new Date(iso).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }) : ''; }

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
renderers.todos = async function renderTodos() {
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
  $('#newlist').onclick = async () => { const n = prompt('New list name'); if (n) { const l = await api('POST', '/api/v1/lists', { name: n }); state.listId = l.id; await renderers.todos(); } };
  $('#renamelist').onclick = async () => { const cur = state.lists.find(l => l.id === state.listId); const n = prompt('Rename list', cur?.name); if (n) { await api('PATCH', `/api/v1/lists/${state.listId}`, { name: n }); await renderers.todos(); } };
  $('#dellist').onclick = async () => { const cur = state.lists.find(l => l.id === state.listId); if (cur && confirm(`Delete list "${cur.name}" and its ${cur.open_count + cur.done_count} items?`)) { await api('DELETE', `/api/v1/lists/${state.listId}`); state.listId = 0; await renderers.todos(); } };
  paintItems();
};
async function refreshTodos() { await loadLists(); await loadItems(); if (state.tab === 'todos' && $('#lists')) { $$('#lists button').forEach(b => { const l = state.lists.find(x => x.id === +b.dataset.id); if (l) b.querySelector('.cnt').textContent = l.open_count; }); paintItems(); } }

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
renderers.notes = async function renderNotes() {
  const [q, n] = await Promise.all([api('GET', '/api/v1/quicktext'), api('GET', '/api/v1/notes')]);
  if (state.tab !== 'notes') return;
  $('#quicktext').value = q.text || '';
  $('#savequick').onclick = async () => { await api('PUT', '/api/v1/quicktext', { text: $('#quicktext').value }); $('#quickstate').textContent = 'saved'; setTimeout(() => $('#quickstate').textContent = '', 1500); };
  $('#noteform').onsubmit = async e => { e.preventDefault(); await api('POST', '/api/v1/notes', { title: $('#notetitle').value, body: $('#notebody').value, pinned: $('#notepinned').checked }); $('#notetitle').value = ''; $('#notebody').value = ''; renderers.notes(); };
  paintNotes(n.notes);
};
function paintNotes(notes) {
  const box = $('#notes');
  box.innerHTML = notes.length ? notes.map(n => `<div class="note ${n.pinned ? 'pinned' : ''}" data-id="${n.id}">${n.title ? `<h4>${esc(n.title)}</h4>` : ''}<pre>${esc(n.body)}</pre>
    <div class="row small"><button class="link pin">${n.pinned ? 'unpin' : 'pin to TV'}</button><button class="link edit">edit</button><button class="link danger del">delete</button></div></div>`).join('') : '<p class="muted small">No notes.</p>';
  $$('.note', box).forEach(el => {
    const id = +el.dataset.id, n = notes.find(x => x.id === id);
    $('.pin', el).onclick = async () => { await api('PATCH', `/api/v1/notes/${id}`, { pinned: !n.pinned }); renderers.notes(); };
    $('.del', el).onclick = async () => { if (confirm('Delete note?')) { await api('DELETE', `/api/v1/notes/${id}`); renderers.notes(); } };
    $('.edit', el).onclick = async () => { const t = prompt('Title', n.title); if (t === null) return; const b = prompt('Body', n.body); if (b === null) return; await api('PATCH', `/api/v1/notes/${id}`, { title: t, body: b }); renderers.notes(); };
  });
}

// ---------- agent: sidecard + notifications ----------
renderers.agent = async function renderAgent() {
  const sf = $('#sideform');
  sf.onsubmit = async e => {
    e.preventDefault();
    const body = {
      headline: sf.headline.value, body: sf.body.value,
      bullets: sf.bullets.value.split('\n').map(s => s.trim()).filter(Boolean),
      rows: sf.rows.value.split('\n').map(s => s.trim()).filter(Boolean).map(l => { const i = l.indexOf(':'); return i > 0 ? { key: l.slice(0, i).trim(), value: l.slice(i + 1).trim() } : { key: l, value: '' }; }),
      timestamp: sf.timestamp.value, accent: sf.accent.value,
    };
    await api('PUT', '/api/v1/sidecard', body); toast('Sidecard sent to the TV'); paintSidecard();
  };
  $('#sideclear').onclick = async () => { if (confirm('Clear the sidecard and its feed on the TV?')) { await api('DELETE', '/api/v1/sidecard'); paintSidecard(); } };
  const ef = $('#entryform');
  ef.onsubmit = async e => { e.preventDefault(); await api('POST', '/api/v1/sidecard/entries', { title: ef.title.value, body: ef.body.value, accent: ef.accent.value }); ef.title.value = ''; ef.body.value = ''; paintSidecard(); };
  const nf = $('#notifform');
  nf.onsubmit = async e => {
    e.preventDefault();
    await api('POST', '/api/v1/notifications', { title: nf.title.value, body: nf.body.value, level: nf.level.value, fullscreen: nf.fullscreen.checked, sound: nf.sound.checked, interrupt: nf.interrupt.checked, duration_s: +nf.duration_s.value });
    nf.title.value = ''; nf.body.value = ''; toast('Sent'); paintNotifs();
  };
  $('#readall').onclick = async () => { await api('POST', '/api/v1/notifications/read-all'); paintNotifs(); };
  $('#clearnotifs').onclick = async () => { if (confirm('Delete the whole notification history?')) { await api('DELETE', '/api/v1/notifications'); paintNotifs(); } };
  $('#onlyunread').onchange = paintNotifs;
  await Promise.all([paintSidecard(), paintNotifs()]);
};
async function paintSidecard() {
  const d = await api('GET', '/api/v1/sidecard');
  const sf = $('#sideform'); if (!sf) return;
  const c = d.card || {};
  if (document.activeElement?.form !== sf) {
    sf.headline.value = c.headline || ''; sf.body.value = c.body || '';
    sf.bullets.value = (c.bullets || []).join('\n'); sf.rows.value = (c.rows || []).map(r => `${r.key}: ${r.value}`).join('\n');
    sf.timestamp.value = c.timestamp || ''; sf.accent.value = c.accent || '';
  }
  $('#sidemeta').textContent = c.updated_at ? `updated ${ago(c.updated_at)}${c.source ? ' by ' + c.source : ''}` : 'empty';
  const box = $('#entries');
  box.innerHTML = (d.entries || []).length ? d.entries.map(e => `<div class="note" data-id="${e.id}" style="border-left:4px solid ${esc(e.accent || 'var(--accent)')}"><h4>${esc(e.title)} <span class="muted small">${ago(e.created_at)}</span></h4><pre>${esc(e.body)}</pre><div class="row small"><button class="link danger del">remove</button></div></div>`).join('') : '<p class="muted small">No feed entries.</p>';
  $$('.note .del', box).forEach(b => b.onclick = async () => { await api('DELETE', `/api/v1/sidecard/entries/${b.closest('.note').dataset.id}`); paintSidecard(); });
}
async function paintNotifs() {
  const only = $('#onlyunread')?.checked;
  const d = await api('GET', '/api/v1/notifications?limit=100' + (only ? '&unread=true' : ''));
  const box = $('#notifs'); if (!box) return;
  const ns = d.notifications || [];
  const unread = ns.filter(n => !n.read_at).length;
  $('#notifcount').textContent = ns.length ? `${ns.length} shown · ${unread} unread` : '';
  box.innerHTML = ns.length ? ns.map(n => `<div class="note ${n.read_at ? '' : 'unread'}" data-id="${n.id}">
      <div class="lvl ${n.level}">${n.kind === 'alert' ? 'alert' : 'notification'} · ${n.level}${n.source ? ' · ' + esc(n.source) : ''} · ${fmtWhen(n.created_at)}</div>
      <h4>${n.icon ? esc(n.icon) + ' ' : ''}${esc(n.title)}</h4>${n.body ? `<pre>${esc(n.body)}</pre>` : ''}
      <div class="row small">${n.read_at ? '' : '<button class="link read">mark read</button>'}<button class="link again">show on TV again</button><button class="link danger del">delete</button></div></div>`).join('') : '<p class="muted small">Nothing here.</p>';
  $$('.note', box).forEach(el => {
    const id = +el.dataset.id, n = ns.find(x => x.id === id);
    $('.read', el) && ($('.read', el).onclick = async () => { await api('POST', `/api/v1/notifications/${id}/read`); paintNotifs(); });
    $('.del', el).onclick = async () => { await api('DELETE', `/api/v1/notifications/${id}`); paintNotifs(); };
    $('.again', el).onclick = async () => { await api('POST', n.kind === 'alert' ? '/api/v1/tv/alert' : '/api/v1/notifications', { title: n.title, body: n.body, level: n.level, fullscreen: n.fullscreen, sound: n.sound, duration_s: n.duration_s, icon: n.icon, color: n.color }); toast('Sent'); };
  });
}

// ---------- scripts ----------
renderers.scripts = async function renderScripts() {
  const src = $('#src'), out = $('#out');
  src.value = localStorage.getItem('nova_src') || '';
  src.oninput = () => localStorage.setItem('nova_src', src.value);
  src.onkeydown = e => { if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') $('#run').click(); };
  const show = r => {
    out.hidden = false;
    const lines = (r.log || []).map(esc);
    if (r.error) lines.push(`<span class="err">Error: ${esc(r.error)}${r.timed_out ? ' (timed out)' : ''}</span>`);
    if (r.value !== undefined && r.value !== null) lines.push('→ ' + esc(typeof r.value === 'string' ? r.value : JSON.stringify(r.value, null, 2)));
    out.innerHTML = lines.join('\n') || '(no output)';
    $('#runstate').textContent = `${r.ok ? 'ok' : 'failed'} · ${r.duration_ms} ms · ${r.host_calls} host calls`;
  };
  $('#run').onclick = async () => { $('#runstate').textContent = 'running…'; try { show(await api('POST', '/api/v1/scripts/run', { source: src.value })); } catch (e) { $('#runstate').textContent = e.message; } };
  $('#savescript').onclick = async () => {
    const name = $('#scriptname').value.trim(); if (!name) return toast('Give it a name', true);
    await api('POST', '/api/v1/scripts', { name, source: src.value }); toast('Saved'); paintScripts();
  };
  const sf = $('#schedform');
  sf.onsubmit = async e => {
    e.preventDefault();
    const body = { label: sf.label.value };
    const sid = +sf.script_id.value; if (sid) body.script_id = sid; else body.source = src.value;
    const w = sf.when.value.trim();
    if (sf.kind.value === 'every') { body.kind = 'every'; const m = /^(\d+)\s*([smhd]?)$/i.exec(w); if (!m) return toast('Use 30m, 2h, 1d or seconds', true); body.interval_s = +m[1] * ({ s: 1, m: 60, h: 3600, d: 86400 }[m[2].toLowerCase()] || 1); }
    else if (sf.kind.value === 'daily') { body.kind = 'every'; body.at_time = w; }
    else { body.kind = 'at'; const d = /^\d{1,2}:\d{2}$/.test(w) ? (() => { const x = new Date(); const [h, mi] = w.split(':'); x.setHours(+h, +mi, 0, 0); if (x < new Date()) x.setDate(x.getDate() + 1); return x; })() : new Date(w); if (isNaN(d)) return toast('Bad time', true); body.run_at = d.toISOString(); }
    await api('POST', '/api/v1/schedules', body); sf.when.value = ''; sf.label.value = ''; toast('Scheduled'); paintSchedules();
  };
  await paintScripts(); await paintSchedules();
};
async function paintScripts() {
  const d = await api('GET', '/api/v1/scripts');
  const box = $('#scriptlist'); if (!box) return;
  state.scripts = d.scripts || [];
  $('#schedscript').innerHTML = '<option value="0">editor source</option>' + state.scripts.map(s => `<option value="${s.id}">${esc(s.name)}</option>`).join('');
  box.innerHTML = state.scripts.length ? state.scripts.map(s => `<div class="note" data-id="${s.id}"><h4>${esc(s.name)} <span class="muted small">${s.last_run_at ? 'last run ' + ago(s.last_run_at) + (s.last_result ? ' · ' + esc(s.last_result.slice(0, 60)) : '') : 'never run'}</span></h4>${s.description ? `<pre>${esc(s.description)}</pre>` : ''}
    <div class="row small"><button class="link run">run</button><button class="link load">load in editor</button><button class="link danger del">delete</button></div></div>`).join('') : '<p class="muted small">No saved scripts. Write one above and save it; it then shows up under the Scripts tile on the TV.</p>';
  $$('.note', box).forEach(el => {
    const id = +el.dataset.id, s = state.scripts.find(x => x.id === id);
    $('.run', el).onclick = async () => { const r = await api('POST', `/api/v1/scripts/${id}/run`); toast(r.ok ? 'ok' + (r.value !== undefined ? ': ' + JSON.stringify(r.value) : '') : 'failed: ' + r.error, !r.ok); paintScripts(); };
    $('.load', el).onclick = () => { $('#src').value = s.source; $('#scriptname').value = s.name; localStorage.setItem('nova_src', s.source); window.scrollTo(0, 0); };
    $('.del', el).onclick = async () => { if (confirm(`Delete script "${s.name}"?`)) { await api('DELETE', `/api/v1/scripts/${id}`); paintScripts(); paintSchedules(); } };
  });
}
async function paintSchedules() {
  const d = await api('GET', '/api/v1/schedules');
  const box = $('#schedlist'); if (!box) return;
  const ss = d.schedules || [];
  const desc = s => s.kind === 'at' ? 'once ' + fmtWhen(s.run_at) : s.at_time ? 'daily at ' + s.at_time : 'every ' + (s.interval_s % 3600 === 0 ? s.interval_s / 3600 + ' h' : s.interval_s % 60 === 0 ? s.interval_s / 60 + ' min' : s.interval_s + ' s');
  box.innerHTML = ss.length ? `<table class="list">${ss.map(s => `<tr data-id="${s.id}" style="${s.enabled ? '' : 'opacity:.5'}"><td><b>${esc(s.label || (state.scripts.find(x => x.id === s.script_id)?.name) || 'inline script')}</b><br><span class="muted">${desc(s)} · next ${fmtWhen(s.next_run)}${s.last_run ? ' · last ' + ago(s.last_run) : ''}${s.last_result ? ' · ' + esc(s.last_result.slice(0, 50)) : ''}</span></td><td><button class="link tog">${s.enabled ? 'pause' : 'resume'}</button><button class="link danger del">delete</button></td></tr>`).join('')}</table>` : '<p class="muted small">No schedules.</p>';
  $$('tr', box).forEach(tr => {
    const id = +tr.dataset.id, s = ss.find(x => x.id === id);
    $('.tog', tr).onclick = async () => { await api('PATCH', `/api/v1/schedules/${id}`, { enabled: !s.enabled }); paintSchedules(); };
    $('.del', tr).onclick = async () => { await api('DELETE', `/api/v1/schedules/${id}`); paintSchedules(); };
  });
}

// ---------- remote ----------
renderers.remote = async function renderRemote() {
  $$('[data-key]').forEach(b => b.onclick = () => api('POST', '/api/v1/tv/key/' + b.dataset.key).then(() => b.dataset.key.startsWith('Power') && toast(b.textContent)));
  $('[data-act=dashboard]').onclick = () => api('POST', '/api/v1/tv/dashboard').then(() => toast('Dashboard'));
  $$('#modes [data-mode]').forEach(b => b.onclick = () => api('POST', '/api/v1/tv/mode', { mode: b.dataset.mode }).then(m => { paintMode(m); toast(m.mode === 'plane' ? 'Plane mode' : 'Dashboard'); }));
  api('GET', '/api/v1/tv/mode').then(paintMode).catch(() => {});
  $('#typeform').onsubmit = async e => { e.preventDefault(); const t = $('#typetext').value; if (t) { await api('POST', '/api/v1/tv/text', { text: t }); $('#typetext').value = ''; } };
  $('#ytform').onsubmit = async e => {
    e.preventDefault(); const v = $('#yturl').value.trim(); if (!v) return;
    const m = /(?:v=|youtu\.be\/|shorts\/|embed\/)([\w-]{11})/.exec(v); const id = m ? m[1] : v;
    await api('POST', `/api/v1/tv/launch/837?contentID=${encodeURIComponent(id)}&mediaType=video`); toast('Playing on YouTube'); $('#yturl').value = '';
  };
  const d = await api('GET', '/api/v1/tv/tiles');
  if (state.tab !== 'remote') return;
  state.tiles = d.tiles;
  const mk = t => `<button data-action="${esc(t.action)}" title="${esc(t.id)}">${t.icon ? `<img src="${t.icon}${tokq()}" alt="">` : ''}${esc(t.label)}</button>`;
  $('#inputs').innerHTML = d.tiles.filter(t => t.kind === 'input').map(mk).join('');
  $('#apps').innerHTML = d.tiles.filter(t => t.kind === 'app').map(mk).join('') || '<span class="muted small">No pinned apps (Setup tab)</span>';
  $$('[data-action]').forEach(b => b.onclick = () => api('POST', b.dataset.action).then(() => toast(b.textContent.trim())));
  hideBrokenImages();
  if (d.apps_error) toast(d.apps_error, true);
};

function paintMode(m) {
  if (!$('#modes') || !m) return;
  $$('#modes [data-mode]').forEach(b => b.classList.toggle('sel', b.dataset.mode === m.mode));
  const mi = m.mirror;
  $('#modestate').textContent = mi ? `${mi.name}${mi.ready ? ' · live' : mi.running ? ' · starting' : ' · stopped'}${mi.stream ? ` · ${mi.stream_fps} fps stream` : ' · JPEG frames'}${mi.error ? ' · ' + mi.error : ''}` : 'no mirror configured (Setup > Plane)';
}

// ---------- setup ----------
renderers.setup = async function renderSetup() {
  $('#baseurl').textContent = location.origin + '/api/v1';
  $('#mcpurl').textContent = location.origin + '/mcp';
  $('#ziplink').href = '/channel.zip' + tokq();
  $('#logout').onclick = async () => { localStorage.removeItem('nova_token'); try { await api('POST', '/api/v1/auth/logout'); } catch {} toLogin(); };
  $('#tokchange').onclick = () => { const t = prompt('API token', state.token); if (t) { state.token = t.trim(); localStorage.setItem('nova_token', state.token); toast('Token saved'); } };
  $('#tokreveal').onclick = () => $('#tokshow').textContent = state.token || '(signed in with a user account)';
  const status = await api('GET', '/api/v1/status');
  if (state.tab !== 'setup') return;
  $('#tvinfo').innerHTML = status.tv.reachable
    ? Object.entries(status.tv).filter(([k]) => k !== 'reachable').map(([k, v]) => `${k}: ${esc(v)}`).join('<br>') + `<br>ip: ${esc(status.tv_ip)}`
    : 'TV unreachable: ' + esc(status.tv.error);
  if (status.tv.reachable && !status.tv.developer_enabled) $('#tvinfo').innerHTML += '<br><span style="color:var(--danger)">Developer mode is OFF. Remote: Home×3, Up×2, Right, Left, Right, Left, Right.</span>';
  if (status.tv.reachable && status.tv.ecp_mode === 'limited') $('#tvinfo').innerHTML += '<br><span style="color:var(--danger)">ECP Limited: set Control by mobile apps → Network access → Default.</span>';
  if (state.me?.role !== 'admin') {
    $('#pwform2').onsubmit = async e => { e.preventDefault(); const f = e.target; await api('POST', '/api/v1/auth/password', { current: f.current.value, new: f.new.value }); f.reset(); toast('Password changed'); };
    return;
  }

  $('#install').onclick = async () => {
    $('#install').disabled = true; $('#installmsg').textContent = 'Uploading to the TV…';
    try { const r = await api('POST', '/api/v1/tv/install'); $('#installmsg').textContent = r.message; $('#installmsg').style.color = r.ok ? 'var(--ok)' : 'var(--danger)'; }
    catch (e) { $('#installmsg').textContent = e.message; $('#installmsg').style.color = 'var(--danger)'; }
    $('#install').disabled = false;
  };
  $('#uninstall').onclick = async () => { if (confirm('Remove the Nova channel from the TV and stop the watchdog?')) { const r = await api('POST', '/api/v1/tv/uninstall'); $('#installmsg').textContent = r.message; renderers.setup(); } };
  $('#screenshot').onclick = async () => { const b = await api('GET', '/api/v1/tv/screenshot'); const img = $('#shot'); img.src = URL.createObjectURL(b); img.hidden = false; };
  $('#savepw').onclick = async () => { await api('PATCH', '/api/v1/config', { dev_password: $('#devpw').value }); $('#devpw').value = ''; toast('Saved'); renderers.setup(); };
  $('#wdsave').onclick = async () => { await api('PATCH', '/api/v1/tv/watchdog', { enabled: $('#wden').checked, delay_ms: +$('#wddelay').value }); toast('Watchdog saved'); paintWd(); };
  $('#wdpause').onclick = async () => { await api('PATCH', '/api/v1/tv/watchdog', { pause_s: 300 }); toast('Paused 5 min'); paintWd(); };
  $('#savepins').onclick = async () => {
    const pinned = $$('#pinlist input:checked').map(i => ({ id: i.value, label: i.dataset.label }));
    $('#deeplinks').value.split('\n').map(l => l.split('|').map(s => s.trim())).filter(p => p[0] && p[1]).forEach(p => pinned.push({ id: p[0], label: p[1], content_id: p[2] || '', media_type: p[3] || '' }));
    await api('PATCH', '/api/v1/config', { pinned_apps: pinned, show_all_apps: $('#showall').checked }); toast('Tiles saved');
  };
  const cfg = await api('GET', '/api/v1/config');
  if (state.tab !== 'setup') return;
  state.config = cfg;
  $('#pwstate').textContent = cfg.tv.dev_password_set ? 'set' : 'NOT SET';
  $('#wden').checked = cfg.watchdog.enabled; $('#wddelay').value = cfg.watchdog.delay_ms;
  $('#showall').checked = cfg.show_all_apps;
  $('#deeplinks').value = cfg.pinned_apps.filter(p => p.content_id).map(p => [p.id, p.label, p.content_id, p.media_type || ''].join(' | ')).join('\n');
  paintWd();
  try {
    const apps = (await api('GET', '/api/v1/tv/apps', undefined, { quiet: true })).apps.filter(a => a.type === 'appl');
    const pinnedIds = new Set(cfg.pinned_apps.filter(p => !p.content_id).map(p => p.id));
    $('#pinlist').innerHTML = apps.map(a => `<label><input type="checkbox" value="${a.id}" data-label="${esc(a.name)}" ${pinnedIds.has(a.id) ? 'checked' : ''}><img src="/api/v1/tv/apps/${a.id}/icon${tokq()}" alt="">${esc(a.name)}</label>`).join('');
    hideBrokenImages();
  } catch { $('#pinlist').innerHTML = '<span class="muted small">App list unavailable (ECP Limited mode). Pinned: ' + cfg.pinned_apps.map(p => esc(p.label)).join(', ') + '</span>'; }

  // YouTube
  const y = cfg.youtube;
  $('#ytkey').placeholder = y.api_key_set ? 'API key (set)' : 'API key';
  $('#ytregion').value = y.region || 'US'; $('#ytcid').value = y.client_id || '';
  $('#ytsecret').placeholder = y.client_secret_set ? 'client secret (set)' : 'client secret';
  $('#ytchannels').value = (y.channels || []).map(c => `${c.id} | ${c.label}`).join('\n');
  const ytStateText = async () => { const st = (await api('GET', '/api/v1/youtube/status')).status; $('#ytstate').textContent = `${st.api_key ? 'key ok' : 'no key'} · ${st.oauth ? 'signed in' : st.oauth_ready ? 'not signed in' : 'no OAuth client'}`; return st; };
  ytStateText();
  $('#ytsave').onclick = async () => {
    const yt = { region: $('#ytregion').value, channels: $('#ytchannels').value.split('\n').map(l => l.split('|').map(s => s.trim())).filter(p => p[0]).map(p => ({ id: p[0], label: p[1] || p[0] })) };
    if ($('#ytkey').value) yt.api_key = $('#ytkey').value; if ($('#ytcid').value !== y.client_id) yt.client_id = $('#ytcid').value; if ($('#ytsecret').value) yt.client_secret = $('#ytsecret').value;
    await api('PATCH', '/api/v1/config', { youtube: yt }); toast('YouTube settings saved'); renderers.setup();
  };
  $('#ytsignin').onclick = async () => {
    const a = await api('POST', '/api/v1/youtube/auth/start');
    const box = $('#ytcode'); box.hidden = false;
    box.innerHTML = `Open <a href="${esc(a.verification_url)}" target="_blank">${esc(a.verification_url)}</a> and enter code <code>${esc(a.user_code)}</code>. Waiting…`;
    const iv = setInterval(async () => {
      try { const p = await api('GET', '/api/v1/youtube/auth/poll', undefined, { quiet: true }); if (p.done) { clearInterval(iv); box.textContent = 'Signed in.'; ytStateText(); } }
      catch (e) { clearInterval(iv); box.textContent = 'Sign-in failed: ' + e.message; }
    }, (a.interval || 5) * 1000);
  };
  $('#ytsignout').onclick = async () => { await api('DELETE', '/api/v1/youtube/auth'); toast('Signed out'); ytStateText(); };

  // Plane mode
  let plTimer;
  const paintPlane = async () => {
    const pc = await api('GET', '/api/v1/config/plane');
    const m = pc.mirrors[0] || { name: 'kauslive', url: '', interval_sec: 1, quality: 75, enabled: false, stream_fps: 30, stream_width: 1280, stream_kbps: 4000 };
    $('#plurl').value = m.url; $('#plenabled').checked = !!m.enabled; $('#plinterval').value = m.interval_sec; $('#plquality').value = m.quality;
    $('#plfps').value = m.stream_fps; $('#plwidth').value = m.stream_width; $('#plkbps').value = m.stream_kbps;
    $('#plidle').value = pc.plane_mode_idle_minutes; $('#plbrowser').value = pc.browser_path || ''; $('#plffmpeg').value = pc.ffmpeg_path || '';
    const sc = pc.sidecar; $('#scx').value = sc.x; $('#scy').value = sc.y; $('#scw').value = sc.w; $('#sch').value = sc.h; $('#scalpha').value = sc.alpha;
    $('#plstate').textContent = 'browser: ' + (pc.browser || 'NOT FOUND (install Microsoft Edge or set a path)') + ' · ffmpeg: ' + (pc.ffmpeg || 'NOT FOUND (JPEG frames only; put ffmpeg.exe next to nova.exe)');
    const refresh = async () => {
      if (state.tab !== 'setup' || !document.body.contains($('#plpreview'))) { clearInterval(plTimer); return; }
      try {
        const st = await api('GET', '/api/v1/mirror/status', undefined, { quiet: true });
        const s = st.mirrors.find(x => x.name === m.name) || st.mirrors[0];
        if (s) $('#plstate').textContent = `${s.name}: ${s.running ? (s.ready ? 'live' : 'starting') : s.enabled ? 'stopped' : 'disabled'} · ${s.frames} frames · ${(s.bytes / 1024).toFixed(0)} KB · restarts ${s.restarts}${s.last_error ? ' · ' + s.last_error : ''} · stream ${s.streaming ? `${s.stream_fps} fps H.264 (page repaints ${s.capture_fps.toFixed(0)}/s)` : s.stream_error ? 'OFF: ' + s.stream_error : s.stream_fps ? 'starting' : 'disabled'} · browser ${st.browser || 'not found'}`;
        const img = $('#plpreview');
        if (s && s.ready) {
          const r = await fetch(`/api/v1/mirror/${s.name}/frame.jpg`, { headers: state.token ? { Authorization: 'Bearer ' + state.token } : {} });
          if (r.ok) { const u = URL.createObjectURL(await r.blob()); if (img.src.startsWith('blob:')) URL.revokeObjectURL(img.src); img.src = u; img.hidden = false; }
          const box = $('#plsidecar'), k = img.clientWidth / 1920;
          if (k > 0) { box.hidden = false; box.style.left = (+$('#scx').value * k) + 'px'; box.style.top = (+$('#scy').value * k) + 'px'; box.style.width = (+$('#scw').value * k) + 'px'; box.style.height = (+$('#sch').value * k) + 'px'; box.style.opacity = $('#scalpha').value; }
        } else { img.hidden = true; $('#plsidecar').hidden = true; }
      } catch {}
    };
    clearInterval(plTimer); plTimer = setInterval(refresh, 2000); refresh();
  };
  $('#plsave').onclick = async () => {
    const body = {
      mirrors: [{ name: 'kauslive', url: $('#plurl').value.trim(), interval_sec: +$('#plinterval').value, quality: +$('#plquality').value, enabled: $('#plenabled').checked,
        stream_fps: +$('#plfps').value, stream_width: +$('#plwidth').value, stream_kbps: +$('#plkbps').value }],
      plane_mode_idle_minutes: +$('#plidle').value, browser_path: $('#plbrowser').value.trim(), ffmpeg_path: $('#plffmpeg').value.trim(),
      sidecar: { x: +$('#scx').value, y: +$('#scy').value, w: +$('#scw').value, h: +$('#sch').value, alpha: +$('#scalpha').value },
    };
    if (!body.mirrors[0].url) body.mirrors = [];
    await api('PATCH', '/api/v1/config/plane', body); toast('Plane settings saved'); paintPlane();
  };
  paintPlane();

  // Access
  const paintAccess = async () => {
    const [u, t] = await Promise.all([api('GET', '/api/v1/auth/users'), api('GET', '/api/v1/auth/tokens')]);
    $('#users').innerHTML = u.users.length ? `<table class="list">${u.users.map(x => `<tr data-id="${x.id}"><td><b>${esc(x.username)}</b> <span class="muted">${x.role}${x.last_login_at ? ' · last login ' + ago(x.last_login_at) : ''}</span></td><td><button class="link pw">set password</button><button class="link danger del">delete</button></td></tr>`).join('')}</table>` : '<p class="muted">No users yet. Add one so you (or an agent) can sign in with a password instead of the token.</p>';
    $$('#users tr').forEach(tr => {
      const id = +tr.dataset.id;
      $('.pw', tr).onclick = async () => { const p = prompt('New password (4+ chars)'); if (p) { await api('PATCH', `/api/v1/auth/users/${id}`, { password: p }); toast('Password set'); } };
      $('.del', tr).onclick = async () => { if (confirm('Delete this user?')) { await api('DELETE', `/api/v1/auth/users/${id}`); paintAccess(); } };
    });
    $('#tokens').innerHTML = `<table class="list">${t.tokens.map(x => `<tr data-id="${x.id}"><td><b>${esc(x.name)}</b> <span class="muted mono">${esc(x.prefix)}…</span> <span class="muted">${x.role}${x.last_used_at ? ' · used ' + ago(x.last_used_at) : ' · never used'}</span></td><td><button class="link danger del">revoke</button></td></tr>`).join('')}${t.master_token_set ? '<tr><td><b>master</b> <span class="muted">admin · from nova.json</span></td><td></td></tr>' : ''}</table>`;
    $$('#tokens tr[data-id]').forEach(tr => $('.del', tr).onclick = async () => { if (confirm('Revoke this token?')) { await api('DELETE', `/api/v1/auth/tokens/${tr.dataset.id}`); paintAccess(); } });
  };
  $('#pwform').onsubmit = async e => {
    e.preventDefault(); const f = e.target;
    if (f.new.value !== f.again.value) return toast('New passwords differ', true);
    await api('POST', '/api/v1/auth/password', { current: f.current.value, new: f.new.value }); f.reset(); toast('Password changed');
  };
  const paintTotp = () => { $('#totpstate').textContent = state.me.totp_enabled ? '2FA is on for ' + state.me.name : '2FA is off for ' + state.me.name; $('#totpon').hidden = !!state.me.totp_enabled; $('#totpoff').hidden = !state.me.totp_enabled; };
  if (state.me.via === 'session') { paintTotp(); } else { $('#totpstate').textContent = '2FA and password change apply to username sign-in (you are using a token).'; $('#totpon').hidden = $('#totpoff').hidden = $('#pwform').hidden = true; }
  $('#totpon').onclick = async () => {
    const r = await api('POST', '/api/v1/auth/totp/setup');
    const box = $('#totpbox'); box.hidden = false;
    box.innerHTML = `Add this to your authenticator app, then enter a code:<br><code>${esc(r.secret)}</code><br><a href="${esc(r.otpauth_url)}">${esc(r.otpauth_url)}</a><br><input id="totpcode" inputmode="numeric" placeholder="123456" style="width:8em"> <button id="totpconfirm" class="primary">Enable</button>`;
    $('#totpconfirm').onclick = async () => { await api('POST', '/api/v1/auth/totp/confirm', { code: $('#totpcode').value }); state.me.totp_enabled = true; box.hidden = true; paintTotp(); toast('2FA enabled'); };
  };
  $('#totpoff').onclick = async () => { const p = prompt('Your password'); if (!p) return; const c = prompt('Current 2FA code'); if (!c) return; await api('POST', '/api/v1/auth/totp/disable', { password: p, code: c }); state.me.totp_enabled = false; paintTotp(); toast('2FA disabled'); };
  $('#userform').onsubmit = async e => { e.preventDefault(); const f = e.target; await api('POST', '/api/v1/auth/users', { username: f.username.value, password: f.password.value, role: f.role.value }); f.reset(); toast('User added'); paintAccess(); };
  $('#tokform').onsubmit = async e => {
    e.preventDefault(); const f = e.target;
    const r = await api('POST', '/api/v1/auth/tokens', { name: f.name.value, role: f.role.value }); f.reset();
    const box = $('#newtoken'); box.hidden = false; box.innerHTML = `New token for <b>${esc(r.token.name)}</b> (${r.token.role}), copy it now, it is not shown again:<br><code>${esc(r.value)}</code>`;
    paintAccess();
  };
  paintAccess();

  // Updates
  const paintUpd = async (st) => {
    st = st || await api('GET', '/api/v1/update');
    $('#updstate').innerHTML = `version ${esc(st.current)}${st.latest ? ' · latest ' + esc(st.latest) : ''}${st.update_available ? ' · <b style="color:var(--ok)">update available</b>' : st.latest ? ' · up to date' : ''}${st.last_check && !st.last_check.startsWith('0001') ? '<br>checked ' + ago(st.last_check) : ''}${st.error ? '<br><span style="color:var(--danger)">' + esc(st.error) + '</span>' : ''}${st.message ? '<br>' + esc(st.message) : ''}${st.rolled_back ? '<br><span style="color:var(--danger)">rolled back from ' + esc(st.rolled_back) + '</span>' : ''}${st.in_quiet_hours ? '<br>quiet hours now' : ''}`;
    $('#updnotes').hidden = !st.release_notes; $('#updnotes').textContent = (st.release_notes || '').slice(0, 1500);
    $('#updapply').hidden = !st.update_available; $('#updapply').disabled = st.in_progress;
    $('#updauto').checked = st.auto; $('#updquiet').value = st.quiet_hours || ''; $('#updrepo').value = st.repo || '';
  };
  $('#updcheck').onclick = async () => { $('#updcheck').disabled = true; try { await paintUpd(await api('POST', '/api/v1/update/check')); } finally { $('#updcheck').disabled = false; } };
  $('#updapply').onclick = async () => { if (confirm('Download and install the latest release? Nova restarts; the channel is pushed to the TV afterwards.')) { const st = await api('POST', '/api/v1/update/apply'); paintUpd(st); toast('Updating… this page reconnects in a moment'); setTimeout(() => location.reload(), 25000); } };
  $('#updsave').onclick = async () => { await paintUpd(await api('PATCH', '/api/v1/update', { auto: $('#updauto').checked, quiet_hours: $('#updquiet').value })); toast('Saved'); };
  $('#updrepo_save').onclick = async () => { const b = { repo: $('#updrepo').value }; if ($('#updtoken').value) b.token = $('#updtoken').value; await paintUpd(await api('PATCH', '/api/v1/update', b)); $('#updtoken').value = ''; toast('Saved'); };
  paintUpd();
  try { const s = await api('GET', '/api/v1/service', undefined, { quiet: true }); $('#svcstate').textContent = `windows service: ${s.status}${s.running_as_service ? ' (this process)' : ' · this process runs in a console; install with: nova.exe service install'}`; } catch {}
};
async function paintWd() {
  const w = await api('GET', '/api/v1/tv/watchdog');
  if ($('#wdstate')) $('#wdstate').textContent = `${w.enabled ? 'on' : 'off'}${w.paused ? ' (paused)' : ''} · active: ${w.last_active_app || '?'} · relaunches: ${w.relaunch_count}${w.last_error ? ' · ' + w.last_error : ''}`;
}

// ---------- live events (SSE) ----------
function liveToast(n) {
  const box = $('#livetoasts');
  const el = document.createElement('div');
  el.className = 'lt ' + (n.level || 'info');
  if (n.color) el.style.borderColor = n.color;
  el.innerHTML = `<b>${n.icon ? esc(n.icon) + ' ' : ''}${esc(n.title)}</b><span>${esc(n.body || '')}</span>`;
  el.onclick = () => { el.remove(); api('POST', `/api/v1/notifications/${n.id}/read`).catch(() => {}); };
  box.prepend(el);
  while (box.children.length > 4) box.lastChild.remove();
  setTimeout(() => el.remove(), Math.min(Math.max((n.duration_s || 10), 4), 30) * 1000);
}
async function refreshUnread() {
  try {
    const d = await api('GET', '/api/v1/notifications?unread=true&limit=99', undefined, { quiet: true });
    state.unread = (d.notifications || []).length;
    const b = $('#unreadbadge'); b.hidden = !state.unread; b.textContent = state.unread;
  } catch {}
}
function connectEvents() {
  let since = 0, es;
  const open = () => {
    es = new EventSource(`/api/v1/events/stream?since=${since}${tokq('&')}`);
    const on = (type, fn) => es.addEventListener(type, e => { since = +e.lastEventId || since; fn(JSON.parse(e.data)); });
    on('notification', ev => { liveToast(ev.data); refreshUnread(); if (state.tab === 'agent') paintNotifs().catch(() => {}); });
    on('notification_read', () => { refreshUnread(); if (state.tab === 'agent') paintNotifs().catch(() => {}); });
    on('notification_dismiss', () => { refreshUnread(); if (state.tab === 'agent') paintNotifs().catch(() => {}); });
    on('sidecard', () => { if (state.tab === 'agent') paintSidecard().catch(() => {}); });
    on('mode', ev => { if (state.tab === 'remote') paintMode(ev.data); });
    on('data', ev => {
      const k = ev.data?.kind || '';
      if (state.tab === 'todos' && /list|item|quicktext/.test(k) && !document.querySelector('dialog[open]') && document.activeElement?.id !== 'addtitle') refreshTodos().catch(() => {});
      if (state.tab === 'notes' && /note|quicktext/.test(k) && document.activeElement?.tagName !== 'TEXTAREA') renderers.notes().catch(() => {});
      if (state.tab === 'scripts' && k === 'scripts') { paintScripts().catch(() => {}); paintSchedules().catch(() => {}); }
    });
    es.onerror = () => { es.close(); setTimeout(open, 5000); };
  };
  open();
}

// First login with a temporary password: nothing else works until it is changed.
function forcePasswordChange() {
  return new Promise(resolve => {
    const dlg = document.createElement('dialog');
    dlg.innerHTML = `<form method="dialog"><h3 style="margin:0;color:var(--text);text-transform:none;letter-spacing:0">Choose a new password</h3>
      <p class="small muted">Your password is temporary. Pick a new one (8+ characters) to continue.</p>
      <input name="current" type="password" placeholder="Temporary password" autocomplete="current-password" required>
      <input name="new" type="password" placeholder="New password" autocomplete="new-password" minlength="8" required>
      <input name="again" type="password" placeholder="New password again" autocomplete="new-password" required>
      <div class="err small" style="color:var(--danger);min-height:1.2em"></div>
      <div class="row"><button value="save" class="primary">Save</button></div></form>`;
    document.body.appendChild(dlg);
    const f = dlg.querySelector('form');
    f.onsubmit = async e => {
      e.preventDefault();
      if (f.new.value !== f.again.value) { f.querySelector('.err').textContent = 'Passwords differ'; return; }
      try { await api('POST', '/api/v1/auth/password', { current: f.current.value, new: f.new.value }); }
      catch (err) { f.querySelector('.err').textContent = err.message; return; }
      dlg.close(); dlg.remove(); state.me.must_change_password = false; toast('Password changed'); resolve();
    };
    dlg.oncancel = e => e.preventDefault();
    dlg.showModal();
  });
}

// ---------- boot ----------
(async () => {
  try { state.me = await api('GET', '/api/v1/auth/me', undefined, { quiet: true }); } catch { return; }
  $('#who').textContent = `${state.me.name} · ${state.me.role}`;
  document.body.classList.toggle('agent', state.me.role !== 'admin');
  if (state.me.must_change_password) { await forcePasswordChange(); }
  setTab(state.tab);
  pollStatus(); setInterval(pollStatus, 5000);
  refreshUnread();
  connectEvents();
})();
})();
