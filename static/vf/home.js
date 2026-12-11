const input = document.getElementById('go-input');

// What was typed -> a real URL (or a search).
function toURL(q) {
  q = q.trim();
  if (/^https?:\/\//i.test(q)) return q;
  if (/^[\w-]+(\.[\w-]+)+(:\d+)?(\/\S*)?$/.test(q)) return 'https://' + q;
  return 'https://duckduckgo.com/html/?q=' + encodeURIComponent(q);
}
function proxify(u) {
  const x = new URL(u);
  return '/go/' + x.protocol.slice(0, -1) + '/' + x.host + x.pathname + x.search + x.hash;
}

const ready = 'serviceWorker' in navigator
  ? navigator.serviceWorker.register('/sw.js', { scope: '/' }).then(() => navigator.serviceWorker.ready).catch(() => {})
  : Promise.resolve();

async function go(q) {
  if (!q.trim()) return;
  if (await vfCheckNoAdCode(q)) {
    input.value = '';
    input.placeholder = 'Ads off on this browser ✓';
    return;
  }
  let url;
  try { url = toURL(q); new URL(url); } catch { return; }
  const recent = JSON.parse(localStorage.getItem('vf-recent') || '[]').filter(r => r !== url);
  recent.unshift(url);
  localStorage.setItem('vf-recent', JSON.stringify(recent.slice(0, 6)));
  await vfShowAd();
  await Promise.race([ready, new Promise(r => setTimeout(r, 2000))]);
  location.href = proxify(url);
}

document.getElementById('go-form').addEventListener('submit', e => { e.preventDefault(); go(input.value); });
document.querySelectorAll('[data-go]').forEach(a => a.addEventListener('click', () => go(a.dataset.go)));

const recentBox = document.getElementById('recent');
for (const url of JSON.parse(localStorage.getItem('vf-recent') || '[]')) {
  const a = document.createElement('a');
  a.textContent = url.replace(/^https?:\/\/(www\.)?/, '').replace(/\/$/, '');
  a.addEventListener('click', () => go(url));
  recentBox.append(a);
}
