'use strict';
setLang(document.documentElement.dataset.lang);
const f = document.getElementById('f'), err = document.getElementById('err');
// After a link from another site the cookie is missing in the first request only.
fetch('session').then(r => { if (r.ok) location.replace('./'); }, () => {});
f.onsubmit = async e => {
  e.preventDefault();
  const b = f.querySelector('button'); b.disabled = true; err.textContent = '';
  try {
    const r = await fetch('login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ user: f.username.value, password: f.password.value }) });
    const j = await r.json();
    if (!j.error) { location.replace('./'); return; }
    err.textContent = M(j.error); f.password.select();
  } catch { err.textContent = T('The server cannot be reached'); }
  b.disabled = false;
};
