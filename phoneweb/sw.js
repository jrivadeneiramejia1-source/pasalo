"use strict";
/* Pásalo — copia sin conexión de la página (solo cuando se abre desde un sitio web, sin computador).
   Después de abrirla una vez con internet, sigue funcionando sin internet. */
const CACHE = "pasalo-v1";
const FILES = ["./", "static/qr-gen.js", "static/qr-scan.js", "static/p2p.js", "static/phone.js", "static/icon.svg", "static/icon-180.png", "static/icon-192.png", "static/icon-512.png", "static/manifest.webmanifest"];

self.addEventListener("install", (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(FILES)).then(() => self.skipWaiting()));
});
self.addEventListener("activate", (e) => {
  e.waitUntil(caches.keys().then((ks) => Promise.all(ks.filter((k) => k !== CACHE).map((k) => caches.delete(k)))).then(() => self.clients.claim()));
});
self.addEventListener("fetch", (e) => {
  const req = e.request;
  const url = new URL(req.url);
  if (req.method !== "GET" || url.origin !== location.origin) return;
  // la página y sus archivos: primero la red (para tener la última versión) y, sin red, la copia guardada
  const known = FILES.some((f) => new URL(f, self.registration.scope).href === url.href) || req.mode === "navigate";
  if (!known) return;
  e.respondWith(
    fetch(req).then((r) => {
      if (r.ok) { const copy = r.clone(); caches.open(CACHE).then((c) => c.put(req.mode === "navigate" ? "./" : req, copy)); }
      return r;
    }).catch(() => caches.match(req.mode === "navigate" ? "./" : req))
  );
});
