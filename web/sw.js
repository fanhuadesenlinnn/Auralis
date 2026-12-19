const CACHE_NAME = 'openmusic-shell-v3';
const OFFLINE_CACHE = 'openmusic-offline-v1';
const SHELL_ASSETS = [
  '/',
  '/index.html',
  '/styles.css',
  '/manifest.json',
  '/icons/icon.svg',
  '/js/app.js',
  '/js/api.js',
  '/js/player.js',
  '/js/lrc.js',
  '/js/connect.js',
  '/js/offline.js',
];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) => cache.addAll(SHELL_ASSETS)).catch(() => {})
  );
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(
        keys
          .filter((k) => k !== CACHE_NAME && k !== OFFLINE_CACHE)
          .map((k) => caches.delete(k))
      )
    )
  );
  self.clients.claim();
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  if (event.request.method !== 'GET') return;

  // Serve offline-cached audio or covers when network is unavailable
  if (url.pathname.startsWith('/api/stream/') || url.pathname.startsWith('/api/cover/')) {
    event.respondWith(
      fetch(event.request).catch(() => caches.open(OFFLINE_CACHE).then((c) => c.match(event.request)))
    );
    return;
  }

  if (url.pathname.startsWith('/api/') || url.pathname.startsWith('/rest/')) {
    return;
  }

  // Network-First for app shell assets
  event.respondWith(
    fetch(event.request)
      .then((res) => {
        if (res && res.status === 200 && res.type === 'basic') {
          const copy = res.clone();
          caches.open(CACHE_NAME).then((cache) => cache.put(event.request, copy));
        }
        return res;
      })
      .catch(() => caches.match(event.request).then((cached) => cached || caches.match('/index.html')))
  );
});
