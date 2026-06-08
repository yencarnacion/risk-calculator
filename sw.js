const CACHE_NAME = "risk-calculator-v4";
const SCOPE_URL = self.registration.scope;
const INDEX_URL = new URL("index.html", SCOPE_URL).toString();
const API_PATH = new URL("api/", SCOPE_URL).pathname;
const APP_SHELL = [
  "./",
  "index.html",
  "styles.css",
  "defaults.js",
  "app.js",
  "manifest.json",
  "icon.svg"
].map((path) => new URL(path, SCOPE_URL).toString());

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) => Promise.all(
      APP_SHELL.map((url) => cache.add(url).catch(() => undefined))
    ))
  );
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches.keys().then((keys) => Promise.all(
      keys.filter((key) => key !== CACHE_NAME).map((key) => caches.delete(key))
    ))
  );
  self.clients.claim();
});

self.addEventListener("fetch", (event) => {
  const req = event.request;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (url.pathname.startsWith(API_PATH)) return;

  if (req.mode === "navigate") {
    event.respondWith(
      fetch(req).then((res) => {
        const copy = res.clone();
        caches.open(CACHE_NAME).then((cache) => {
          cache.put(SCOPE_URL, copy.clone());
          cache.put(INDEX_URL, copy);
        });
        return res;
      }).catch(() => caches.match(INDEX_URL).then((cached) => cached || caches.match(SCOPE_URL)))
    );
    return;
  }

  event.respondWith(
    caches.match(req).then((cached) => {
      const fetchPromise = fetch(req).then((res) => {
        if (req.method === "GET" && res.ok) {
          const copy = res.clone();
          caches.open(CACHE_NAME).then((cache) => cache.put(req, copy));
        }
        return res;
      }).catch(() => cached || caches.match(INDEX_URL));
      return cached || fetchPromise;
    })
  );
});
