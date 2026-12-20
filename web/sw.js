const SHELL_CACHE = 'auralis-shell-v18';
const OFFLINE_CACHE = 'openmusic-offline-v1';

const SHELL_ASSETS = [
  '/',
  '/index.html',
  '/styles.css',
  '/manifest.json',
  '/icons/icon.svg',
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

  // Offline-cached audio & cover fallback
  if (url.pathname.startsWith('/api/stream/') || url.pathname.startsWith('/api/cover/')) {
    event.respondWith(
      caches.open(OFFLINE_CACHE).then((cache) =>
        cache.match(event.request).then((cached) => cached || fetch(event.request))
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
          if (event.request.mode === 'navigate') return caches.match('/index.html');
          return undefined;
        })
      )
  );
});
