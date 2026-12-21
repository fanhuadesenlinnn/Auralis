import { api } from './api.js';

function esc(s) {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function safeImageUrl(url) {
  const raw = String(url || '').trim();
  if (!raw) return '';
  if (/^https?:\/\//i.test(raw) || raw.startsWith('/')) return raw;
  return '';
}

function badgeLabel(candidate) {
  if (candidate?.sourceLabel) return String(candidate.sourceLabel);
  const src = String(candidate?.source || '').trim().toLowerCase();
  if (src === 'itunes' || src === 'apple') return 'iTunes 高清';
  if (src.startsWith('lx')) return `LX ${src.replace(/^lx[-:_]?/i, '').toUpperCase() || '在线'}`;
  return src ? src.toUpperCase() : '在线封面';
}

export function openCoverPickerModal(track, { openModal, closeModal, toast, onUpdated } = {}) {
  if (!track || !track.id || typeof openModal !== 'function') return;

  const initTitle = String(track.title || '').trim();
  const initArtist = String(track.artist || '').trim();
  const hasAlbum = Boolean(track.albumId);

  openModal(`
    <div class="cover-picker-modal">
      <div class="cover-picker-head">
        <div>
          <h3 class="cover-picker-title">在线搜索封面</h3>
          <div class="cover-picker-sub">${esc(initTitle || '未命名曲目')}${initArtist ? ` · ${esc(initArtist)}` : ''}</div>
        </div>
        <button type="button" class="icon-btn" id="coverPickerCloseBtn" aria-label="关闭">✕</button>
      </div>

      <form class="cover-picker-search" id="coverPickerForm">
        <input type="text" id="coverPickerTitleInput" value="${esc(initTitle)}" placeholder="歌曲名" aria-label="歌曲名" />
        <input type="text" id="coverPickerArtistInput" value="${esc(initArtist)}" placeholder="歌手" aria-label="歌手" />
        <button type="submit" class="btn btn-primary btn-sm" id="coverPickerSearchBtn">搜索</button>
      </form>

      ${hasAlbum ? `
        <label class="cover-picker-album-opt">
          <input type="checkbox" id="coverPickerApplyAlbum" />
          <span>同时应用到同专辑全部曲目${track.album ? `（${esc(track.album)}）` : ''}</span>
        </label>
      ` : ''}

      <div id="coverPickerBody" class="cover-picker-body">
        <div class="cover-picker-state">正在搜索候选封面…</div>
      </div>

      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" id="coverPickerCancelBtn">关闭</button>
      </div>
    </div>
  `);

  const form = document.getElementById('coverPickerForm');
  const titleInput = document.getElementById('coverPickerTitleInput');
  const artistInput = document.getElementById('coverPickerArtistInput');
  const searchBtn = document.getElementById('coverPickerSearchBtn');
  const applyAlbumCheck = document.getElementById('coverPickerApplyAlbum');
  const bodyEl = document.getElementById('coverPickerBody');
  const closeBtn = document.getElementById('coverPickerCloseBtn');
  const cancelBtn = document.getElementById('coverPickerCancelBtn');

  let searchSeq = 0;
  let applying = false;

  const doClose = () => {
    if (typeof closeModal === 'function') closeModal();
  };
  closeBtn?.addEventListener('click', doClose);
  cancelBtn?.addEventListener('click', doClose);

  async function applyCandidate(candidate, cardEl) {
    if (applying || !candidate?.url) return;
    applying = true;
    const applyToAlbum = Boolean(applyAlbumCheck?.checked);
    const allCards = bodyEl?.querySelectorAll('.cover-picker-card') || [];
    allCards.forEach((btn) => { btn.disabled = true; });
    cardEl?.classList.add('is-applying');
    try {
      const res = await api.setTrackCoverUrl(track.id, {
        url: candidate.url,
        applyToAlbum,
      });
      const count = Number(res?.updatedCount) || 1;
      if (typeof toast === 'function') {
        toast(
          applyToAlbum && count > 1
            ? `已将封面应用到同专辑 ${count} 首曲目`
            : '封面已更新',
          'success'
        );
      }
      doClose();
      if (typeof onUpdated === 'function') {
        await onUpdated(res);
      }
    } catch (err) {
      applying = false;
      allCards.forEach((btn) => { btn.disabled = false; });
      cardEl?.classList.remove('is-applying');
      if (typeof toast === 'function') {
        toast(`应用封面失败: ${err?.message || '未知错误'}`, 'error');
      }
    }
  }

  function renderCandidates(list) {
    if (!bodyEl) return;
    const items = (Array.isArray(list) ? list : []).filter((c) => safeImageUrl(c?.url));
    if (!items.length) {
      bodyEl.innerHTML = '<div class="cover-picker-state">未找到可用封面，可调整歌名或歌手后重试。</div>';
      return;
    }

    bodyEl.innerHTML = `
      <div class="cover-picker-grid">
        ${items
          .map((c, idx) => {
            const imgUrl = safeImageUrl(c.url);
            const label = badgeLabel(c);
            const isItunes = String(c.source || '').toLowerCase() === 'itunes' || label.toLowerCase().includes('itunes');
            const metaTitle = c.title || c.album || '候选封面';
            const metaSub = [c.artist, c.album && c.album !== c.title ? c.album : ''].filter(Boolean).join(' · ');
            return `
              <button type="button" class="cover-picker-card" data-idx="${idx}" title="点击采用此封面">
                <div class="cover-picker-thumb">
                  <img src="${esc(imgUrl)}" alt="${esc(metaTitle)}" loading="lazy" referrerpolicy="no-referrer" />
                  <span class="cover-picker-badge${isItunes ? ' is-itunes' : ''}">${esc(label)}</span>
                </div>
                <div class="cover-picker-meta">
                  <div class="cover-picker-card-title">${esc(metaTitle)}</div>
                  ${metaSub ? `<div class="cover-picker-card-sub">${esc(metaSub)}</div>` : ''}
                </div>
              </button>
            `;
          })
          .join('')}
      </div>
    `;

    bodyEl.querySelectorAll('.cover-picker-card').forEach((cardEl) => {
      cardEl.addEventListener('click', () => {
        const idx = Number(cardEl.dataset.idx);
        const candidate = items[idx];
        if (candidate) applyCandidate(candidate, cardEl);
      });
    });
  }

  async function runSearch() {
    if (!bodyEl) return;
    const seq = ++searchSeq;
    const title = String(titleInput?.value || '').trim();
    const artist = String(artistInput?.value || '').trim();
    if (searchBtn) searchBtn.disabled = true;
    bodyEl.innerHTML = '<div class="cover-picker-state">正在搜索候选封面…</div>';
    try {
      const res = await api.trackCoverCandidates(track.id, { title, artist });
      if (seq !== searchSeq) return;
      const list = Array.isArray(res) ? res : res?.candidates || [];
      renderCandidates(list);
    } catch (err) {
      if (seq !== searchSeq) return;
      bodyEl.innerHTML = `<div class="cover-picker-state is-error">搜索失败：${esc(err?.message || '网络错误')}</div>`;
    } finally {
      if (seq === searchSeq && searchBtn) searchBtn.disabled = false;
    }
  }

  form?.addEventListener('submit', (e) => {
    e.preventDefault();
    runSearch();
  });

  runSearch();
}
