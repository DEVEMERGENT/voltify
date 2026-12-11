// Voltify ads: a full-screen ad shown once per visit, before the first site
// opens. Paste the ad network's code between the backticks to switch it on.
// Empty = no ads.
const VF_AD_CODE = ``;
const VF_AD_SECONDS = 5;

// Shows the ad (if there is one and it hasn't been seen this visit), then resolves.
function vfShowAd() {
  if (!VF_AD_CODE.trim() || sessionStorage.getItem('vf-ad-seen')) return Promise.resolve();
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
