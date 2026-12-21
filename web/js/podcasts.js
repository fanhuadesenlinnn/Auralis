import { api } from './api.js';

const DEFAULT_PODCAST_COVER = '/icons/icon.svg';

function esc(s) {
  return String(s ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function safeImg(url) {
  const raw = String(url || '').trim();
  if (!raw) return DEFAULT_PODCAST_COVER;
  if (/^https?:\/\//i.test(raw) || raw.startsWith('/') || raw.startsWith('data:image/')) return raw;
  return DEFAULT_PODCAST_COVER;
}

function defaultFormatTime(sec) {
  const n = Math.max(0, Math.floor(Number(sec) || 0));
  const h = Math.floor(n / 3600);
  const m = Math.floor((n % 3600) / 60);
  const s = n % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
  return `${m}:${String(s).padStart(2, '0')}`;
}

function formatPubDate(raw) {
  if (!raw) return '';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return String(raw).slice(0, 16);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

function formatBytes(bytes) {
  const n = Number(bytes) || 0;
  if (n <= 0) return '';
  if (n < 1024 * 1024) return `${Math.round(n / 1024)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

function isEpisodeDownloaded(ep) {
  return Boolean(ep?.localPath || ep?.downloaded || (Number(ep?.downloadedBytes) || 0) > 0);
}

function parseTimestampToSec(ts) {
  const parts = String(ts || '').trim().split(':').map((p) => Number(p));
  if (parts.some((n) => !Number.isFinite(n) || n < 0)) return -1;
  if (parts.length === 3) return parts[0] * 3600 + parts[1] * 60 + parts[2];
  if (parts.length === 2) return parts[0] * 60 + parts[1];
  return -1;
}

function stripHtmlToText(raw) {
  const s = String(raw || '');
  if (!s) return '';
  if (!/<[a-z][\s\S]*>/i.test(s)) return s;
  return s
    .replace(/<\s*br\s*\/?>/gi, '\n')
    .replace(/<\/\s*(p|div|li|h[1-6]|blockquote)\s*>/gi, '\n')
    .replace(/<\s*li[^>]*>/gi, '• ')
    .replace(/<[^>]+>/g, '')
    .replace(/&nbsp;/gi, ' ')
    .replace(/&amp;/gi, '&')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/\n{3,}/g, '\n\n')
    .trim();
}

function linkifyShownotes(raw) {
  const plain = stripHtmlToText(raw);
  if (!plain) return '';
  const escaped = esc(plain);
  // Turn HH:MM:SS or MM:SS timestamps into clickable seek buttons
  const withTs = escaped.replace(
    /(^|[\s(\[【（\-—])(\d{1,2}:\d{2}(?::\d{2})?)(?=$|[\s)\]】）,，.。;；:：\-—])/gm,
    (match, prefix, ts) => {
      const sec = parseTimestampToSec(ts);
      if (sec < 0) return match;
      return `${prefix}<button type="button" class="podcast-ts-link" data-seek="${sec}" title="跳转到 ${ts}">${ts}</button>`;
    }
  );
  return withTs.replace(/\n/g, '<br />');
}

function normalizeChapters(chapters) {
  if (!Array.isArray(chapters)) return [];
  return chapters
    .map((ch) => {
      const startSec = Number(ch?.startSec ?? ch?.startTime ?? ch?.start ?? ch?.timeSec ?? 0);
      const title = String(ch?.title || ch?.name || '').trim();
      return {
        startSec: Number.isFinite(startSec) && startSec >= 0 ? startSec : 0,
        title: title || '章节',
      };
    })
    .sort((a, b) => a.startSec - b.startSec);
}

export function episodeToTrack(ep, show) {
  const id = ep?.id ?? '';
  const podcastId = ep?.podcastId || show?.id || '';
  return {
    id: 'pod:' + id,
    episodeId: id,
    podcastId,
    isPodcast: true,
    title: ep?.title || '未命名单集',
    artist: show?.author || show?.title || ep?.podcastTitle || '播客',
    album: show?.title || ep?.podcastTitle || '',
    duration: Number(ep?.duration) || 0,
    cover: safeImg(ep?.imageUrl || show?.imageUrl),
    streamUrl: api.podcastEpisodeStreamUrl(id),
    resumePositionSec: Number(ep?.positionSec) || 0,
    completed: Boolean(ep?.completed),
    chapters: normalizeChapters(ep?.chapters),
    description: ep?.description || '',
    transcriptUrl: ep?.transcriptUrl || '',
    downloaded: isEpisodeDownloaded(ep),
    pubDate: ep?.pubDate || '',
  };
}

export function renderPodcastInfoPanel(track, { onSeek, formatTime = defaultFormatTime } = {}) {
  const chapters = normalizeChapters(track?.chapters);
  const shownotesHtml = linkifyShownotes(track?.description);
  const hasTranscript = Boolean(track?.transcriptUrl);
  const episodeId = track?.episodeId || String(track?.id || '').replace(/^pod:/, '');

  const tabs = [];
  if (chapters.length) tabs.push({ id: 'chapters', label: `章节 (${chapters.length})` });
  tabs.push({ id: 'shownotes', label: '简介' });
  if (hasTranscript) tabs.push({ id: 'transcript', label: '字幕' });

  const defaultTab = chapters.length ? 'chapters' : 'shownotes';

  const html = `
    <div class="podcast-info-panel" data-episode-id="${esc(episodeId)}">
      ${tabs.length > 1 ? `
        <div class="podcast-info-tabs" role="tablist">
          ${tabs
            .map(
              (t) =>
                `<button type="button" class="filter-pill${t.id === defaultTab ? ' active' : ''}" role="tab" data-pod-tab="${t.id}">${esc(t.label)}</button>`
            )
            .join('')}
        </div>
      ` : ''}

      ${chapters.length ? `
        <div class="podcast-info-pane${defaultTab === 'chapters' ? '' : ' hidden'}" data-pod-pane="chapters">
          <div class="podcast-chapters-list">
            ${chapters
              .map(
                (ch, idx) => `
                  <button type="button" class="podcast-chapter-row" data-seek="${ch.startSec}" data-ch-idx="${idx}">
                    <span class="podcast-chapter-time">${esc(formatTime(ch.startSec))}</span>
                    <span class="podcast-chapter-title">${esc(ch.title)}</span>
                  </button>
                `
              )
              .join('')}
          </div>
        </div>
      ` : ''}

      <div class="podcast-info-pane${defaultTab === 'shownotes' ? '' : ' hidden'}" data-pod-pane="shownotes">
        <div class="podcast-shownotes">
          ${shownotesHtml || '<div class="podcast-empty-hint">暂无单集简介</div>'}
        </div>
      </div>

      ${hasTranscript ? `
        <div class="podcast-info-pane${defaultTab === 'transcript' ? '' : ' hidden'}" data-pod-pane="transcript">
          <div class="podcast-transcript-list" data-transcript-container>
            <div class="podcast-empty-hint">点击加载字幕…</div>
          </div>
        </div>
      ` : ''}
    </div>
  `;

  function bind(container) {
    if (!container) return { updateTime() {} };
    const root = container.querySelector('.podcast-info-panel') || container;
    let transcriptLoaded = false;
    let transcriptCues = [];

    const seekTo = (sec) => {
      const n = Number(sec);
      if (Number.isFinite(n) && n >= 0 && typeof onSeek === 'function') {
        onSeek(n);
      }
    };

    root.addEventListener('click', (e) => {
      const seekBtn = e.target.closest('[data-seek]');
      if (seekBtn) {
        seekTo(seekBtn.dataset.seek);
        return;
      }
      const tabBtn = e.target.closest('[data-pod-tab]');
      if (tabBtn) {
        const target = tabBtn.dataset.podTab;
        root.querySelectorAll('[data-pod-tab]').forEach((b) => {
          b.classList.toggle('active', b.dataset.podTab === target);
        });
        root.querySelectorAll('[data-pod-pane]').forEach((p) => {
          p.classList.toggle('hidden', p.dataset.podPane !== target);
        });
        if (target === 'transcript' && !transcriptLoaded) {
          loadTranscript();
        }
      }
    });

    async function loadTranscript() {
      const listEl = root.querySelector('[data-transcript-container]');
      if (!listEl || !episodeId) return;
      transcriptLoaded = true;
      listEl.innerHTML = '<div class="podcast-empty-hint">正在加载字幕…</div>';
      try {
        const res = await api.podcastEpisodeTranscript(episodeId);
        const cues = Array.isArray(res) ? res : res?.cues || res?.lines || [];
        transcriptCues = cues
          .map((c) => ({
            timeSec: Number(c?.timeSec ?? c?.startSec ?? c?.time ?? 0),
            text: String(c?.text || '').trim(),
          }))
          .filter((c) => c.text);

        if (!transcriptCues.length) {
          listEl.innerHTML = '<div class="podcast-empty-hint">暂无可用字幕内容</div>';
          return;
        }
        listEl.innerHTML = transcriptCues
          .map(
            (cue, idx) => `
              <button type="button" class="podcast-transcript-cue" data-seek="${cue.timeSec}" data-cue-idx="${idx}">
                <span class="podcast-cue-time">${esc(formatTime(cue.timeSec))}</span>
                <span class="podcast-cue-text">${esc(cue.text)}</span>
              </button>
            `
          )
          .join('');
      } catch (err) {
        transcriptLoaded = false;
        listEl.innerHTML = `<div class="podcast-empty-hint is-error">字幕加载失败：${esc(err?.message || '网络错误')}</div>`;
      }
    }

    function updateTime(currentSec) {
      const sec = Number(currentSec);
      if (!Number.isFinite(sec)) return;
      if (chapters.length) {
        let activeIdx = -1;
        for (let i = 0; i < chapters.length; i++) {
          if (chapters[i].startSec <= sec + 0.5) activeIdx = i;
          else break;
        }
        root.querySelectorAll('.podcast-chapter-row').forEach((row, i) => {
          row.classList.toggle('active', i === activeIdx);
        });
      }
      if (transcriptCues.length) {
        let activeCue = -1;
        for (let i = 0; i < transcriptCues.length; i++) {
          if (transcriptCues[i].timeSec <= sec + 0.4) activeCue = i;
          else break;
        }
        root.querySelectorAll('.podcast-transcript-cue').forEach((row, i) => {
          row.classList.toggle('active', i === activeCue);
        });
      }
    }

    return { updateTime };
  }

  return { html, bind };
}

function openEpisodeInfoModal(ep, show, { openModal, closeModal, onPlayEpisode, formatTime = defaultFormatTime }) {
  if (typeof openModal !== 'function') return;
  const track = episodeToTrack(ep, show);
  const panel = renderPodcastInfoPanel(track, {
    formatTime,
    onSeek: (sec) => {
      if (typeof closeModal === 'function') closeModal();
      if (typeof onPlayEpisode === 'function') {
        onPlayEpisode({ ...ep, positionSec: sec, completed: false }, show);
      }
    },
  });

  openModal(`
    <div class="podcast-modal">
      <div class="cover-picker-head">
        <div style="min-width:0">
          <h3 class="cover-picker-title">${esc(ep.title || '单集详情')}</h3>
          <div class="cover-picker-sub">
            ${esc(show?.title || ep.podcastTitle || '')}
            ${ep.pubDate ? ` · ${esc(formatPubDate(ep.pubDate))}` : ''}
            ${ep.duration ? ` · ${esc(formatTime(ep.duration))}` : ''}
          </div>
        </div>
        <button type="button" class="icon-btn" id="podEpInfoCloseBtn" aria-label="关闭">✕</button>
      </div>
      <div id="podEpInfoBody" class="podcast-modal-body">${panel.html}</div>
      <div class="modal-actions">
        <button type="button" class="btn btn-primary btn-sm" id="podEpInfoPlayBtn">立即播放</button>
        <button type="button" class="btn btn-secondary btn-sm" id="podEpInfoDoneBtn">关闭</button>
      </div>
    </div>
  `);

  panel.bind(document.getElementById('podEpInfoBody'));
  document.getElementById('podEpInfoCloseBtn')?.addEventListener('click', () => closeModal?.());
  document.getElementById('podEpInfoDoneBtn')?.addEventListener('click', () => closeModal?.());
  document.getElementById('podEpInfoPlayBtn')?.addEventListener('click', () => {
    closeModal?.();
    onPlayEpisode?.(ep, show);
  });
}

function openSubscribePodcastModal({ openModal, closeModal, toast, onSubscribed }) {
  if (typeof openModal !== 'function') return;

  openModal(`
    <div class="podcast-modal">
      <div class="cover-picker-head">
        <div>
          <h3 class="cover-picker-title">搜索 / 订阅播客</h3>
          <div class="cover-picker-sub">从 Apple Podcasts 目录搜索，或直接粘贴 RSS 订阅源链接</div>
        </div>
        <button type="button" class="icon-btn" id="podSubCloseBtn" aria-label="关闭">✕</button>
      </div>

      <div class="podcast-tabs" role="tablist">
        <button type="button" class="filter-pill active" data-sub-tab="search">在线搜索播客</button>
        <button type="button" class="filter-pill" data-sub-tab="rss">RSS 链接订阅</button>
      </div>

      <div data-sub-pane="search">
        <form class="podcast-inline-form" id="podDirSearchForm">
          <input type="text" id="podDirSearchInput" placeholder="输入播客名称、主播或关键词…" required />
          <button type="submit" class="btn btn-primary btn-sm" id="podDirSearchBtn">搜索</button>
        </form>
        <div id="podDirResults" class="podcast-search-results">
          <div class="podcast-empty-hint">输入关键词搜索全球播客目录</div>
        </div>
      </div>

      <div data-sub-pane="rss" class="hidden">
        <form class="podcast-rss-form" id="podRssSubForm">
          <input type="url" id="podRssUrlInput" placeholder="https://example.com/feed.xml" required />
          <button type="submit" class="btn btn-primary" id="podRssSubBtn">订阅此 RSS</button>
        </form>
      </div>

      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" id="podSubCancelBtn">关闭</button>
      </div>
    </div>
  `);

  document.getElementById('podSubCloseBtn')?.addEventListener('click', () => closeModal?.());
  document.getElementById('podSubCancelBtn')?.addEventListener('click', () => closeModal?.());

  const tabs = document.querySelectorAll('[data-sub-tab]');
  const panes = document.querySelectorAll('[data-sub-pane]');
  tabs.forEach((btn) => {
    btn.addEventListener('click', () => {
      const target = btn.dataset.subTab;
      tabs.forEach((b) => b.classList.toggle('active', b.dataset.subTab === target));
      panes.forEach((p) => p.classList.toggle('hidden', p.dataset.subPane !== target));
    });
  });

  const searchForm = document.getElementById('podDirSearchForm');
  const searchInput = document.getElementById('podDirSearchInput');
  const searchBtn = document.getElementById('podDirSearchBtn');
  const resultsEl = document.getElementById('podDirResults');

  searchForm?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const q = String(searchInput?.value || '').trim();
    if (!q || !resultsEl) return;
    if (searchBtn) searchBtn.disabled = true;
    resultsEl.innerHTML = '<div class="podcast-empty-hint">正在搜索播客目录…</div>';
    try {
      const res = await api.podcastSearch(q);
      const items = Array.isArray(res) ? res : res?.results || res?.items || [];
      if (!items.length) {
        resultsEl.innerHTML = '<div class="podcast-empty-hint">未找到匹配的播客，可尝试切换为 RSS 链接直接订阅。</div>';
        return;
      }
      resultsEl.innerHTML = items
        .map((item, idx) => {
          const img = safeImg(item.imageUrl || item.artworkUrl || item.artworkUrl600);
          const title = item.title || item.collectionName || '未命名播客';
          const author = item.author || item.artistName || '';
          const feed = item.feedUrl || '';
          return `
            <div class="podcast-search-item">
              <img class="podcast-search-thumb" src="${esc(img)}" alt="" loading="lazy" referrerpolicy="no-referrer" />
              <div class="podcast-search-meta">
                <div class="podcast-search-title">${esc(title)}</div>
                <div class="podcast-search-sub">${esc(author)}${item.trackCount ? ` · ${item.trackCount} 集` : ''}</div>
              </div>
              <button type="button" class="btn btn-primary btn-sm" data-sub-idx="${idx}" ${feed ? '' : 'disabled'}>订阅</button>
            </div>
          `;
        })
        .join('');

      resultsEl.querySelectorAll('[data-sub-idx]').forEach((btn) => {
        btn.addEventListener('click', async () => {
          const item = items[Number(btn.dataset.subIdx)];
          if (!item?.feedUrl) return;
          btn.disabled = true;
          btn.textContent = '订阅中…';
          try {
            await api.subscribePodcast(item.feedUrl);
            btn.textContent = '已订阅';
            btn.classList.remove('btn-primary');
            btn.classList.add('btn-secondary');
            toast?.(`已订阅「${item.title || item.collectionName || '播客'}」`, 'success');
            onSubscribed?.();
          } catch (err) {
            btn.disabled = false;
            btn.textContent = '订阅';
            toast?.(`订阅失败: ${err?.message || '未知错误'}`, 'error');
          }
        });
      });
    } catch (err) {
      resultsEl.innerHTML = `<div class="podcast-empty-hint is-error">搜索失败：${esc(err?.message || '网络错误')}</div>`;
    } finally {
      if (searchBtn) searchBtn.disabled = false;
    }
  });

  const rssForm = document.getElementById('podRssSubForm');
  const rssInput = document.getElementById('podRssUrlInput');
  const rssBtn = document.getElementById('podRssSubBtn');
  rssForm?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const feedUrl = String(rssInput?.value || '').trim();
    if (!feedUrl) return;
    if (rssBtn) {
      rssBtn.disabled = true;
      rssBtn.textContent = '订阅中…';
    }
    try {
      const show = await api.subscribePodcast(feedUrl);
      toast?.(`已订阅「${show?.title || show?.podcast?.title || '播客'}」`, 'success');
      closeModal?.();
      onSubscribed?.();
    } catch (err) {
      toast?.(`订阅失败: ${err?.message || '无效的 RSS 链接'}`, 'error');
      if (rssBtn) {
        rssBtn.disabled = false;
        rssBtn.textContent = '订阅此 RSS';
      }
    }
  });
}

function openImportOpmlModal({ openModal, closeModal, toast, onImported }) {
  if (typeof openModal !== 'function') return;

  openModal(`
    <div class="podcast-modal">
      <div class="cover-picker-head">
        <div>
          <h3 class="cover-picker-title">导入 OPML 订阅</h3>
          <div class="cover-picker-sub">选择本地 .opml / .xml 文件，或直接粘贴 OPML 内容</div>
        </div>
        <button type="button" class="icon-btn" id="podOpmlCloseBtn" aria-label="关闭">✕</button>
      </div>

      <div class="podcast-opml-box">
        <input type="file" id="podOpmlFileInput" accept=".opml,.xml,text/xml,application/xml" />
        <textarea id="podOpmlText" rows="7" placeholder="粘贴 OPML XML 内容…"></textarea>
      </div>

      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" id="podOpmlCancelBtn">取消</button>
        <button type="button" class="btn btn-primary" id="podOpmlSubmitBtn">开始导入</button>
      </div>
    </div>
  `);

  const fileInput = document.getElementById('podOpmlFileInput');
  const textArea = document.getElementById('podOpmlText');
  const submitBtn = document.getElementById('podOpmlSubmitBtn');

  document.getElementById('podOpmlCloseBtn')?.addEventListener('click', () => closeModal?.());
  document.getElementById('podOpmlCancelBtn')?.addEventListener('click', () => closeModal?.());

  fileInput?.addEventListener('change', async () => {
    const file = fileInput.files?.[0];
    if (!file || !textArea) return;
    try {
      textArea.value = await file.text();
    } catch {
      toast?.('读取文件失败', 'error');
    }
  });

  submitBtn?.addEventListener('click', async () => {
    const content = String(textArea?.value || '').trim();
    if (!content) {
      toast?.('请先选择文件或粘贴 OPML 内容', 'error');
      return;
    }
    submitBtn.disabled = true;
    submitBtn.textContent = '导入中…';
    try {
      const res = await api.importPodcastOpml(content);
      const count = res?.imported ?? res?.added ?? res?.count ?? 0;
      toast?.(`OPML 导入完成（新增 ${count} 个订阅）`, 'success');
      closeModal?.();
      onImported?.();
    } catch (err) {
      toast?.(`导入失败: ${err?.message || '格式错误'}`, 'error');
      submitBtn.disabled = false;
      submitBtn.textContent = '开始导入';
    }
  });
}

function buildEpisodeRowHtml(ep, show, { isAdmin, formatTime = defaultFormatTime }) {
  const pos = Number(ep?.positionSec) || 0;
  const dur = Number(ep?.duration) || 0;
  const completed = Boolean(ep?.completed);
  const unplayed = !completed && pos < 10;
  const pct = completed ? 100 : dur > 0 ? Math.min(100, Math.round((pos / dur) * 100)) : 0;
  const downloaded = isEpisodeDownloaded(ep);
  const cover = safeImg(ep?.imageUrl || show?.imageUrl);
  const showName = show?.title || ep?.podcastTitle || '';
  const playLabel = !completed && pos >= 10 ? `继续 ${formatTime(pos)}` : '播放';
  const sizeText = formatBytes(ep?.downloadedBytes);

  return `
    <div class="podcast-ep-row${completed ? ' is-completed' : ''}" data-ep-id="${esc(ep.id)}">
      <img class="podcast-ep-thumb" src="${esc(cover)}" alt="" loading="lazy" referrerpolicy="no-referrer" />
      <div class="podcast-ep-main">
        <div class="podcast-ep-title-row">
          ${unplayed ? '<span class="podcast-unplayed-dot" title="未听"></span>' : ''}
          <span class="podcast-ep-title">${esc(ep.title || '未命名单集')}</span>
          ${downloaded ? `<span class="podcast-badge is-archived">已归档${sizeText ? ` ${esc(sizeText)}` : ''}</span>` : ''}
          ${completed ? '<span class="podcast-badge is-done">已听完</span>' : ''}
        </div>
        <div class="podcast-ep-meta">
          ${showName ? `<span class="podcast-ep-show">${esc(showName)}</span>` : ''}
          ${ep.pubDate ? `<span>${esc(formatPubDate(ep.pubDate))}</span>` : ''}
          ${dur > 0 ? `<span>${esc(formatTime(dur))}</span>` : ''}
          ${ep.chapters?.length ? `<span>${ep.chapters.length} 章节</span>` : ''}
          ${ep.transcriptUrl ? '<span>含字幕</span>' : ''}
        </div>
        ${(pos > 0 && dur > 0) || completed ? `
          <div class="podcast-ep-progress" aria-label="收听进度 ${pct}%">
            <div class="podcast-ep-progress-fill" style="width:${pct}%"></div>
          </div>
        ` : ''}
        <div class="podcast-ep-actions">
          <button type="button" class="btn btn-primary btn-sm" data-ep-action="play" data-ep-id="${esc(ep.id)}">${esc(playLabel)}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-ep-action="info" data-ep-id="${esc(ep.id)}">简介与章节</button>
          <button type="button" class="btn btn-secondary btn-sm" data-ep-action="toggle-complete" data-ep-id="${esc(ep.id)}">${completed ? '标为未听' : '标记已听'}</button>
          ${isAdmin ? `
            <button type="button" class="btn btn-secondary btn-sm" data-ep-action="${downloaded ? 'delete-download' : 'download'}" data-ep-id="${esc(ep.id)}">
              ${downloaded ? '删除归档' : '归档下载'}
            </button>
          ` : ''}
        </div>
      </div>
    </div>
  `;
}

function bindEpisodeActions(container, episodes, showMap, helpers, onReload) {
  const { isAdmin, openModal, closeModal, toast, onPlayEpisode, formatTime = defaultFormatTime } = helpers;
  const epById = new Map(episodes.map((e) => [String(e.id), e]));

  container.querySelectorAll('[data-ep-action]').forEach((btn) => {
    btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const action = btn.dataset.epAction;
      const epId = btn.dataset.epId;
      const ep = epById.get(String(epId));
      if (!ep) return;
      const show = showMap.get(String(ep.podcastId)) || showMap.get('_single') || null;

      if (action === 'play') {
        onPlayEpisode?.(ep, show);
        return;
      }
      if (action === 'info') {
        openEpisodeInfoModal(ep, show, { openModal, closeModal, onPlayEpisode, formatTime });
        return;
      }
      if (action === 'toggle-complete') {
        const nextCompleted = !ep.completed;
        btn.disabled = true;
        try {
          await api.saveEpisodeProgress(ep.id, {
            positionSec: nextCompleted ? Number(ep.duration) || 0 : 0,
            duration: Number(ep.duration) || 0,
            completed: nextCompleted,
          });
          toast?.(nextCompleted ? '已标记为已听' : '已标记为未听', 'success');
          await onReload();
        } catch (err) {
          btn.disabled = false;
          toast?.(`更新进度失败: ${err?.message || '未知错误'}`, 'error');
        }
        return;
      }
      if (action === 'download' && isAdmin) {
        btn.disabled = true;
        btn.textContent = '归档中…';
        try {
          await api.downloadPodcastEpisode(ep.id);
          toast?.('单集已归档下载到服务器', 'success');
          await onReload();
        } catch (err) {
          btn.disabled = false;
          btn.textContent = '归档下载';
          toast?.(`归档下载失败: ${err?.message || '未知错误'}`, 'error');
        }
        return;
      }
      if (action === 'delete-download' && isAdmin) {
        btn.disabled = true;
        try {
          await api.deletePodcastEpisodeDownload(ep.id);
          toast?.('已删除本地归档文件', 'success');
          await onReload();
        } catch (err) {
          btn.disabled = false;
          toast?.(`删除归档失败: ${err?.message || '未知错误'}`, 'error');
        }
      }
    });
  });
}

let currentFeedFilter = 'all';

export async function renderPodcastsHome(helpers = {}) {
  const {
    setViewHtml,
    setViewTitle,
    isAdmin = false,
    openModal,
    closeModal,
    toast,
    onPlayEpisode,
    onOpenShow,
    formatTime = defaultFormatTime,
  } = helpers;

  setViewTitle?.('播客');
  setViewHtml?.('<div class="podcast-empty-hint">正在加载播客订阅与最新单集…</div>');

  async function loadAndRender(filter = currentFeedFilter) {
    currentFeedFilter = filter;
    try {
      const [showsRes, epsRes] = await Promise.all([
        api.podcasts(),
        api.podcastLatestEpisodes(filter, 60),
      ]);
      const shows = Array.isArray(showsRes) ? showsRes : showsRes?.podcasts || showsRes?.items || [];
      const episodes = Array.isArray(epsRes) ? epsRes : epsRes?.episodes || epsRes?.items || [];
      const showMap = new Map(shows.map((s) => [String(s.id), s]));

      const html = `
        <div class="podcast-home">
          <div class="podcast-toolbar">
            ${isAdmin ? `
              <button type="button" class="btn btn-primary btn-sm" id="podOpenSubBtn">搜索 / 订阅播客</button>
              <button type="button" class="btn btn-secondary btn-sm" id="podRefreshAllBtn">刷新全部</button>
              <button type="button" class="btn btn-secondary btn-sm" id="podImportOpmlBtn">导入 OPML</button>
            ` : ''}
            <a class="btn btn-secondary btn-sm" href="${esc(api.exportPodcastOpmlUrl())}" download="auralis-podcasts.opml">导出 OPML</a>
          </div>

          <section class="section-block">
            <div class="section-header">
              <h3 class="section-title">已订阅节目${shows.length ? ` (${shows.length})` : ''}</h3>
            </div>
            ${shows.length ? `
              <div class="podcast-show-grid">
                ${shows
                  .map(
                    (s) => `
                      <div class="podcast-show-card" data-show-id="${esc(s.id)}" role="button" tabindex="0">
                        <div class="podcast-show-cover">
                          <img src="${esc(safeImg(s.imageUrl))}" alt="${esc(s.title)}" loading="lazy" referrerpolicy="no-referrer" />
                          ${Number(s.unplayedCount) > 0 ? `<span class="podcast-show-badge">${s.unplayedCount}</span>` : ''}
                        </div>
                        <div class="album-title">${esc(s.title || '未命名播客')}</div>
                        <div class="album-sub">${esc(s.author || '播客节目')}</div>
                      </div>
                    `
                  )
                  .join('')}
              </div>
            ` : `
              <div class="podcast-empty-card">
                <p>还没有订阅任何播客节目。</p>
                ${isAdmin ? '<button type="button" class="btn btn-primary btn-sm" id="podEmptySubBtn">搜索 / 订阅第一个播客</button>' : ''}
              </div>
            `}
          </section>

          <section class="section-block">
            <div class="section-header">
              <h3 class="section-title">最新单集</h3>
            </div>
            <div class="filter-pills" id="podFeedFilterPills">
              <button type="button" class="filter-pill${filter === 'all' ? ' active' : ''}" data-pod-filter="all">全部</button>
              <button type="button" class="filter-pill${filter === 'unplayed' ? ' active' : ''}" data-pod-filter="unplayed">未听</button>
              <button type="button" class="filter-pill${filter === 'downloaded' ? ' active' : ''}" data-pod-filter="downloaded">已归档</button>
            </div>
            ${episodes.length ? `
              <div class="podcast-ep-list" id="podLatestEpList">
                ${episodes
                  .map((ep) => buildEpisodeRowHtml(ep, showMap.get(String(ep.podcastId)), { isAdmin, formatTime }))
                  .join('')}
              </div>
            ` : `
              <div class="podcast-empty-hint">当前筛选下暂无单集</div>
            `}
          </section>
        </div>
      `;

      setViewHtml?.(html);

      const triggerSub = () =>
        openSubscribePodcastModal({
          openModal,
          closeModal,
          toast,
          onSubscribed: () => loadAndRender(currentFeedFilter),
        });

      document.getElementById('podOpenSubBtn')?.addEventListener('click', triggerSub);
      document.getElementById('podEmptySubBtn')?.addEventListener('click', triggerSub);

      document.getElementById('podRefreshAllBtn')?.addEventListener('click', async (e) => {
        const btn = e.currentTarget;
        btn.disabled = true;
        btn.textContent = '刷新中…';
        try {
          await api.refreshAllPodcasts();
          toast?.('全部播客已刷新', 'success');
          await loadAndRender(currentFeedFilter);
        } catch (err) {
          btn.disabled = false;
          btn.textContent = '刷新全部';
          toast?.(`刷新失败: ${err?.message || '未知错误'}`, 'error');
        }
      });

      document.getElementById('podImportOpmlBtn')?.addEventListener('click', () => {
        openImportOpmlModal({
          openModal,
          closeModal,
          toast,
          onImported: () => loadAndRender(currentFeedFilter),
        });
      });

      document.querySelectorAll('.podcast-show-card[data-show-id]').forEach((card) => {
        const open = () => onOpenShow?.(card.dataset.showId);
        card.addEventListener('click', open);
        card.addEventListener('keydown', (ev) => {
          if (ev.key === 'Enter' || ev.key === ' ') {
            ev.preventDefault();
            open();
          }
        });
      });

      document.querySelectorAll('[data-pod-filter]').forEach((pill) => {
        pill.addEventListener('click', () => {
          const next = pill.dataset.podFilter || 'all';
          if (next !== currentFeedFilter) loadAndRender(next);
        });
      });

      const epListEl = document.getElementById('podLatestEpList');
      if (epListEl) {
        bindEpisodeActions(epListEl, episodes, showMap, { isAdmin, openModal, closeModal, toast, onPlayEpisode, formatTime }, () =>
          loadAndRender(currentFeedFilter)
        );
      }
    } catch (err) {
      setViewHtml?.(`<div class="podcast-empty-hint is-error">加载播客失败：${esc(err?.message || '网络错误')}</div>`);
    }
  }

  await loadAndRender(currentFeedFilter);
}

export async function renderPodcastShowDetail(podcastId, helpers = {}) {
  const {
    setViewHtml,
    setViewTitle,
    isAdmin = false,
    openModal,
    closeModal,
    toast,
    onPlayEpisode,
    onBackToPodcasts,
    formatTime = defaultFormatTime,
  } = helpers;

  if (!podcastId) return;
  setViewHtml?.('<div class="podcast-empty-hint">正在加载节目详情…</div>');

  async function loadAndRender() {
    try {
      const data = await api.podcastDetail(podcastId);
      const show = data?.podcast || data?.show || data || {};
      const episodes = Array.isArray(data?.episodes) ? data.episodes : [];
      const autoCount = Number(show.autoDownloadCount) || 0;
      const showMap = new Map([
        [String(show.id || podcastId), show],
        ['_single', show],
      ]);

      setViewTitle?.(show.title || '播客详情');

      const descText = stripHtmlToText(show.description);

      const html = `
        <div class="podcast-detail">
          <div class="detail-hero podcast-detail-hero">
            <img class="detail-cover" src="${esc(safeImg(show.imageUrl))}" alt="${esc(show.title)}" referrerpolicy="no-referrer" />
            <div class="detail-meta" style="min-width:0">
              <h2>${esc(show.title || '未命名播客')}</h2>
              <p>${esc(show.author || '播客节目')} · ${episodes.length} 集</p>
              ${descText ? `<div class="podcast-detail-desc">${esc(descText)}</div>` : ''}
              <div class="detail-actions">
                ${episodes.length ? '<button type="button" class="btn btn-primary btn-sm" id="podDetailPlayLatestBtn">播放最新一集</button>' : ''}
                ${isAdmin ? `
                  <label class="podcast-auto-archive-label">
                    <span>自动归档</span>
                    <select id="podAutoArchiveSelect" class="podcast-select">
                      <option value="0"${autoCount === 0 ? ' selected' : ''}>不自动归档</option>
                      <option value="3"${autoCount === 3 ? ' selected' : ''}>保留最新 3 集</option>
                      <option value="5"${autoCount === 5 ? ' selected' : ''}>保留最新 5 集</option>
                    </select>
                  </label>
                  <button type="button" class="btn btn-secondary btn-sm" id="podDetailRefreshBtn">刷新单集</button>
                  <button type="button" class="btn btn-danger btn-sm" id="podDetailDeleteBtn">取消订阅</button>
                ` : ''}
              </div>
            </div>
          </div>

          <section class="section-block">
            <div class="section-header">
              <h3 class="section-title">全部单集 (${episodes.length})</h3>
            </div>
            ${episodes.length ? `
              <div class="podcast-ep-list" id="podDetailEpList">
                ${episodes.map((ep) => buildEpisodeRowHtml(ep, show, { isAdmin, formatTime })).join('')}
              </div>
            ` : '<div class="podcast-empty-hint">该节目暂无单集</div>'}
          </section>
        </div>
      `;

      setViewHtml?.(html);

      document.getElementById('podDetailPlayLatestBtn')?.addEventListener('click', () => {
        if (episodes[0]) onPlayEpisode?.(episodes[0], show);
      });

      document.getElementById('podAutoArchiveSelect')?.addEventListener('change', async (e) => {
        const val = Number(e.target.value) || 0;
        try {
          await api.updatePodcast(podcastId, { autoDownloadCount: val });
          toast?.(val > 0 ? `已设为自动归档最新 ${val} 集` : '已关闭自动归档', 'success');
        } catch (err) {
          toast?.(`保存设置失败: ${err?.message || '未知错误'}`, 'error');
        }
      });

      document.getElementById('podDetailRefreshBtn')?.addEventListener('click', async (e) => {
        const btn = e.currentTarget;
        btn.disabled = true;
        btn.textContent = '刷新中…';
        try {
          await api.refreshPodcast(podcastId);
          toast?.('节目单集已刷新', 'success');
          await loadAndRender();
        } catch (err) {
          btn.disabled = false;
          btn.textContent = '刷新单集';
          toast?.(`刷新失败: ${err?.message || '未知错误'}`, 'error');
        }
      });

      document.getElementById('podDetailDeleteBtn')?.addEventListener('click', () => {
        if (typeof openModal !== 'function') return;
        openModal(`
          <h3 style="margin:0 0 10px">取消订阅播客</h3>
          <p style="margin:0;color:var(--text-secondary);font-size:14px;line-height:1.5">
            确定取消订阅「${esc(show.title || '此播客')}」？已归档的本地单集也会被清理。
          </p>
          <div class="modal-actions">
            <button type="button" class="btn btn-secondary" id="podDelCancelBtn">取消</button>
            <button type="button" class="btn btn-danger" id="podDelConfirmBtn">确认取消订阅</button>
          </div>
        `);
        document.getElementById('podDelCancelBtn')?.addEventListener('click', () => closeModal?.());
        document.getElementById('podDelConfirmBtn')?.addEventListener('click', async () => {
          closeModal?.();
          try {
            await api.deletePodcast(podcastId);
            toast?.('已取消订阅', 'success');
            if (typeof onBackToPodcasts === 'function') {
              onBackToPodcasts();
            } else {
              await renderPodcastsHome(helpers);
            }
          } catch (err) {
            toast?.(`取消订阅失败: ${err?.message || '未知错误'}`, 'error');
          }
        });
      });

      const epListEl = document.getElementById('podDetailEpList');
      if (epListEl) {
        bindEpisodeActions(epListEl, episodes, showMap, { isAdmin, openModal, closeModal, toast, onPlayEpisode, formatTime }, loadAndRender);
      }
    } catch (err) {
      setViewHtml?.(`<div class="podcast-empty-hint is-error">加载节目详情失败：${esc(err?.message || '网络错误')}</div>`);
    }
  }

  await loadAndRender();
}
