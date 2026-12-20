const SHELL_CACHE = 'auralis-shell-v30';
const OFFLINE_CACHE = 'openmusic-offline-v1';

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
  '/js/lrc.js',
  '/js/offline.js',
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
          .filter((k) => k !== SHELL_CACHE && k !== OFFLINE_CACHE)
          .map((k) => caches.delete(k))
      )
    ).then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (event.request.method !== 'GET') return;

  // Offline-cached audio fallback (also falls back to ignoreSearch so quality params won't break offline playback)
  if (url.pathname.startsWith('/api/stream/')) {
    event.respondWith(
      caches.open(OFFLINE_CACHE).then((cache) =>
        cache
          .match(event.request)
          .then((cached) => cached || cache.match(event.request, { ignoreSearch: true }))
          .then((cached) => cached || fetch(event.request))
      )
    );
    return;
  }

  // Cover images: prefer real cached cover when offline, never pin an SVG placeholder over live cover
  if (url.pathname.startsWith('/api/cover/')) {
    event.respondWith(
      caches.open(OFFLINE_CACHE).then((cache) =>
        cache
          .match(event.request)
          .then((cached) => cached || cache.match(event.request, { ignoreSearch: true }))
          .then((cached) => {
            const ct = cached ? (cached.headers.get('content-type') || '').toLowerCase() : '';
            if (cached && !ct.includes('svg')) return cached;
            return fetch(event.request).catch(() => cached || new Response('', { status: 503 }));
          })
      )
    );
    return;
  }

  // Offline-cached lyrics fallback: network-first, fall back to offline cache when server is unreachable
  if (url.pathname.startsWith('/api/lyrics/')) {
    event.respondWith(
      fetch(event.request).catch(() =>
        caches.open(OFFLINE_CACHE).then((cache) =>
          cache
            .match(event.request)
            .then((cached) => cached || cache.match(event.request, { ignoreSearch: true }))
            .then((cached) => cached || new Response('', { status: 503 }))
        )
      )
    );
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
        caches.match(event.request).then((cached) => {
          if (cached) return cached;
          if (event.request.mode === 'navigate') {
            return caches.match('/index.html').then((idx) => idx || new Response('', { status: 503 }));
          }
          return new Response('', { status: 503 });
        })
      )
  );
});
