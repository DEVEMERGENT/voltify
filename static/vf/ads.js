// Voltify ads: a full-screen ad shown once per visit, before the first site
// opens. Paste the ad network's code between the backticks to switch it on.
// Empty = no ads.
const VF_AD_CODE = ``;
const VF_AD_SECONDS = 5;
// SHA-256 of the owner's no-ads code. Typing the code in the search box and
// pressing GO turns ads off for good in that browser.
const VF_NOAD_HASH = 'e4fe1f43bdaefa26f80df30ed46813c094a071e8be8c5b8158cce3dffd93144b';

async function vfCheckNoAdCode(q) {
  if (!crypto.subtle || q.length > 64) return false;
  const buf = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(q.trim()));
  const hex = [...new Uint8Array(buf)].map(b => b.toString(16).padStart(2, '0')).join('');
  if (hex !== VF_NOAD_HASH) return false;
  localStorage.setItem('vf-noads', '1');
  return true;
}

// Shows the ad (if there is one and it hasn't been seen this visit), then resolves.
function vfShowAd() {
  if (!VF_AD_CODE.trim() || localStorage.getItem('vf-noads') || sessionStorage.getItem('vf-ad-seen')) return Promise.resolve();
  return new Promise(done => {
    const box = document.createElement('div');
    box.className = 'ad-overlay';
    box.innerHTML = '<div class="ad-card"><div class="ad-label">AD</div>' +
      '<iframe class="ad-frame" sandbox="allow-scripts allow-popups allow-popups-to-escape-sandbox allow-same-origin"></iframe>' +
      '<button class="primary ad-skip" disabled></button></div>';
    box.querySelector('iframe').srcdoc = '<!DOCTYPE html><html><body style="margin:0;display:flex;align-items:center;justify-content:center;min-height:100vh;background:#000">' + VF_AD_CODE + '</body></html>';
    const btn = box.querySelector('.ad-skip');
    let left = VF_AD_SECONDS;
    const tick = () => {
      if (left > 0) { btn.textContent = 'CONTINUE IN ' + left--; setTimeout(tick, 1000); }
      else { btn.textContent = 'CONTINUE'; btn.disabled = false; }
    };
    tick();
    btn.addEventListener('click', () => { sessionStorage.setItem('vf-ad-seen', '1'); box.remove(); done(); });
    document.body.append(box);
  });
}
