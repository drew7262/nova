const next = new URLSearchParams(location.search).get('next') || '/';
const f = document.getElementById('f'), err = document.getElementById('err');
f.onsubmit = async e => {
  e.preventDefault();
  err.textContent = '';
  const body = { username: f.username.value, password: f.password.value };
  if (!f.code.hidden) body.code = f.code.value;
  const r = await fetch('/api/v1/auth/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  const d = await r.json().catch(() => ({}));
  if (r.ok) { localStorage.removeItem('nova_token'); location.href = next; return; }
  if (d.totp_required) { f.code.hidden = false; f.code.focus(); }
  err.textContent = d.error || (r.status === 429 ? 'Too many attempts, wait a few minutes' : 'Sign in failed');
};
document.getElementById('t').onsubmit = e => {
  e.preventDefault();
  const t = e.target.token.value.trim();
  if (t) { localStorage.setItem('nova_token', t); location.href = next; }
};
