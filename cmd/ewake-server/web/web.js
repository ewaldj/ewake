'use strict';
// Replaces the functions of the app window (Wails) in a browser.
{
  const toLogin = () => { location.replace('login'); return new Promise(() => {}); };
  const post = async (path, body, type = 'application/json') => {
    let r;
    try { r = await fetch(path, body === undefined ? {} : { method: 'POST', headers: { 'Content-Type': type }, body }); } catch { throw T('The server cannot be reached'); }
    if (r.status === 401) return toLogin();
    if (!r.ok) throw `HTTP ${r.status}`;
    const j = await r.json();
    if (j.error) throw j.error;
    return j.result;
  };
  const choose = accept => new Promise(done => {
    const i = Object.assign(document.createElement('input'), { type: 'file', accept });
    i.onchange = () => done(i.files[0]); i.oncancel = () => done(null); i.click();
  });
  // Same encodings as ReadListFile in the core
  const text = async accept => {
    const f = await choose(accept);
    if (!f) return '';
    if (f.size > 10 << 20) throw 'The file is larger than 10 MB';
    const b = new Uint8Array(await f.arrayBuffer());
    if (b[0] === 0xff && b[1] === 0xfe) return new TextDecoder('utf-16le').decode(b);
    if (b[0] === 0xfe && b[1] === 0xff) return new TextDecoder('utf-16be').decode(b);
    try { return new TextDecoder('utf-8', { fatal: true }).decode(b); } catch { return new TextDecoder('latin1').decode(b); }
  };
  window.go = {
    core: { Service: new Proxy({}, { get: (_, m) => (...a) => post('call/' + m, JSON.stringify(a)) }) },
    main: { App: {
      OpenListFile: () => text('.txt,.csv,.tsv,.lst'),
      OpenBackupFile: () => text('.json,application/json'),
      OpenKeyFile: async () => { const f = await choose(''); return f ? post('sshkey', f, 'application/octet-stream') : ''; },
      SaveBackupFile: async () => {
        const url = URL.createObjectURL(new Blob([await window.go.core.Service.CreateBackup()], { type: 'application/json' }));
        const d = new Date(), name = `ewake-backup-${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}.json`;
        Object.assign(document.createElement('a'), { href: url, download: name }).click();
        setTimeout(() => URL.revokeObjectURL(url), 60000);
        return name;
      },
      ChangePassword: (old, pw) => post('password', JSON.stringify({ old, new: pw })),
      Certificate: () => post('certificate'),
      // files: one PFX file, or certificate, chain and key as PEM files
      InstallCertificate: async (files, password) => {
        if ([...files].reduce((n, f) => n + f.size, 0) > 1 << 20) throw T('The files are too large');
        const b64 = f => new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(r.result.slice(r.result.indexOf(',') + 1)); r.onerror = () => bad(r.error); r.readAsDataURL(f); });
        return post('certificate', JSON.stringify({ files: await Promise.all([...files].map(b64)), password }));
      },
      ResetCertificate: () => post('certificate/reset', '{}'),
      SignOut: async () => { await post('logout', ''); return toLogin(); },
    } },
  };
  window.runtime = {
    BrowserOpenURL: u => { if (u.startsWith('mailto:')) location.href = u; else window.open(u, '_blank', 'noopener'); },
    EventsOn: (_, status) => {
      let timer, opened = false;
      const later = () => { clearTimeout(timer); timer = setTimeout(() => guard(reload)(), 150); };
      const connect = () => {
        const s = new EventSource('events');
        s.onopen = () => { if (opened) later(); opened = true; }; // events were missed while disconnected
        s.onmessage = e => { const m = JSON.parse(e.data); if (m.reload) later(); else status(m); };
        s.onerror = () => {
          if (s.readyState !== EventSource.CLOSED) return; // the browser tries again by itself
          fetch('session').then(r => r.status === 401 ? toLogin() : setTimeout(connect, 3000), () => setTimeout(connect, 3000));
        };
      };
      connect();
    },
  };
}
