// Optional LX Music custom-source UI helpers for Auralis.
// Uses the unified global audio quality preferences from quality.js.
import { api } from './api.js';
import {
  isLxQualityDowngraded,
  LX_QUALITY_ORDER,
  lxQualityLabel,
  lxQualityRank,
  pickClosestLxQuality,
  shortUnifiedQuality,
  shouldAutoAcceptDowngrade,
  toLxQuality,
} from './quality.js';

export { lxQualityLabel };

const LX_SEARCH_CACHE_MAX = 30;
const LX_SEARCH_CACHE_TTL_MS = 5 * 60 * 1000;
const lxSearchCache = new Map();
let lxStatusCache = { data: null, ts: 0 };

function getCachedLxSearch(key) {
  const entry = lxSearchCache.get(key);
  if (!entry) return null;
  if (Date.now() - entry.ts > LX_SEARCH_CACHE_TTL_MS) {
    lxSearchCache.delete(key);
    return null;
  }
  return entry;
}

function setCachedLxSearch(key, value) {
  if (lxSearchCache.size >= LX_SEARCH_CACHE_MAX && !lxSearchCache.has(key)) {
    const oldest = lxSearchCache.keys().next().value;
    if (oldest !== undefined) lxSearchCache.delete(oldest);
  }
  lxSearchCache.set(key, { ...value, ts: Date.now() });
}

export function clearLxCache() {
  lxSearchCache.clear();
  lxStatusCache = { data: null, ts: 0 };
}

const SVG_NOTE = '<svg class="svg-icon" viewBox="0 0 24 24" width="16" height="16"><path d="M12 3v10.55A4 4 0 1 0 14 17V7h4V3h-6z"/></svg>';
const SVG_MORE = '<svg class="svg-icon" viewBox="0 0 24 24" width="15" height="15"><path d="M6 10a2 2 0 1 0 0 4 2 2 0 0 0 0-4zm6 0a2 2 0 1 0 0 4 2 2 0 0 0 0-4zm6 0a2 2 0 1 0 0 4 2 2 0 0 0 0-4z"/></svg>';

const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

const LX_BATCH_TEST_CONCURRENCY = 2;
const LX_BATCH_TEST_TIMEOUT_MS = 45000;

function renderLxTestResult(box, r) {
  if (!box) return;
  const maxLabel = r?.highestQuality ? lxQualityLabel(r.highestQuality) : '—';
  const declLabel = r?.declaredMaxQuality ? lxQualityLabel(r.declaredMaxQuality) : '';
  const pills = (r?.platforms || []).map((p) => p.ok
    ? `<span class="lx-test-pill is-ok" title="${esc(p.sampleTrack || '')} · ${p.latencyMs || 0}ms">${esc(p.sourceName)}: ${esc(lxQualityLabel(p.highestQuality))} ✓</span>`
    : `<span class="lx-test-pill is-fail" title="${esc(p.error || '不可用')}">${esc(p.sourceName)}: 不可用</span>`).join('');
  box.classList.remove('hidden');
  box.classList.toggle('is-ok', Boolean(r?.ok));
  box.classList.toggle('is-fail', !r?.ok);
  const headline = r?.ok
    ? `✓ 可用 · 实测最高音质：<strong>${esc(maxLabel)}</strong>${declLabel && declLabel !== maxLabel ? `（声明最高 ${esc(declLabel)}）` : ''} · ${r.latencyMs || 0}ms`
    : `✕ ${esc(r?.summary || 'LX 源接口不可用')}`;
  box.innerHTML = `<div class="lx-test-headline">${headline}</div>${pills ? `<div class="lx-test-platforms">${pills}</div>` : ''}`;
}

/** Build the compact LX card shown inside Settings > 媒体库与设置. */
export function buildLxSettingsHtml(st, extraHtml = '') {
  const scripts = st?.scripts || [];
  const enabled = !!st?.enabled;
  const showBatchBar = scripts.length > 0 && st?.nodeAvailable !== false;
  const cards = scripts.map((sc) => {
    const formatLabel = sc.format === 'musicfree' ? 'MusicFree' : 'LX';
    const caps = (sc.sources || []).map((s) => {
      const acts = (s.actions || []).map((a) => a === 'search' ? '搜索' : a === 'musicUrl' ? '播放' : a).join('/');
      return `<span class="lx-cap" title="${esc(s.name)} · ${acts} · ${esc((s.qualitys || []).join(' / '))}">${esc(s.name)} <small>${esc(acts)}</small></span>`;
    }).join('');
    return `<div class="lx-script-card" data-lx-script="${esc(sc.id)}">
      <div class="lx-script-main">
        <div class="lx-script-title"><strong>${esc(sc.name)}</strong><span class="badge badge-muted" style="font-size:10px;padding:1px 6px;text-transform:none">${formatLabel}</span><span class="lx-version">${esc(sc.version || '—')}</span>${sc.enabled ? '<span class="lx-on">已启用</span>' : '<span class="lx-off">已停用</span>'}</div>
        <div class="lx-script-desc">${esc(sc.description || '')}${sc.author ? ` · ${esc(sc.author)}` : ''}</div>
        <div class="lx-cap-row">${caps || '<span class="lx-cap">无平台声明</span>'}</div>
        <div class="lx-test-result hidden" data-lx-test-result="${esc(sc.id)}"></div>
      </div>
      <div class="lx-script-actions">
        <button type="button" class="btn btn-secondary btn-sm" data-lx-script-test="${esc(sc.id)}">测试</button>
        <button type="button" class="btn btn-secondary btn-sm" data-lx-script-toggle="${esc(sc.id)}">${sc.enabled ? '停用' : '启用'}</button>
        <button type="button" class="btn btn-secondary btn-sm" data-lx-script-reload="${esc(sc.id)}">重载</button>
        <button type="button" class="btn btn-danger btn-sm" data-lx-script-delete="${esc(sc.id)}">删除</button>
      </div>
    </div>`;
  }).join('');

  return `<div class="panel-card lx-settings-card" id="lxSettingsCard">
    <div class="lx-settings-head">
      <div>
        <h3>在线音源与插件 <span class="lx-optional">可选</span></h3>
        <p class="panel-desc">支持自动识别 LX（洛雪）与 MusicFree 规范的 .js 音源插件，作为可选的在线搜索音源；关闭后不影响本地曲库与现有功能。</p>
      </div>
      <label class="lx-switch" title="启用或关闭在线音源插件">
        <input id="lxGlobalToggle" type="checkbox" ${enabled ? 'checked' : ''} />
        <span class="lx-switch-track"></span><span class="lx-switch-label">${enabled ? '已启用' : '未启用'}</span>
      </label>
    </div>
    ${st?.nodeAvailable === false ? '<p class="lx-warning">服务端未检测到 Node.js，LX 脚本宿主机不可用（需要 Node 18+）。</p>' : ''}
    ${showBatchBar ? `<div class="lx-batch-test-bar">
      <button type="button" class="btn btn-secondary btn-sm" id="lxBatchTestBtn">一键检测全部源</button>
      <span id="lxBatchTestSummary" class="lx-batch-test-summary"></span>
    </div>` : ''}
    <div class="lx-script-list">${cards || '<div class="lx-empty">还没有导入在线音源插件。支持自动识别 LX（洛雪）与 MusicFree 规范的 .js 音源插件，请粘贴脚本 URL 后点击「导入」。</div>'}</div>
    <div class="lx-import-row">
      <input id="lxImportUrl" type="url" placeholder="支持自动识别 LX（洛雪）与 MusicFree 规范的 .js 音源插件 URL" />
      <button class="btn btn-primary btn-sm" id="lxImportBtn" type="button">导入</button>
    </div>
    <p class="lx-footnote">本软件不内置任何第三方音源插件。导入后会自动检测并过滤失效/非音频链接；如某平台无法播放，可尝试其他平台结果或更换音源脚本。</p>
    ${extraHtml}
  </div>`;
}

/** Bind events for the LX settings card. */
export function bindLxSettingsEvents(root, opts = {}) {
  const card = root.querySelector('#lxSettingsCard');
  if (!card) return;
  const toast = opts.toast || (() => {});
  let batchRunning = false;
  let batchMasterCtrl = null;
  const activeScriptCtrls = new Set();

  const abortBatchTest = () => {
    if (batchMasterCtrl && !batchMasterCtrl.signal.aborted) {
      batchMasterCtrl.abort();
    }
    activeScriptCtrls.forEach((ctrl) => {
      try { ctrl.abort(); } catch {}
    });
  };

  const reload = () => {
    abortBatchTest();
    clearLxCache();
    if (opts.rerender) opts.rerender();
  };

  card.querySelector('#lxGlobalToggle')?.addEventListener('change', async (e) => {
    try { await api.lxSetEnabled(e.target.checked); toast(e.target.checked ? '已启用 LX 在线音源' : '已关闭 LX 在线音源', 'success'); reload(); }
    catch (err) { toast(`LX 设置失败: ${err.message}`, 'error'); e.target.checked = !e.target.checked; }
  });

  const importUrl = async (url) => {
    const clean = String(url || '').trim();
    if (!clean) { toast('请先填写 LX 自定义源脚本 URL', 'error'); return; }
    const btn = card.querySelector('#lxImportBtn');
    if (btn) { btn.disabled = true; btn.textContent = '导入并验证中…'; }
    try { const res = await api.lxImportSource(clean); toast(`已导入 LX 音源: ${res.script?.name || '脚本'}`, 'success'); reload(); }
    catch (err) { toast(`LX 源导入失败: ${err.message}`, 'error'); }
    finally { if (btn) { btn.disabled = false; btn.textContent = '导入'; } }
  };

  card.querySelector('#lxImportBtn')?.addEventListener('click', () => importUrl(card.querySelector('#lxImportUrl')?.value));
  card.querySelector('#lxImportUrl')?.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); importUrl(e.currentTarget.value); } });

  const batchBtn = card.querySelector('#lxBatchTestBtn');
  const summaryEl = card.querySelector('#lxBatchTestSummary');

  batchBtn?.addEventListener('click', async () => {
    if (batchRunning) {
      abortBatchTest();
      return;
    }
    const testBtns = [...card.querySelectorAll('[data-lx-script-test]')];
    if (!testBtns.length) return;

    batchRunning = true;
    const masterCtrl = new AbortController();
    batchMasterCtrl = masterCtrl;
    batchBtn.textContent = '停止检测';

    const total = testBtns.length;
    let completed = 0;
    let okCount = 0;
    let failCount = 0;
    let bestQuality = '';
    let bestRank = -1;
    let cursor = 0;
    const startedAt = Date.now();
    const touchedIds = new Set();

    const updateSummary = (final = false, aborted = false) => {
      if (!summaryEl) return;
      const elapsedSec = ((Date.now() - startedAt) / 1000).toFixed(1);
      const bestPart = bestQuality ? ` · 最高实测 ${lxQualityLabel(bestQuality)}` : '';
      if (!final) {
        summaryEl.textContent = `检测中 (${completed}/${total})…`;
      } else if (aborted) {
        summaryEl.textContent = `已停止检测：已完成 ${completed}/${total}（${okCount} 可用 · ${failCount} 不可用${bestPart} · ${elapsedSec}s）`;
      } else {
        summaryEl.textContent = `检测完成：${okCount}/${total} 可用 · ${failCount} 不可用${bestPart} · ${elapsedSec}s`;
      }
    };

    testBtns.forEach((b) => {
      b.disabled = true;
      const id = b.dataset.lxScriptTest;
      const box = card.querySelector(`[data-lx-test-result="${CSS.escape(id)}"]`);
      if (box) {
        box.classList.remove('hidden', 'is-ok', 'is-fail');
        box.innerHTML = '<span class="lx-test-loading">排队中…</span>';
      }
    });
    updateSummary(false);

    const runWorker = async () => {
      while (!masterCtrl.signal.aborted && card.isConnected) {
        const idx = cursor++;
        if (idx >= total) break;
        const btn = testBtns[idx];
        const id = btn.dataset.lxScriptTest;
        touchedIds.add(id);
        const box = card.querySelector(`[data-lx-test-result="${CSS.escape(id)}"]`);
        btn.textContent = '检测中…';
        if (box) {
          box.classList.remove('hidden', 'is-ok', 'is-fail');
          box.innerHTML = '<span class="lx-test-loading">检测中…</span>';
        }

        const scriptCtrl = new AbortController();
        let timedOut = false;
        const onMasterAbort = () => scriptCtrl.abort();
        masterCtrl.signal.addEventListener('abort', onMasterAbort, { once: true });
        const timeoutId = setTimeout(() => {
          timedOut = true;
          scriptCtrl.abort();
        }, LX_BATCH_TEST_TIMEOUT_MS);
        activeScriptCtrls.add(scriptCtrl);

        try {
          const r = await api.lxTestSource(id, scriptCtrl.signal);
          if (masterCtrl.signal.aborted) break;
          completed += 1;
          if (r?.ok) {
            okCount += 1;
            if (r.highestQuality) {
              const rank = lxQualityRank(r.highestQuality);
              if (rank > bestRank) {
                bestRank = rank;
                bestQuality = r.highestQuality;
              }
            }
          } else {
            failCount += 1;
          }
          renderLxTestResult(box, r || { ok: false, summary: 'LX 源接口不可用' });
        } catch (err) {
          if (masterCtrl.signal.aborted && !timedOut) {
            if (box) {
              box.classList.remove('is-ok', 'is-fail');
              box.innerHTML = '<span class="lx-test-loading">已取消检测</span>';
            }
            break;
          }
          completed += 1;
          failCount += 1;
          const msg = timedOut
            ? '检测超时（超过 45 秒未响应）'
            : (err?.message || 'LX 源接口测试失败');
          if (box) {
            box.classList.remove('hidden', 'is-ok');
            box.classList.add('is-fail');
            box.innerHTML = `<div class="lx-test-headline">✕ ${esc(msg)}</div>`;
          }
        } finally {
          clearTimeout(timeoutId);
          masterCtrl.signal.removeEventListener('abort', onMasterAbort);
          activeScriptCtrls.delete(scriptCtrl);
          btn.textContent = '测试';
          if (!masterCtrl.signal.aborted) updateSummary(false);
        }
      }
    };

    try {
      const workerCount = Math.min(LX_BATCH_TEST_CONCURRENCY, total);
      await Promise.all(Array.from({ length: workerCount }, () => runWorker()));
    } finally {
      const wasAborted = masterCtrl.signal.aborted;
      if (wasAborted) {
        testBtns.forEach((b) => {
          const id = b.dataset.lxScriptTest;
          if (touchedIds.has(id)) return;
          const box = card.querySelector(`[data-lx-test-result="${CSS.escape(id)}"]`);
          if (box) {
            box.classList.remove('is-ok', 'is-fail');
            box.innerHTML = '<span class="lx-test-loading">已取消检测</span>';
          }
        });
      }
      batchRunning = false;
      if (batchMasterCtrl === masterCtrl) batchMasterCtrl = null;
      activeScriptCtrls.clear();
      batchBtn.textContent = '一键检测全部源';
      testBtns.forEach((b) => {
        b.disabled = false;
        b.textContent = '测试';
      });
      updateSummary(true, wasAborted);
      if (!wasAborted && card.isConnected) {
        toast(`批量检测完成：${okCount}/${total} 个音源可用`, okCount > 0 ? 'success' : 'error');
      }
    }
  });

  card.querySelectorAll('[data-lx-script-test]').forEach((btn) => btn.addEventListener('click', async () => {
    if (batchRunning) return;
    const id = btn.dataset.lxScriptTest;
    const box = card.querySelector(`[data-lx-test-result="${CSS.escape(id)}"]`);
    btn.disabled = true; btn.textContent = '测试中…';
    if (box) {
      box.classList.remove('hidden', 'is-ok', 'is-fail');
      box.innerHTML = '<span class="lx-test-loading">正在检测 LX 源接口可用性与最高支持音质…</span>';
    }
    try {
      const r = await api.lxTestSource(id);
      const maxLabel = r.highestQuality ? lxQualityLabel(r.highestQuality) : '—';
      renderLxTestResult(box, r);
      toast(r.ok ? `LX 源「${r.scriptName}」测试通过，实测最高音质：${maxLabel}` : (r.summary || 'LX 源测试未通过'), r.ok ? 'success' : 'error');
    } catch (err) {
      const msg = err?.message || 'LX 源接口测试失败';
      if (box) {
        box.classList.remove('is-ok');
        box.classList.add('is-fail');
        box.innerHTML = `<div class="lx-test-headline">✕ ${esc(msg)}</div>`;
      }
      toast(msg, 'error');
    } finally {
      if (!batchRunning) {
        btn.disabled = false;
        btn.textContent = '测试';
      }
    }
  }));
  card.querySelectorAll('[data-lx-script-toggle]').forEach((btn) => btn.addEventListener('click', async () => {
    const sc = (opts.scripts || []).find((s) => s.id === btn.dataset.lxScriptToggle);
    try { await api.lxToggleSource(btn.dataset.lxScriptToggle, !(sc && sc.enabled)); reload(); }
    catch (err) { toast(err.message, 'error'); }
  }));
  card.querySelectorAll('[data-lx-script-reload]').forEach((btn) => btn.addEventListener('click', async () => {
    btn.disabled = true; btn.textContent = '重载中…';
    try { await api.lxReloadSource(btn.dataset.lxScriptReload); toast('LX 源已重载', 'success'); reload(); }
    catch (err) { toast(`重载失败: ${err.message}`, 'error'); btn.disabled = false; btn.textContent = '重载'; }
  }));
  card.querySelectorAll('[data-lx-script-delete]').forEach((btn) => btn.addEventListener('click', () => {
    const sc = (opts.scripts || []).find((s) => s.id === btn.dataset.lxScriptDelete);
    const doDelete = async () => { try { await api.lxDeleteSource(btn.dataset.lxScriptDelete); toast('LX 源已删除', 'success'); reload(); } catch (err) { toast(err.message, 'error'); } };
    if (typeof opts.confirm === 'function') opts.confirm({ title: '删除 LX 音源', message: `确定删除「${sc?.name || '该脚本'}」吗？`, confirmText: '确认删除', danger: true, onConfirm: doDelete });
    else doDelete();
  }));
}

function parseIntervalMs(text) {
  const m = String(text || '').match(/(\d{1,3}):(\d{2})/); if (!m) return 0;
  return Number(m[1]) * 60 + Number(m[2]);
}

function highestLxQualityBadge(qualitys) {
  if (!Array.isArray(qualitys) || !qualitys.length) return null;
  const list = qualitys
    .map((q) => (typeof q === 'string' ? q : q?.type || ''))
    .map((q) => String(q).trim().toLowerCase())
    .filter(Boolean);
  if (!list.length) return null;
  let best = list[0];
  let bestRank = lxQualityRank(best);
  for (let i = 1; i < list.length; i++) {
    const r = lxQualityRank(list[i]);
    if (r > bestRank) {
      best = list[i];
      bestRank = r;
    }
  }
  let label = best.toUpperCase();
  let tier = 'standard';
  if (best === 'master' || best === 'atmos' || best === 'hires' || best === 'flac24bit') {
    label = 'Hi-Res';
    tier = 'hires';
  } else if (best === 'flac') {
    label = 'FLAC';
    tier = 'lossless';
  } else if (best === '320k') {
    label = '320k';
    tier = 'high';
  } else if (best === '128k') {
    label = '128k';
    tier = 'standard';
  }
  return {
    key: best,
    label,
    tier,
    title: `最高支持 ${lxQualityLabel(best)}（可用：${list.map((q) => lxQualityLabel(q)).join(' / ')}）`,
  };
}

export function lxHitToTrack(hit, resolved = {}) {
  const r = resolved || {};
  const q = r.quality || '128k';
  const lossless = /flac/i.test(q) || /hi|atmos|master/i.test(q);
  return {
    id: `lx:${hit.token}`,
    title: hit.name || '未知歌曲',
    artist: hit.singer || '未知艺人',
    artistId: '', album: hit.albumName || '', albumId: '',
    duration: parseIntervalMs(hit.interval),
    suffix: lossless ? 'flac' : 'mp3', contentType: lossless ? 'audio/flac' : 'audio/mpeg',
    hasCover: Boolean(hit.cover), cover: hit.cover || '',
    sourceType: 'lx', sourceId: hit.scriptId, sourceName: hit.scriptName || 'LX',
    lxToken: hit.token, lxQuality: q, lxStreamUrl: r.streamUrl || '',
  };
}

/** Add the opt-in LX online search section below normal local search results. */
export async function mountLxSearch(query, isStale, opts = {}) {
  const q = String(query || '').trim();
  if (!q) return;
  let st;
  try {
    if (lxStatusCache.data && Date.now() - lxStatusCache.ts < 30000) {
      st = lxStatusCache.data;
    } else {
      st = await api.lxStatus();
      lxStatusCache = { data: st, ts: Date.now() };
    }
  } catch { return; }
  if (isStale && isStale()) return;
  const searchable = [];
  if (st?.enabled) {
    for (const sc of (st.scripts || [])) {
      if (!sc.enabled) continue;
      for (const so of (sc.sources || [])) {
        const acts = so.actions || [];
        if (acts.includes('musicUrl') || acts.includes('search')) searchable.push({ sc, so });
      }
    }
  }
  const hasLxSources = searchable.length > 0;
  const container = opts.mountEl || document.getElementById('viewContainer');
  if (!container) return;
  document.getElementById('lxResultsSection')?.remove();
  const sec = document.createElement('section'); sec.className = 'section-block lx-results-section'; sec.id = 'lxResultsSection';
  const playUnifiedQ = () => (opts.getPlayQuality ? opts.getPlayQuality() : 'original');
  const dlUnifiedQ = () => (opts.getDownloadQuality ? opts.getDownloadQuality() : playUnifiedQ());
  const coveredPlatforms = new Set();
  for (const { so } of searchable) {
    if ((so.actions || []).includes('musicUrl') && so.key) coveredPlatforms.add(so.key);
  }
  const SOURCE_LABEL = { kw: '酷我音乐', kg: '酷狗音乐', tx: 'QQ音乐', wy: '网易云音乐', mg: '咪咕音乐', bili: 'Bilibili', ytm: 'YouTube Music' };
  const isBuiltinExtHit = (hit) => hit && (hit.source === 'bili' || hit.source === 'ytm' || String(hit.token || '').startsWith('bili:') || String(hit.token || '').startsWith('ytm:'));
  const coveredText = [...coveredPlatforms].map((k) => SOURCE_LABEL[k] || k).join(' / ');
  const subHint = coveredText
    ? `当前启用源支持解析：${esc(coveredText)} · 跟随全局统一音质偏好`
    : (hasLxSources
      ? '当前没有启用支持播放的 LX 源，请在「媒体库与设置」中启用或导入音源'
      : '内置在线音源 · 跟随全局统一音质偏好');
  const qualityBtnHtml = opts.replaceMode
    ? ''
    : `<button type="button" class="lx-unified-q-btn" id="lxUnifiedQualityBtn" title="点击调整全局音质偏好">播放 ${esc(shortUnifiedQuality(playUnifiedQ()))} · 下载 ${esc(shortUnifiedQuality(dlUnifiedQ()))} ▾</button>`;
  sec.innerHTML = `<div class="lx-results-head"><div><h2 class="section-title">在线音源</h2><span class="lx-results-sub">${subHint}</span></div>${qualityBtnHtml}</div><div class="lx-results-body"><div class="lx-loading">正在查询在线音源…</div></div>`;
  const ensureSection = () => { if (!sec.isConnected) container.appendChild(sec); };
  if (hasLxSources) ensureSection();
  const body = sec.querySelector('.lx-results-body');
  const quals = [...new Set(searchable.flatMap((x) => x.so.qualitys || []))];
  quals.sort((a, b) => { const ia = LX_QUALITY_ORDER.indexOf(a), ib = LX_QUALITY_ORDER.indexOf(b); return (ia < 0 ? 99 : ia) - (ib < 0 ? 99 : ib); });
  sec.querySelector('#lxUnifiedQualityBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    opts.onOpenQuality?.();
  });

  const cacheKey = q.toLowerCase();
  const cachedEntry = getCachedLxSearch(cacheKey);
  let res;
  let allRows;
  let pageBySource;
  let exhaustedBySource;
  if (cachedEntry) {
    res = cachedEntry.res;
    allRows = cachedEntry.allRows;
    pageBySource = { ...(cachedEntry.pageBySource || { all: cachedEntry.curPage || 1 }) };
    exhaustedBySource = { ...(cachedEntry.exhaustedBySource || {}) };
  } else {
    try {
      res = await api.lxSearch(q, { limit: 30, page: 1 }, opts.signal);
    } catch (err) {
      if (err?.name === 'AbortError') return;
      if (!hasLxSources) {
        sec.remove();
        opts.onLoaded?.(0);
        return;
      }
      ensureSection();
      body.innerHTML = `<div class="lx-empty">LX 源接口反馈搜索失败：${esc(err.message)}</div>`;
      opts.onLoaded?.(0);
      return;
    }
    if (isStale && isStale()) return;
    allRows = res.results || [];
    pageBySource = { all: 1 };
    exhaustedBySource = {};
    setCachedLxSearch(cacheKey, { res, allRows, pageBySource, exhaustedBySource });
  }
  if (isStale && isStale()) return;
  let activeSource = 'all', activeAlbum = '*';
  opts.onLoaded?.(allRows.length);
  if (!allRows.length) {
    if (!hasLxSources) {
      sec.remove();
      return;
    }
    ensureSection();
    body.innerHTML = `<div class="lx-empty">${res.errors && res.errors.length ? `LX 源接口反馈无可用结果 · ${esc(res.errors[0]).slice(0, 180)}` : '未找到 LX 在线结果'}</div>`;
    return;
  }
  ensureSection();
  const counts = {};
  const sourceNames = {};
  allRows.forEach((h) => {
    if (!h?.source) return;
    counts[h.source] = (counts[h.source] || 0) + 1;
    if (!sourceNames[h.source] && h.sourceName) sourceNames[h.source] = h.sourceName;
  });
  const tabEntries = [['all', '全部']];
  const seenTabKeys = new Set(['all']);
  for (const k of Object.keys(SOURCE_LABEL)) {
    if (coveredPlatforms.has(k) || counts[k] > 0) {
      tabEntries.push([k, SOURCE_LABEL[k]]);
      seenTabKeys.add(k);
    }
  }
  for (const k of Object.keys(counts)) {
    if (!seenTabKeys.has(k)) {
      tabEntries.push([k, SOURCE_LABEL[k] || sourceNames[k] || k]);
      seenTabKeys.add(k);
    }
  }
  const sourceTabs = tabEntries
    .map(([id, label]) => `<button type="button" class="lx-source-tab ${id === 'all' ? 'active' : ''}" data-lx-source="${esc(id)}">${esc(label)}${id !== 'all' && counts[id] ? ` <span>${counts[id]}</span>` : ''}</button>`).join('');
  body.innerHTML = `<div class="lx-source-tabs" role="tablist" aria-label="LX 搜索来源">${sourceTabs}</div>
    <div class="lx-album-strip"></div>
    <div class="lx-batch-bar hidden" id="lxBatchBar">
      <label class="lx-batch-all"><input type="checkbox" id="lxSelectAllCheck" /> <span>全选当前</span></label>
      <span class="lx-batch-count" id="lxBatchCount">已选 0 首</span>
      <div class="lx-batch-actions">
        <button type="button" class="btn btn-primary btn-sm" id="lxBatchDownloadBtn">批量下载选中</button>
        <button type="button" class="btn btn-ghost btn-sm" id="lxBatchClearBtn">取消选择</button>
      </div>
    </div>
    <div class="lx-result-list"></div>
    <div class="lx-result-foot"><span class="lx-result-count"></span><button type="button" class="btn btn-secondary btn-sm" id="lxLoadMoreBtn">加载更多</button></div>
    ${res.errors?.length ? `<div class="lx-errors">部分 LX 源接口反馈异常：${esc(res.errors[0]).slice(0, 180)}</div>` : ''}`;
  const listEl = body.querySelector('.lx-result-list');
  const albumEl = body.querySelector('.lx-album-strip');
  const countEl = body.querySelector('.lx-result-count');
  const moreBtn = body.querySelector('#lxLoadMoreBtn');
  const batchBar = body.querySelector('#lxBatchBar');
  const batchCountEl = body.querySelector('#lxBatchCount');
  const selectAllCheck = body.querySelector('#lxSelectAllCheck');
  const batchDownloadBtn = body.querySelector('#lxBatchDownloadBtn');
  const batchClearBtn = body.querySelector('#lxBatchClearBtn');
  const selectedTokens = new Set();
  const loadingBySource = {};
  let replaceInFlight = false;

  const syncSourceTabCounts = () => {
    body.querySelectorAll('[data-lx-source]').forEach((tab) => {
      const id = tab.dataset.lxSource;
      if (!id || id === 'all') return;
      const baseLabel = SOURCE_LABEL[id] || sourceNames[id] || id;
      const n = counts[id] || 0;
      tab.innerHTML = `${esc(baseLabel)}${n > 0 ? ` <span>${n}</span>` : ''}`;
    });
  };

  const syncMoreBtn = () => {
    if (!moreBtn) return;
    if (loadingBySource[activeSource]) {
      moreBtn.disabled = true;
      moreBtn.textContent = '加载中…';
    } else if (exhaustedBySource[activeSource]) {
      moreBtn.disabled = true;
      moreBtn.textContent = '没有更多了';
    } else {
      moreBtn.disabled = false;
      moreBtn.textContent = '加载更多';
    }
  };

  const getVisible = () => allRows.filter((h) => (activeSource === 'all' || h.source === activeSource) && (activeAlbum === '*' || (h.albumName || '未知专辑') === activeAlbum));
  const syncBatchBar = () => {
    if (!batchBar) return;
    const count = selectedTokens.size;
    batchBar.classList.toggle('hidden', count === 0);
    if (batchCountEl) batchCountEl.textContent = `已选 ${count} 首`;
    const visible = getVisible();
    if (selectAllCheck) {
      selectAllCheck.checked = visible.length > 0 && visible.every((h) => selectedTokens.has(h.token));
    }
  };
  const expandedAlts = new Set();
  const findHitByToken = (tok) => {
    for (const h of allRows) {
      if (h.token === tok) return h;
      if (Array.isArray(h.alternatives)) {
        const alt = h.alternatives.find((a) => a.token === tok);
        if (alt) return alt;
      }
    }
    return null;
  };
  const rowsHtml = (items) => {
    const dlTargetLabel = shortUnifiedQuality(dlUnifiedQ());
    const dlTooltip = opts.replaceMode ? `以 ${dlTargetLabel} 下载替换` : `以 ${dlTargetLabel} 下载`;
    const renderOne = (h, isAlt = false) => {
      const checked = selectedTokens.has(h.token);
      const durText = (!h.interval || h.interval === '--/--') ? '—' : h.interval;
      const qualBadge = highestLxQualityBadge(h.qualitys);
      const inLib = typeof opts.getInLibraryBadge === 'function' ? opts.getInLibraryBadge(h) : null;
      const inLibHtml = inLib && inLib.label
        ? `<span class="lx-inlib-badge${inLib.tier ? ` is-${esc(inLib.tier)}` : ''}"${inLib.title ? ` title="${esc(inLib.title)}"` : ''}>${esc(inLib.label)}</span>`
        : '';
      const alts = !isAlt && Array.isArray(h.alternatives) ? h.alternatives : [];
      const isExp = expandedAlts.has(h.token);
      const srcBadgeHtml = alts.length > 0
        ? `<button type="button" class="lx-src-badge" data-lx-toggle-alts="${esc(h.token)}" style="cursor:pointer;border:1px solid var(--border-subtle,rgba(255,255,255,0.14))" title="展开切换其他 ${alts.length} 个平台源">${esc(h.sourceName)} · +${alts.length}源 ${isExp ? '▴' : '▾'}</button>`
        : `<span class="lx-src-badge">${esc(h.sourceName)}</span>`;
      const rowHtml = `<div class="lx-result-row ${checked ? 'is-selected' : ''} ${isAlt ? 'is-alt-row' : ''}" data-lx-token="${esc(h.token)}">
        ${!isAlt && opts.onBatchDownload ? `<label class="lx-row-check" title="选择用于批量下载"><input type="checkbox" data-lx-select="${esc(h.token)}" ${checked ? 'checked' : ''} /></label>` : ''}
        <div class="lx-result-cover">${h.cover ? `<img src="${esc(h.cover)}" alt="" loading="lazy" />` : SVG_NOTE}</div>
        <div class="lx-result-main"><div class="lx-result-name"><span class="lx-result-title-text">${esc(h.name)}</span>${inLibHtml}${qualBadge ? `<span class="lx-qual-badge is-${qualBadge.tier}" title="${esc(qualBadge.title)}">${esc(qualBadge.label)}</span>` : ''}</div><div class="lx-result-sub">${esc(h.singer)} · ${esc(h.albumName || '未知专辑')}</div></div>
        ${srcBadgeHtml}<span class="lx-result-dur">${esc(durText)}</span>
        <div class="lx-result-actions"><button type="button" class="btn ${opts.replaceMode ? 'btn-secondary' : 'btn-primary'} btn-sm" data-lx-play="${esc(h.token)}">播放</button><button type="button" class="btn ${opts.replaceMode ? 'btn-primary' : 'btn-secondary'} btn-sm" data-lx-download="${esc(h.token)}" title="${esc(dlTooltip)}"${opts.replaceMode && replaceInFlight ? ' disabled' : ''}>${esc(opts.downloadLabel || '下载')}</button><button type="button" class="btn btn-secondary btn-sm lx-more-btn" data-lx-more="${esc(h.token)}" title="更多操作" aria-label="更多操作">${SVG_MORE}</button></div>
      </div>`;
      if (isExp && alts.length > 0) {
        return rowHtml + alts.map((a) => renderOne(a, true)).join('');
      }
      return rowHtml;
    };
    return items.map((h) => renderOne(h, false)).join('');
  };

  selectAllCheck?.addEventListener('change', () => {
    const visible = getVisible();
    if (selectAllCheck.checked) visible.forEach((h) => selectedTokens.add(h.token));
    else visible.forEach((h) => selectedTokens.delete(h.token));
    listEl.querySelectorAll('[data-lx-select]').forEach((cb) => {
      const on = selectedTokens.has(cb.dataset.lxSelect);
      cb.checked = on;
      cb.closest('.lx-result-row')?.classList.toggle('is-selected', on);
    });
    syncBatchBar();
  });
  batchClearBtn?.addEventListener('click', () => {
    selectedTokens.clear();
    listEl.querySelectorAll('[data-lx-select]').forEach((cb) => {
      cb.checked = false;
      cb.closest('.lx-result-row')?.classList.remove('is-selected');
    });
    syncBatchBar();
  });
  batchDownloadBtn?.addEventListener('click', async () => {
    if (!opts.onBatchDownload || !selectedTokens.size) return;
    const hits = allRows.filter((h) => selectedTokens.has(h.token));
    if (!hits.length) return;
    batchDownloadBtn.disabled = true;
    const prevText = batchDownloadBtn.textContent;
    batchDownloadBtn.textContent = '加入队列中…';
    try {
      await opts.onBatchDownload(hits, toLxQuality(dlUnifiedQ()));
      selectedTokens.clear();
      listEl.querySelectorAll('[data-lx-select]').forEach((cb) => {
        cb.checked = false;
        cb.closest('.lx-result-row')?.classList.remove('is-selected');
      });
      syncBatchBar();
    } finally {
      batchDownloadBtn.disabled = false;
      batchDownloadBtn.textContent = prevText;
    }
  });

  function paint() {
    const visible = getVisible();
    const albums = new Map(); visible.forEach((h) => { const k = h.albumName || '未知专辑'; if (!albums.has(k)) albums.set(k, []); albums.get(k).push(h); });
    const albumChips = [...albums.entries()].slice(0, 10).map(([name, list]) => `<button type="button" class="lx-album-chip ${activeAlbum === name ? 'active' : ''}" data-lx-album="${esc(name)}">${esc(name)} <span>${list.length}</span></button>`).join('');
    albumEl.innerHTML = `<span>专辑分组</span><button type="button" class="lx-album-chip ${activeAlbum === '*' ? 'active' : ''}" data-lx-album="*">全部 ${visible.length}</button>${albumChips}`;
    listEl.innerHTML = visible.length ? rowsHtml(visible) : '<div class="lx-empty">该筛选下暂无结果</div>';
    countEl.textContent = `已显示 ${visible.length} 条（已载入 ${allRows.length} 条）${res.total ? ' · 约 ' + res.total + ' 条' : ''}`;
    albumEl.querySelectorAll('[data-lx-album]').forEach((chip) => chip.addEventListener('click', () => { activeAlbum = chip.dataset.lxAlbum; paint(); }));
    bindRows();
  }
  body.querySelectorAll('[data-lx-source]').forEach((tab) => tab.addEventListener('click', async () => {
    activeSource = tab.dataset.lxSource;
    activeAlbum = '*';
    body.querySelectorAll('[data-lx-source]').forEach((t) => t.classList.toggle('active', t === tab));
    syncMoreBtn();
    paint();

    const tabKey = activeSource;
    const existingForTab = allRows.filter((h) => h.source === tabKey).length;
    if (
      (tabKey === 'ytm' || tabKey === 'bili') &&
      !pageBySource[tabKey] &&
      !exhaustedBySource[tabKey] &&
      !loadingBySource[tabKey] &&
      existingForTab <= 15
    ) {
      loadingBySource[tabKey] = true;
      syncMoreBtn();
      if (existingForTab === 0 && activeSource === tabKey) {
        listEl.innerHTML = `<div class="lx-loading">正在加载 ${esc(SOURCE_LABEL[tabKey] || tabKey)} 搜索结果…</div>`;
      }
      try {
        const r = await api.lxSearch(q, { limit: 30, page: 1, source: tabKey }, opts.signal);
        if (isStale && isStale()) return;
        const got = r.results || [];
        const seen = new Set(allRows.map((h) => h.token));
        got.forEach((h) => {
          if (!seen.has(h.token)) {
            seen.add(h.token);
            allRows.push(h);
            counts[h.source] = (counts[h.source] || 0) + 1;
          }
        });
        pageBySource[tabKey] = 1;
        if (!got.length) {
          exhaustedBySource[tabKey] = true;
        }
        setCachedLxSearch(cacheKey, { res, allRows, pageBySource, exhaustedBySource });
        syncSourceTabCounts();
        if (activeSource === tabKey) {
          paint();
        }
      } catch (err) {
        if (err?.name === 'AbortError') return;
        opts.toast?.(`加载 ${SOURCE_LABEL[tabKey] || tabKey} 结果失败：${err.message}`, 'error');
        if (activeSource === tabKey) {
          paint();
        }
      } finally {
        loadingBySource[tabKey] = false;
        if (activeSource === tabKey) syncMoreBtn();
      }
    }
  }));
  moreBtn.addEventListener('click', async () => {
    const sourceKey = activeSource;
    if (loadingBySource[sourceKey]) return;
    const basePage = pageBySource[sourceKey] ?? (sourceKey === 'all' || counts[sourceKey] ? 1 : 0);
    const next = basePage + 1;
    loadingBySource[sourceKey] = true;
    syncMoreBtn();
    try {
      const r = await api.lxSearch(q, { limit: 30, page: next, ...(sourceKey === 'all' ? {} : { source: sourceKey }) }, opts.signal);
      if (isStale && isStale()) return;
      const got = r.results || [];
      if (!got.length) {
        exhaustedBySource[sourceKey] = true;
        setCachedLxSearch(cacheKey, { res, allRows, pageBySource, exhaustedBySource });
        return;
      }
      const seen = new Set(allRows.map((h) => h.token));
      got.forEach((h) => {
        if (!seen.has(h.token)) {
          seen.add(h.token);
          allRows.push(h);
          counts[h.source] = (counts[h.source] || 0) + 1;
        }
      });
      pageBySource[sourceKey] = next;
      setCachedLxSearch(cacheKey, { res, allRows, pageBySource, exhaustedBySource });
      syncSourceTabCounts();
      if (activeSource === sourceKey) paint();
    } catch (err) {
      if (err?.name === 'AbortError') return;
      opts.toast?.(`LX 源接口加载更多失败：${err.message}`, 'error');
    } finally {
      loadingBySource[sourceKey] = false;
      syncMoreBtn();
    }
  });

  async function resolveHit(hit, button, quality) {
    if (!isBuiltinExtHit(hit) && !coveredPlatforms.has(hit.source)) {
      const name = SOURCE_LABEL[hit.source] || hit.sourceName || hit.source;
      opts.toast?.(`LX 源接口不可用：当前没有启用的 LX 源支持「${name}」，请先在「媒体库与设置」中启用或导入对应音源`, 'info');
      return null;
    }
    const targetQ = quality || pickClosestLxQuality(quals, toLxQuality(playUnifiedQ()));
    const prev = button.innerHTML; button.disabled = true; button.textContent = '解析中…';
    try { const r = await api.lxResolve(hit.token, targetQ); return r; }
    catch (err) {
      const raw = String(err?.message || '').trim();
      const msg = !raw
        ? 'LX 源接口反馈该曲目当前不可用，请尝试其他平台结果或切换 LX 源'
        : (raw.includes('LX 源') ? raw : `LX 源接口反馈不可用：${raw}`);
      opts.toast?.(msg, 'error');
      return null;
    }
    finally { button.disabled = false; button.innerHTML = prev; }
  }
  function bindRows() {
    const openMenuForHit = (hit, event) => {
      const wantedQ = toLxQuality(playUnifiedQ());
      const resolveForAction = async (actionLabel) => {
        const fakeBtn = { innerHTML: '', disabled: false, textContent: '' };
        const r = await resolveHit(hit, fakeBtn, wantedQ);
        if (!r) return null;
        if (isLxQualityDowngraded(wantedQ, r.quality)) {
          opts.toast?.(`当前音源无 ${lxQualityLabel(wantedQ)}，已自动以 ${lxQualityLabel(r.quality)} ${actionLabel}`, 'info');
        }
        return r;
      };
      opts.onOpenMenu?.(hit, event, { resolveForAction });
    };
    listEl.querySelectorAll('[data-lx-toggle-alts]').forEach((btn) => {
      btn.addEventListener('click', (e) => {
        e.stopPropagation();
        const tok = btn.dataset.lxToggleAlts;
        if (expandedAlts.has(tok)) expandedAlts.delete(tok);
        else expandedAlts.add(tok);
        paint();
      });
    });
    listEl.querySelectorAll('[data-lx-select]').forEach((cb) => {
      cb.addEventListener('change', () => {
        const tok = cb.dataset.lxSelect;
        if (cb.checked) selectedTokens.add(tok);
        else selectedTokens.delete(tok);
        cb.closest('.lx-result-row')?.classList.toggle('is-selected', cb.checked);
        syncBatchBar();
      });
    });
    const isTouchTap = () =>
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(max-width: 720px), (hover: none)').matches;
    listEl.querySelectorAll('.lx-result-row').forEach((row) => {
      row.addEventListener('click', (e) => {
        if (!isTouchTap()) return;
        if (e.target.closest('button, a, input, label')) return;
        row.querySelector('[data-lx-play]')?.click();
      });
      row.addEventListener('dblclick', (e) => {
        if (e.target.closest('button, a, input, label')) return;
        window.getSelection?.()?.removeAllRanges?.();
        row.querySelector('[data-lx-play]')?.click();
      });
      row.addEventListener('contextmenu', (e) => {
        const hit = findHitByToken(row.dataset.lxToken);
        if (!hit || !opts.onOpenMenu) return;
        e.preventDefault();
        openMenuForHit(hit, e);
      });
    });
    listEl.querySelectorAll('[data-lx-play]').forEach((btn) => btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      const hit = findHitByToken(btn.dataset.lxPlay); if (!hit) return;
      const wantedQ = toLxQuality(playUnifiedQ());
      const r = await resolveHit(hit, btn, wantedQ); if (!r) return;
      if (isLxQualityDowngraded(wantedQ, r.quality)) opts.toast?.(`当前音源无 ${lxQualityLabel(wantedQ)}，已自动以 ${lxQualityLabel(r.quality)} 播放`, 'info');
      opts.onPlay?.(hit, r);
    }));
    listEl.querySelectorAll('[data-lx-more]').forEach((btn) => btn.addEventListener('click', (e) => {
      e.stopPropagation();
      const hit = findHitByToken(btn.dataset.lxMore); if (!hit) return;
      openMenuForHit(hit, e);
    }));
    const setAllDownloadDisabled = (disabled) => {
      listEl.querySelectorAll('[data-lx-download]').forEach((b) => {
        b.disabled = disabled;
      });
    };
    listEl.querySelectorAll('[data-lx-download]').forEach((btn) => btn.addEventListener('click', async (e) => {
      e.stopPropagation();
      if (opts.replaceMode && replaceInFlight) return;
      const hit = findHitByToken(btn.dataset.lxDownload); if (!hit) return;
      const wantedDlQ = toLxQuality(dlUnifiedQ());
      if (opts.replaceMode) {
        replaceInFlight = true;
        setAllDownloadDisabled(true);
      }
      try {
        const r = await resolveHit(hit, btn, wantedDlQ); if (!r) return;
        const actualQ = r.quality || wantedDlQ;
        if (isLxQualityDowngraded(wantedDlQ, actualQ) && !shouldAutoAcceptDowngrade() && opts.confirmDowngrade) {
          const ok = await opts.confirmDowngrade({
            title: hit.name || '该歌曲',
            requestedLabel: lxQualityLabel(wantedDlQ),
            actualLabel: lxQualityLabel(actualQ),
            actionLabel: opts.replaceMode ? '下载替换' : '下载',
          });
          if (!ok) return;
        } else if (isLxQualityDowngraded(wantedDlQ, actualQ)) {
          opts.toast?.(`当前音源无 ${lxQualityLabel(wantedDlQ)}，已自动降级下载 ${lxQualityLabel(actualQ)}`, 'info');
        }
        if (opts.onDownload) {
          if (opts.replaceMode) setAllDownloadDisabled(true);
          await opts.onDownload(hit, r, actualQ, btn);
          return;
        }
        const a = document.createElement('a'); a.href = r.streamUrl + '&download=1'; a.download = ''; a.addEventListener('click', (ev) => ev.stopPropagation(), { once: true }); document.body.appendChild(a); a.click(); a.remove();
        opts.toast?.(`已开始下载（${lxQualityLabel(actualQ)}）`, 'success');
      } finally {
        if (opts.replaceMode) {
          replaceInFlight = false;
          setAllDownloadDisabled(false);
        }
      }
    }));
  }
  syncMoreBtn();
  paint();

}
