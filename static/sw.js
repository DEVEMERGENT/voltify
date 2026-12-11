// Voltify Go service worker: sends every request a proxied page makes back
// through /go/, including ones built by JavaScript.
const OWN = p => p === '/' || p === '/index.html' || p === '/sw.js' || p === '/favicon.svg' ||
  p.startsWith('/vf/') || p === '/vf-log' || p.startsWith('/go/') || p.startsWith('/ws/');
const proxify = u => { const x = new URL(u); return '/go/' + x.protocol.slice(0, -1) + '/' + x.host + x.pathname + x.search; };
const realOf = u => { const m = u.pathname.match(/^\/go\/(https?)\/([^/]+)/); return m ? new URL(m[1] + '://' + m[2]) : null; };

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil(self.clients.claim()));

self.addEventListener('fetch', e => {
  const req = e.request, u = new URL(req.url);
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return;
  if (u.origin === self.location.origin) {
    if (OWN(u.pathname) || req.mode === 'navigate') return; // the server handles these
    e.respondWith(leaked(e, u));
    return;
  }
  if (req.mode === 'navigate') return;
  e.respondWith(via(proxify(u.href), req));
});

// "/api/x" asked for by a page at /go/https/site.com/ -> /go/https/site.com/api/x
async function leaked(e, u) {
  const c = e.clientId && await self.clients.get(e.clientId);
  let base = c && realOf(new URL(c.url));
  if (!base && self.cookieStore) {
    try { const ck = await cookieStore.get('vf_site'); if (ck) base = new URL(decodeURIComponent(ck.value)); } catch {}
  }
  if (!base) return fetch(e.request);
  return via(proxify(new URL(u.pathname + u.search, base).href), e.request);
}

async function via(url, req) {
  const init = { method: req.method, headers: req.headers, credentials: 'same-origin', redirect: 'follow', signal: req.signal };
  if (req.method !== 'GET' && req.method !== 'HEAD') init.body = await req.blob();
  try {
    const r = await fetch(url, init);
    if (r.status >= 400) swLog('http ' + r.status + ' ' + req.method + ' ' + url);
    return r;
  } catch (err) { swLog('fetch-fail ' + req.method + ' ' + url + ' ' + err); return new Response('', { status: 502 }); }
}

// Temporary debug logging to the server.
let swLogged = 0;
function swLog(m) {
  if (swLogged++ > 60) return;
  fetch('/vf-log', { method: 'POST', body: JSON.stringify({ k: 'sw', m: String(m).slice(0, 600) }) }).catch(() => {});
}
