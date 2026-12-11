// Runs first in every proxied page: keeps links, popups, history, sockets
// and cookies inside the proxy.
(() => {
  const me = document.currentScript;
  const REAL = new URL(me.dataset.url);
  me.remove();
  const ORIGIN = location.origin;
  const PREFIX = '/go/' + REAL.protocol.slice(0, -1) + '/' + REAL.host;
  const mine = p => /^\/(go|ws|vf)\//.test(p);
  const TOP = window.top === window;

  // Temporary: report page errors to the server log (for debugging sites).
  const _beaconRaw = navigator.sendBeacon && navigator.sendBeacon.bind(navigator);
  let reported = 0;
  const report = (kind, msg) => {
    if (!_beaconRaw || reported++ > 40) return;
    _beaconRaw('/vf-log', JSON.stringify({ k: kind, site: REAL.href, top: TOP, m: String(msg).slice(0, 600) }));
  };
  addEventListener('error', e => {
    if (e.error || e.message) report('error', (e.message || '') + ' @ ' + (e.filename || '') + ':' + (e.lineno || '') + ' ' + (e.error && e.error.stack || '').slice(0, 300));
    else if (e.target && e.target !== window) report('load-fail', e.target.tagName + ' ' + (e.target.src || e.target.href || ''));
  }, true);
  addEventListener('unhandledrejection', e => report('rejection', e.reason && (e.reason.stack || e.reason.message) || e.reason));
  addEventListener('load', () => setTimeout(() => report('loaded', 'body children=' + (document.body ? document.body.children.length : -1) + ' text=' + (document.body ? document.body.innerText.length : -1)), 3000));

  // Single-page apps (TikTok, YouTube...) route on location.pathname, so the
  // address bar shows the real path ("/foryou", not "/go/https/www.tiktok.com/foryou").
  // The vf_site cookie tells the server and service worker which site a
  // plain path like "/foryou" belongs to.
  if (TOP) {
    document.cookie = 'vf_site=' + encodeURIComponent(REAL.origin) + '; path=/; samesite=lax' +
      (location.protocol === 'https:' ? '; secure' : '');
    history.replaceState(history.state, '', REAL.pathname + REAL.search + location.hash);
  }
  // A URL for pushState/replaceState -> the real-path form used in the address bar.
  const realPath = (u) => {
    let x;
    try { x = new URL(String(u), document.baseURI); } catch { return u; }
    if (x.origin === ORIGIN) {
      const m = x.pathname.match(/^\/go\/https?\/[^/]+(\/.*)?$/);
      return (m ? (m[1] || '/') : x.pathname) + x.search + x.hash;
    }
    if (x.origin === REAL.origin) return x.pathname + x.search + x.hash;
    return u;
  };

  // Any URL the page uses -> its proxy URL.
  const proxify = (u) => {
    if (u == null) return u;
    let x;
    try { x = new URL(String(u), document.baseURI); } catch { return u; }
    if (x.origin === ORIGIN) {
      if (mine(x.pathname)) return x.href;
      x = new URL(x.pathname + x.search + x.hash, REAL);
    }
    if (!/^https?:$/.test(x.protocol)) return u;
    return ORIGIN + '/go/' + x.protocol.slice(0, -1) + '/' + x.host + x.pathname + x.search + x.hash;
  };

  if ('serviceWorker' in navigator && !navigator.serviceWorker.controller) {
    navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch(() => {});
  }

  // Requests (backup for when the service worker isn't running yet).
  const _fetch = window.fetch;
  window.fetch = function (input, init) {
    if (typeof input === 'string' || input instanceof URL) input = proxify(input);
    return _fetch.call(this, input, init);
  };
  const _open = XMLHttpRequest.prototype.open;
  XMLHttpRequest.prototype.open = function (m, u, ...rest) { return _open.call(this, m, proxify(u), ...rest); };
  if (navigator.sendBeacon) {
    const _beacon = navigator.sendBeacon.bind(navigator);
    navigator.sendBeacon = (u, d) => _beacon(proxify(u), d);
  }

  // Popups and history.
  const _wopen = window.open;
  window.open = function (u, ...rest) { return _wopen.call(this, u ? proxify(u) : u, ...rest); };
  for (const k of ['pushState', 'replaceState']) {
    const orig = history[k];
    history[k] = function (s, t, u) { return orig.call(this, s, t, u == null ? u : (TOP ? realPath(u) : proxify(u))); };
  }

  // Navigations that slip past the rewriting (e.g. location.href = "https://...").
  // Reload-loop guard: some sites see the proxy's address, decide it's wrong
  // and send the page to itself again, forever. If this page has loaded 3+
  // times in 20s, block navigations the page starts on its own (clicks still work).
  const here = location.href.split('#')[0];
  let loads = {};
  try { loads = JSON.parse(sessionStorage.getItem('vf-loads') || '{}'); } catch {}
  const now = Date.now();
  for (const k in loads) {
    loads[k] = (Array.isArray(loads[k]) ? loads[k] : []).filter(t => now - t < 20000);
    if (!loads[k].length) delete loads[k];
  }
  (loads[here] = loads[here] || []).push(now);
  try { sessionStorage.setItem('vf-loads', JSON.stringify(loads)); } catch {}
  const stuck = loads[here].length >= 3;
  if (stuck) console.info('[Voltify] reload loop stopped on', REAL.href);

  if (window.navigation) {
    navigation.addEventListener('navigate', e => {
      if (!e.cancelable || e.hashChange || e.downloadRequest != null) return;
      if (stuck && !e.userInitiated && !e.destination.sameDocument) { e.preventDefault(); return; }
      if (e.formData || e.destination.sameDocument) return;
      const d = e.destination.url, p = proxify(d);
      if (p !== d) { e.preventDefault(); location.href = p; }
    });
  }
  const fixLink = e => {
    const a = e.target.closest && e.target.closest('a[href]');
    if (a) { const p = proxify(a.href); if (p !== a.href) a.href = p; }
  };
  document.addEventListener('click', fixLink, true);
  document.addEventListener('auxclick', fixLink, true);
  document.addEventListener('submit', e => {
    const f = e.target; const p = proxify(f.action);
    if (p !== f.action) f.action = p;
  }, true);

  // WebSockets -> /ws/<scheme>/<host>/<path>
  const WS = window.WebSocket;
  window.WebSocket = new Proxy(WS, {
    construct(T, [u, protocols]) {
      let x = new URL(String(u), document.baseURI);
      if (x.host === location.host && !x.pathname.startsWith('/ws/')) x = new URL(x.pathname + x.search, REAL);
      const scheme = { 'http:': 'ws', 'https:': 'wss', 'ws:': 'ws', 'wss:': 'wss' }[x.protocol];
      const target = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/ws/' + scheme + '/' + x.host + x.pathname + x.search;
      return protocols === undefined ? new T(target) : new T(target, protocols);
    }
  });

  // Cookies set by scripts stay in this site's folder.
  const cd = Object.getOwnPropertyDescriptor(Document.prototype, 'cookie');
  if (cd && cd.configurable) {
    Object.defineProperty(Document.prototype, 'cookie', {
      configurable: true,
      get() { return cd.get.call(this).replace(/(^|;\s*)vfHost_/g, '$1__Host-'); },
      set(v) {
        v = String(v).replace(/^\s*__Host-/, 'vfHost_').replace(/;\s*domain=[^;]*/ig, '');
        if (/;\s*path=/i.test(v)) v = v.replace(/(;\s*path=)([^;]*)/i, (m, a, p) => a + PREFIX + (p.trim().startsWith('/') ? p.trim() : '/' + p.trim()));
        if (location.protocol !== 'https:') v = v.replace(/;\s*secure\b/ig, '').replace(/;\s*samesite=none/ig, '; samesite=lax');
        cd.set.call(this, v);
      }
    });
  }
})();
