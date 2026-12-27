const CACHE_NAME = 'tooko-shell-v42';
const SHELL_ASSETS = [
  '/',
  '/index.html',
  '/style.css?v=42',
  '/app.js?v=42',
  '/i18n.js?v=42',
  '/qr.js?v=42',
  '/manifest.json?v=2',
  '/icon-512.png?v=2',
  '/icon-192.png?v=2',
];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(CACHE_NAME)
      .then((cache) => cache.addAll(SHELL_ASSETS))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(
        keys
          .filter((k) => k.startsWith('tooko-') && k !== CACHE_NAME)
          .map((k) => caches.delete(k))
      )
    )
  );
  self.clients.claim();
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);

  // PWA Web Share Target handler: forward multipart share with credentials, then redirect home.
  if (event.request.method === 'POST' && url.pathname === '/share' && url.origin === self.location.origin) {
    event.respondWith(
      (async () => {
        try {
          const formData = await event.request.formData();
          const res = await fetch('/share', {
            method: 'POST',
            body: formData,
            credentials: 'include',
            redirect: 'follow',
          });
          if (res.url) {
            const target = new URL(res.url, self.location.origin);
            if (target.origin === self.location.origin) {
              return Response.redirect(target.href, 303);
            }
          }
          if (!res.ok) {
            return Response.redirect(
              new URL('/?share_error=failed', self.location.origin).href,
              303
            );
          }
          return Response.redirect(new URL('/', self.location.origin).href, 303);
        } catch {
          return Response.redirect(
            new URL('/?share_error=network', self.location.origin).href,
            303
          );
        }
      })()
    );
    return;
  }

  if (event.request.method !== 'GET' || url.pathname.startsWith('/api/') || url.pathname.startsWith('/s/') || url.pathname.startsWith('/join/')) {
    return;
  }

  event.respondWith(
    fetch(event.request)
      .then((res) => {
        if (res.ok && url.origin === self.location.origin) {
          const copy = res.clone();
          caches.open(CACHE_NAME).then((cache) => cache.put(event.request, copy));
        }
        return res;
      })
      .catch(() =>
        event.request.mode === 'navigate'
          ? caches.match(event.request).then((r) => r || caches.match('/'))
          : caches.match(event.request)
      )
  );
});
