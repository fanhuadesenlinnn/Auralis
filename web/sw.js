const SHELL_CACHE = 'auralis-shell-v33';
const OFFLINE_CACHE = 'openmusic-offline-v1';
const AUTO_MEDIA_CACHE = 'auralis-media-cache-v1';
const COVER_CACHE = 'auralis-cover-cache-v1';

const KEEP_CACHES = new Set([SHELL_CACHE, OFFLINE_CACHE, AUTO_MEDIA_CACHE, COVER_CACHE]);

const SHELL_ASSETS = [
  '/',
  '/index.html',
  '/styles.css',
  '/manifest.json',
  '/icons/icon.svg',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
  '/js/api.js',
  '/js/color.js',
  '/js/connect.js',
  '/js/cover_picker.js',
  '/js/lrc.js',
  '/js/offline.js',
  '/js/podcasts.js',
  '/js/quality.js',
  '/js/player.js',
  '/js/app.js',
  '/js/lx.js',
];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(SHELL_CACHE).then((cache) => cache.addAll(SHELL_ASSETS)).then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(
        keys
          .filter((k) => !KEEP_CACHES.has(k))
          .map((k) => caches.delete(k))
      )
    ).then(() => self.clients.claim())
  );
});

async function notifyClients(payload) {
  try {
    const list = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
    for (const client of list) {
      client.postMessage(payload);
    }
  } catch {}
}

function isRealCoverImage(res) {
  if (!res || !res.ok) return false;
  const ct = (res.headers.get('content-type') || '').toLowerCase();
  return ct.startsWith('image/') && !ct.includes('svg');
}

async function buildRangeResponse(cached, rangeHeader) {
  const blob = await cached.blob();
  const total = blob.size;
  const ct = cached.headers.get('content-type') || 'audio/mpeg';
  const match = /^bytes=(\d*)-(\d*)$/i.exec(String(rangeHeader || '').trim());
  if (!match || total === 0) {
    return new Response(null, {
      status: 416,
      headers: { 'Content-Range': `bytes */${total}` },
    });
  }
  let start;
  let end;
  if (match[1] === '' && match[2] !== '') {
    const suffix = parseInt(match[2], 10);
    start = Math.max(0, total - suffix);
    end = total - 1;
  } else {
    start = parseInt(match[1], 10);
    end = match[2] !== '' ? Math.min(parseInt(match[2], 10), total - 1) : total - 1;
  }
  if (Number.isNaN(start) || Number.isNaN(end) || start < 0 || start >= total || end < start) {
    return new Response(null, {
      status: 416,
      headers: { 'Content-Range': `bytes */${total}` },
    });
  }
  const sliced = blob.slice(start, end + 1, ct);
  const headers = new Headers();
  headers.set('Content-Type', ct);
  headers.set('Content-Range', `bytes ${start}-${end}/${total}`);
  headers.set('Accept-Ranges', 'bytes');
  headers.set('Content-Length', String(sliced.size));
  return new Response(sliced, {
    status: 206,
    statusText: 'Partial Content',
    headers,
  });
}

async function handleStreamRequest(request) {
  const rangeHeader = request.headers.get('range');

  // 1. Permanent offline download bucket
  const offlineCache = await caches.open(OFFLINE_CACHE);
  const offlineHit =
    (await offlineCache.match(request)) ||
    (await offlineCache.match(request, { ignoreSearch: true }));
  if (offlineHit) {
    return rangeHeader ? buildRangeResponse(offlineHit, rangeHeader) : offlineHit;
  }

  // 2. Auto playback LRU cache bucket (exact quality match when online)
  const autoCache = await caches.open(AUTO_MEDIA_CACHE);
  const exactAutoHit = await autoCache.match(request);
  if (exactAutoHit) {
    notifyClients({ type: 'CACHE_MEDIA_TOUCH', url: request.url });
    return rangeHeader ? buildRangeResponse(exactAutoHit, rangeHeader) : exactAutoHit;
  }

  // 3. Online fetch, falling back to any cached quality in auto cache if network fails
  try {
    return await fetch(request);
  } catch (err) {
    const anyAutoHit = await autoCache.match(request, { ignoreSearch: true });
    if (anyAutoHit) {
      notifyClients({ type: 'CACHE_MEDIA_TOUCH', url: request.url });
      return rangeHeader ? buildRangeResponse(anyAutoHit, rangeHeader) : anyAutoHit;
    }
    throw err;
  }
}

async function handleCoverRequest(request, url) {
  const canonicalUrl = `${url.origin}${url.pathname}`;
  const isBust = url.searchParams.has('t');

  const [offlineCache, coverCache] = await Promise.all([
    caches.open(OFFLINE_CACHE),
    caches.open(COVER_CACHE),
  ]);

  if (!isBust) {
    const offlineHit =
      (await offlineCache.match(request)) ||
      (await offlineCache.match(canonicalUrl, { ignoreSearch: true }));
    if (isRealCoverImage(offlineHit)) return offlineHit;

    const coverHit = await coverCache.match(canonicalUrl, { ignoreSearch: true });
    if (isRealCoverImage(coverHit)) {
      notifyClients({ type: 'CACHE_COVER_TOUCH', key: url.pathname });
      return coverHit;
    }
  }

  try {
    const res = await fetch(request);
    if (isRealCoverImage(res)) {
      const cloneForCover = res.clone();
      const clHeader = Number(res.headers.get('content-length') || 0);
      coverCache.put(canonicalUrl, cloneForCover).then(async () => {
        let size = clHeader;
        if (!size) {
          try {
            const stored = await coverCache.match(canonicalUrl);
            if (stored) size = (await stored.blob()).size;
          } catch {}
        }
        notifyClients({ type: 'CACHE_COVER_PUT', key: url.pathname, size });
      }).catch(() => {});

      if (isBust) {
        offlineCache.match(canonicalUrl, { ignoreSearch: true }).then((existing) => {
          if (existing) offlineCache.put(canonicalUrl, res.clone()).catch(() => {});
        }).catch(() => {});
      }
    }
    return res;
  } catch {
    const fallback =
      (await offlineCache.match(canonicalUrl, { ignoreSearch: true })) ||
      (await coverCache.match(canonicalUrl, { ignoreSearch: true }));
    return fallback || new Response('', { status: 503 });
  }
}

async function handleLyricsRequest(request, url) {
  const canonicalUrl = `${url.origin}${url.pathname}`;
  const [offlineCache, autoCache] = await Promise.all([
    caches.open(OFFLINE_CACHE),
    caches.open(AUTO_MEDIA_CACHE),
  ]);

  const cached =
    (await offlineCache.match(request)) ||
    (await offlineCache.match(canonicalUrl, { ignoreSearch: true })) ||
    (await autoCache.match(request)) ||
    (await autoCache.match(canonicalUrl, { ignoreSearch: true }));

  const networkPromise = fetch(request)
    .then((res) => {
      if (res.ok) {
        autoCache.put(canonicalUrl, res.clone()).catch(() => {});
      }
      return res;
    })
    .catch(() => null);

  if (cached) {
    // Return cached lyrics immediately and refresh in background (SWR)
    networkPromise.catch(() => {});
    return cached;
  }

  const fresh = await networkPromise;
  return fresh || new Response('', { status: 503 });
}

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (event.request.method !== 'GET') return;

  if (url.pathname.startsWith('/api/stream/')) {
    event.respondWith(handleStreamRequest(event.request));
    return;
  }

  if (url.pathname.startsWith('/api/cover/')) {
    event.respondWith(handleCoverRequest(event.request, url));
    return;
  }

  if (url.pathname.startsWith('/api/lyrics/')) {
    event.respondWith(handleLyricsRequest(event.request, url));
    return;
  }

  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/rest/')) {
    return;
  }

  event.respondWith(
    fetch(event.request)
      .then((res) => {
        if (res.ok) {
          const clone = res.clone();
          caches.open(SHELL_CACHE).then((cache) => cache.put(event.request, clone));
        }
        return res;
      })
      .catch(() =>
        caches.match(event.request, { ignoreSearch: true }).then((cached) => {
          if (cached) return cached;
          if (event.request.mode === 'navigate') {
            return caches.match('/index.html', { ignoreSearch: true }).then((idx) => idx || new Response('', { status: 503 }));
          }
          return new Response('', { status: 503 });
        })
      )
  );
});
