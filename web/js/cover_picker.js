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

function proxiedThumbUrl(url) {
  const safe = safeImageUrl(url);
  if (!safe) return '';
  if (/^https?:\/\//i.test(safe)) {
    return api.coverProxyUrl(safe);
  }
  return safe;
}

function formatFileSize(bytes) {
  const b = Number(bytes) || 0;
  if (b < 1024) return `${b} B`;
  if (b < 1024 * 1024) return `${(b / 1024).toFixed(1)} KB`;
  return `${(b / (1024 * 1024)).toFixed(2)} MB`;
}

function badgeMeta(candidate) {
  const src = String(candidate?.source || '').trim().toLowerCase();
  const explicitLabel = candidate?.sourceLabel ? String(candidate.sourceLabel).trim() : '';

  if (src === 'itunes' || src === 'apple' || explicitLabel.toLowerCase().includes('itunes')) {
    return { label: explicitLabel || 'iTunes 高清', cls: 'is-itunes' };
  }
  if (src === 'ytm' || src === 'youtube_music' || src === 'youtube') {
    const defaultLabel = src === 'youtube' ? 'YouTube' : 'YouTube Music';
    return { label: explicitLabel || defaultLabel, cls: 'is-ytm' };
  }
  if (src === 'musicbrainz' || src === 'caa' || src === 'coverartarchive') {
    return { label: explicitLabel || 'MusicBrainz', cls: 'is-mb' };
  }
  if (src.startsWith('lx')) {
    return {
      label: explicitLabel || `LX ${src.replace(/^lx[-:_]?/i, '').toUpperCase() || '在线'}`,
      cls: '',
    };
  }
  return {
    label: explicitLabel || (src ? src.toUpperCase() : '在线封面'),
    cls: '',
  };
}

export function openCoverPickerModal(track, { openModal, closeModal, toast, onUpdated } = {}) {
  if (!track || !track.id || typeof openModal !== 'function') return;

  const initTitle = String(track.title || '').trim();
  const initArtist = String(track.artist || '').trim();
  const hasAlbum = Boolean(track.albumId);

  let localFile = null;
  let localObjectUrl = null;
  let uploadingLocal = false;

  const revokeLocalUrl = () => {
    if (localObjectUrl) {
      try { URL.revokeObjectURL(localObjectUrl); } catch {}
      localObjectUrl = null;
    }
  };

  openModal(
    `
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

      <div class="cover-picker-upload-bar" id="coverPickerUploadBar">
        <div class="cover-picker-upload-head">
          <div class="cover-picker-upload-label">
            <strong>上传本地封面</strong>
            <span>支持 JPEG / PNG / WebP（最大 8MB）</span>
          </div>
          <button type="button" class="btn btn-secondary btn-sm" id="coverPickerPickFileBtn">选择本地图片</button>
          <input type="file" id="coverPickerLocalFile" accept="image/jpeg,image/png,image/webp" hidden />
        </div>
        <div class="cover-picker-upload-preview hidden" id="coverPickerLocalPreview">
          <img id="coverPickerLocalThumb" class="cover-picker-local-thumb" src="" alt="本地封面预览" />
          <div class="cover-picker-local-info">
            <div class="cover-picker-local-name" id="coverPickerLocalName"></div>
            <div class="cover-picker-local-size" id="coverPickerLocalSize"></div>
          </div>
          <div class="cover-picker-local-actions">
            <button type="button" class="btn btn-ghost btn-sm" id="coverPickerUploadCancelBtn">取消</button>
            <button type="button" class="btn btn-primary btn-sm" id="coverPickerUploadConfirmBtn">确认上传</button>
          </div>
        </div>
      </div>

      <div id="coverPickerBody" class="cover-picker-body">
        <div class="cover-picker-state">正在搜索候选封面…</div>
      </div>

      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" id="coverPickerCancelBtn">关闭</button>
      </div>
    </div>
  `,
    { onClose: revokeLocalUrl }
  );

  const form = document.getElementById('coverPickerForm');
  const titleInput = document.getElementById('coverPickerTitleInput');
  const artistInput = document.getElementById('coverPickerArtistInput');
  const searchBtn = document.getElementById('coverPickerSearchBtn');
  const applyAlbumCheck = document.getElementById('coverPickerApplyAlbum');
  const bodyEl = document.getElementById('coverPickerBody');
  const closeBtn = document.getElementById('coverPickerCloseBtn');
  const cancelBtn = document.getElementById('coverPickerCancelBtn');

  const pickFileBtn = document.getElementById('coverPickerPickFileBtn');
  const localFileInput = document.getElementById('coverPickerLocalFile');
  const localPreviewEl = document.getElementById('coverPickerLocalPreview');
  const localThumbEl = document.getElementById('coverPickerLocalThumb');
  const localNameEl = document.getElementById('coverPickerLocalName');
  const localSizeEl = document.getElementById('coverPickerLocalSize');
  const uploadConfirmBtn = document.getElementById('coverPickerUploadConfirmBtn');
  const uploadCancelBtn = document.getElementById('coverPickerUploadCancelBtn');

  let searchSeq = 0;
  let applying = false;

  const clearLocalSelection = () => {
    localFile = null;
    revokeLocalUrl();
    if (localFileInput) localFileInput.value = '';
    if (localThumbEl) localThumbEl.removeAttribute('src');
    localPreviewEl?.classList.add('hidden');
  };

  const doClose = () => {
    revokeLocalUrl();
    if (typeof closeModal === 'function') closeModal();
  };
  closeBtn?.addEventListener('click', doClose);
  cancelBtn?.addEventListener('click', doClose);

  pickFileBtn?.addEventListener('click', () => {
    if (uploadingLocal || applying) return;
    localFileInput?.click();
  });

  localFileInput?.addEventListener('change', (e) => {
    const file = e.target?.files?.[0] || null;
    if (!file) return;
    if (file.size > 8 * 1024 * 1024) {
      if (typeof toast === 'function') {
        toast('图片超过 8MB 限制，请压缩后重试', 'error');
      }
      clearLocalSelection();
      return;
    }
    revokeLocalUrl();
    localFile = file;
    localObjectUrl = URL.createObjectURL(file);
    if (localThumbEl) {
      delete localThumbEl.dataset.fallbackApplied;
      localThumbEl.src = localObjectUrl;
    }
    if (localNameEl) localNameEl.textContent = file.name || '本地图片';
    if (localSizeEl) localSizeEl.textContent = formatFileSize(file.size);
    localPreviewEl?.classList.remove('hidden');
  });

  uploadCancelBtn?.addEventListener('click', () => {
    if (uploadingLocal) return;
    clearLocalSelection();
  });

  uploadConfirmBtn?.addEventListener('click', async () => {
    if (!localFile || uploadingLocal || applying) return;
    uploadingLocal = true;
    const applyToAlbum = Boolean(applyAlbumCheck?.checked);
    if (uploadConfirmBtn) {
      uploadConfirmBtn.disabled = true;
      uploadConfirmBtn.textContent = '上传中…';
    }
    if (uploadCancelBtn) uploadCancelBtn.disabled = true;
    if (pickFileBtn) pickFileBtn.disabled = true;
    try {
      const res = await api.uploadTrackCover(track.id, localFile, { applyToAlbum });
      const count = Number(res?.updatedCount) || 1;
      if (typeof toast === 'function') {
        toast(
          applyToAlbum && count > 1
            ? `已将本地封面应用到同专辑 ${count} 首曲目`
            : '本地封面已更新',
          'success'
        );
      }
      doClose();
      if (typeof onUpdated === 'function') {
        await onUpdated(res);
      }
    } catch (err) {
      uploadingLocal = false;
      if (uploadConfirmBtn) {
        uploadConfirmBtn.disabled = false;
        uploadConfirmBtn.textContent = '确认上传';
      }
      if (uploadCancelBtn) uploadCancelBtn.disabled = false;
      if (pickFileBtn) pickFileBtn.disabled = false;
      if (typeof toast === 'function') {
        toast(`上传封面失败: ${err?.message || '未知错误'}`, 'error');
      }
    }
  });

  async function applyCandidate(candidate, cardEl) {
    if (applying || uploadingLocal || !candidate?.url) return;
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
      bodyEl.innerHTML = '<div class="cover-picker-state">未找到可用封面，可调整歌名或歌手后重试，或在上方直接上传本地图片。</div>';
      return;
    }

    bodyEl.innerHTML = `
      <div class="cover-picker-grid">
        ${items
          .map((c, idx) => {
            const imgSrc = proxiedThumbUrl(c.url);
            const badge = badgeMeta(c);
            const metaTitle = c.title || c.album || '候选封面';
            const metaSub = [c.artist, c.album && c.album !== c.title ? c.album : ''].filter(Boolean).join(' · ');
            return `
              <button type="button" class="cover-picker-card" data-idx="${idx}" title="点击采用此封面">
                <div class="cover-picker-thumb">
                  <img src="${esc(imgSrc)}" alt="${esc(metaTitle)}" loading="lazy" />
                  <span class="cover-picker-badge${badge.cls ? ` ${badge.cls}` : ''}">${esc(badge.label)}</span>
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
