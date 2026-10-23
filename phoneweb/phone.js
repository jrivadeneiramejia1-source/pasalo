"use strict";
/* Pásalo — página para teléfono.
   Dos modos:
   - "pc":    se abrió desde el código QR del computador (Pásalo está ahí): enviar al computador,
              bajar del computador y pasar archivos a otros teléfonos (directo o por el computador).
   - "alone": se abrió sin computador: solo la conexión directa entre dos teléfonos con códigos QR. */

const $ = (s) => document.querySelector(s);
const nf = new Intl.NumberFormat("es-CO", { maximumFractionDigits: 1 });
const fmt = (n) => { const u = ["B", "KB", "MB", "GB", "TB"]; let i = 0; while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; } return (i === 0 ? Math.round(n) : nf.format(n)) + " " + u[i]; };
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const ua = navigator.userAgent;
const defaultName = /iPhone/.test(ua) ? "iPhone" : /iPad/.test(ua) ? "iPad" : /Android/.test(ua) ? "Teléfono Android" : "Teléfono";
const store = {
  get(k) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* sin almacenamiento */ } },
};
const JSON_H = { "Content-Type": "application/json" };

let mode = null; // "pc" | "alone"
let info = null; // lo que dice el computador (modo pc)
let me = null; // { id, name } en la sala (modo pc)
let wake = null;

class Fatal extends Error {}

async function keepAwake(on) {
  try {
    if (on && !wake && navigator.wakeLock) wake = await navigator.wakeLock.request("screen");
    else if (!on && wake) { await wake.release(); wake = null; }
  } catch { wake = null; }
}

/* ============================================================ el computador */
const pc = { picked: [], busy: false, session: null, xhr: null, canceled: false };

async function refresh() {
  try {
    const r = await fetch("api/info", { cache: "no-store" });
    if (!r.ok) throw new Error("http " + r.status);
    info = await r.json();
    if (!mode) mode = "pc";
    $("#offline").hidden = true;
  } catch {
    // Servida por el computador (la dirección tiene /m/<clave>/): si no responde, es que se perdió la conexión.
    if (!mode && !/\/m\/[0-9a-f]+\//.test(location.pathname)) { mode = "alone"; return; }
    if (!mode) mode = "pc";
    $("#offline").hidden = false;
    return;
  }
  renderPC();
}

function renderPC() {
  if (mode !== "pc" || !info) return;
  $("#who").textContent = "Conectado con " + info.name;
  $("#ver").textContent = info.version;
  $("#notRecv").hidden = info.receiving || pc.busy;
  $("#getCard").hidden = !info.share;
  const ul = $("#items");
  const sig = JSON.stringify(info.items);
  if (ul.dataset.sig !== sig) {
    ul.dataset.sig = sig;
    ul.innerHTML = info.items.length ? info.items.map((it) =>
      `<li><span class="nm">${esc(it.name)}${it.isDir ? ".zip" : ""}</span><span class="sz">${it.ready ? fmt(it.size) : "…"}</span>` +
      `<a class="st" href="get/${encodeURIComponent(it.id)}" download>Bajar</a></li>`).join("")
      : '<li><span class="muted">El computador todavía no eligió nada para enviarte.</span></li>';
  }
}

function drawPicked() {
  const total = pc.picked.reduce((a, f) => a + f.size, 0);
  $("#list").innerHTML = pc.picked.map((f, i) =>
    `<li><span class="nm">${esc(f.name)}</span><span class="sz">${fmt(f.size)}</span><span class="st" id="st${i}"></span></li>`).join("");
  $("#sendBtn").hidden = pc.busy || pc.picked.length === 0;
  $("#sendBtn").textContent = "Enviar " + (pc.picked.length === 1 ? "1 archivo" : pc.picked.length + " archivos") + " (" + fmt(total) + ")";
  $("#pickBtn").hidden = pc.busy || pc.picked.length > 0;
}

function setStatus(msg, cls) {
  const s = $("#status");
  s.textContent = msg;
  s.className = "note " + (cls || "");
}

function putOnce(ctx, url, blob, offset, onProgress) {
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest();
    ctx.xhr = x;
    x.open("PUT", url);
    if (offset > 0) x.setRequestHeader("X-Pasalo-Offset", String(offset));
    x.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(offset + e.loaded); };
    x.onload = () => resolve({ status: x.status, body: x.responseText });
    x.onerror = () => reject(new Error("red"));
    x.ontimeout = () => reject(new Error("red"));
    x.onabort = () => reject(new Error(ctx.canceled ? "cancelado" : "red"));
    x.send(blob);
  });
}

// Sube un archivo al computador; si la conexión se corta, pregunta hasta dónde llegó y continúa desde ahí.
async function uploadFile(ctx, i, file, onProgress, onRetry) {
  let offset = 0, fails = 0;
  for (;;) {
    if (ctx.canceled) throw new Fatal("cancelado");
    try {
      const r = await putOnce(ctx, "api/upload/" + ctx.session + "/" + i, file.slice(offset), offset, onProgress);
      if (r.status === 200) return;
      if (r.status === 409) {
        let j = {}; try { j = JSON.parse(r.body); } catch { /* sin cuerpo */ }
        if (j.error === "offset") { offset = j.have || 0; continue; }
      } else if (r.status === 410) throw new Fatal("El computador canceló la recepción.");
      else if (r.status === 404) throw new Fatal("El computador cerró la transferencia.");
      else if (r.status === 400 || r.status === 403) throw new Fatal("El computador no aceptó «" + file.name + "».");
      throw new Error("http " + r.status);
    } catch (e) {
      if (e instanceof Fatal || ctx.canceled) throw e;
      if (++fails > 25) throw new Fatal("Se perdió la conexión con el computador.");
      onRetry && onRetry();
      await sleep(Math.min(5000, 800 * fails));
      try {
        const st = await (await fetch("api/status/" + ctx.session + "/" + i, { cache: "no-store" })).json();
        if (st.state === "done") return;
        offset = st.state === "partial" ? st.bytes : 0;
      } catch { /* sigue sin red: se reintenta */ }
    }
  }
}

async function sendToComputer() {
  if (!pc.picked.length || pc.busy) return;
  Object.assign(pc, { busy: true, canceled: false, session: null });
  $("#sendBtn").hidden = true; $("#pickBtn").hidden = true; $("#notRecv").hidden = true;
  $("#cancelBtn").hidden = false; $("#progress").hidden = false;
  $("#barFill").style.width = "0%";
  keepAwake(true);
  const total = pc.picked.reduce((a, f) => a + f.size, 0);
  let doneBytes = 0;
  try {
    setStatus("Esperando que acepten en el computador…");
    const r = await fetch("api/offer", {
      method: "POST", headers: JSON_H,
      body: JSON.stringify({ from: { name: me ? me.name : defaultName }, files: pc.picked.map((f) => ({ name: f.name, size: f.size, mtime: Math.floor((f.lastModified || 0) / 1000) })) }),
    });
    const j = await r.json().catch(() => ({}));
    if (r.status === 403) throw new Fatal("El computador rechazó el envío.");
    if (r.status === 409) throw new Fatal("El computador no está en modo Recibir. Pulsa «Recibir» allá.");
    if (r.status === 507) throw new Fatal("No alcanza el espacio en el computador: hacen falta " + fmt(j.need || total) + " y tiene " + fmt(j.free || 0) + " libres.");
    if (!r.ok || !j.session) throw new Fatal(j.error || "El computador no pudo recibir. Intenta de nuevo.");
    pc.session = j.session;
    for (let i = 0; i < pc.picked.length; i++) {
      const f = pc.picked[i], st = $("#st" + i);
      if (st) st.textContent = "…";
      await uploadFile(pc, i, f, (sent) => {
        const pct = Math.floor(((doneBytes + sent) / Math.max(total, 1)) * 100);
        $("#barFill").style.width = Math.min(pct, 100) + "%";
        setStatus("Enviando " + (i + 1) + " de " + pc.picked.length + " · " + Math.min(pct, 100) + "%");
        if (st) st.textContent = Math.floor((sent / Math.max(f.size, 1)) * 100) + "%";
      }, () => setStatus("Se cortó la conexión. Reconectando…", "bad"));
      doneBytes += f.size;
      if (st) { st.textContent = "✓"; st.className = "st ok"; }
    }
    const fin = await fetch("api/finish/" + pc.session, { method: "POST" });
    if (!fin.ok) throw new Fatal("El computador no pudo terminar de guardar los archivos.");
    $("#barFill").style.width = "100%";
    setStatus("¡Listo! Se enviaron " + (pc.picked.length === 1 ? "1 archivo" : pc.picked.length + " archivos") + ".", "ok");
    $("#againBtn").hidden = false;
    pc.picked = [];
  } catch (e) {
    if (pc.canceled) setStatus("Envío cancelado.", "bad");
    else setStatus(e instanceof Fatal ? e.message : "No se pudo enviar. Revisa la conexión e intenta de nuevo.", "bad");
    $("#sendBtn").hidden = false; $("#sendBtn").textContent = "Reintentar";
    if (pc.session && !pc.canceled) fetch("api/cancel/" + pc.session, { method: "POST" }).catch(() => {});
  } finally {
    pc.busy = false; pc.xhr = null;
    $("#cancelBtn").hidden = true;
    keepAwake(false);
    refresh();
  }
}

/* ============================================================ avisos y progreso (con otro teléfono) */
const xfer = { cancel: null };

function showX(title, status, pct, opts = {}) {
  $("#xfer").hidden = false;
  $("#xTitle").textContent = title;
  $("#xStatus").textContent = status || "";
  $("#xStatus").className = "note " + (opts.cls || "");
  $("#xBar").style.width = (pct == null ? 0 : Math.min(100, pct)) + "%";
  $("#xBar").parentElement.hidden = pct == null;
  xfer.cancel = opts.cancel || null;
  $("#xCancel").hidden = !xfer.cancel;
}
function hideXLater(ms = 6000) { setTimeout(() => { if (!xfer.cancel) $("#xfer").hidden = true; }, ms); }
$("#xCancel").onclick = () => xfer.cancel && xfer.cancel();

let lastTick = 0;
function progressUI(p) {
  const now = Date.now();
  if (now - lastTick < 120 && p.done < p.total) return;
  lastTick = now;
  const pct = Math.floor((p.done / Math.max(p.total, 1)) * 100);
  const verb = p.dir === "send" ? "Enviando" : "Recibiendo";
  showX(`${verb} ${p.n > 1 ? `(${p.i + 1} de ${p.n}) ` : ""}${p.name}`, `${fmt(p.done)} de ${fmt(p.total)} · ${pct}%`, pct, { cancel: xfer.cancel });
}

// Pregunta si se acepta lo que quieren mandar. Devuelve true o false.
const askQueue = [];
let asking = false;
function askIncoming({ title, sub, warn }) {
  return new Promise((resolve) => { askQueue.push({ title, sub, warn, resolve }); nextAsk(); });
}
function nextAsk() {
  if (asking || !askQueue.length) return;
  asking = true;
  const q = askQueue.shift();
  $("#inTitle").textContent = q.title;
  $("#inSub").textContent = q.sub;
  $("#inWarn").hidden = !q.warn;
  $("#inWarn").textContent = q.warn || "";
  $("#ovIn").hidden = false;
  const done = (v) => { $("#ovIn").hidden = true; asking = false; q.resolve(v); nextAsk(); };
  $("#inYes").onclick = () => done(true);
  $("#inNo").onclick = () => done(false);
}
const BIG = 1.5 * 1024 * 1024 * 1024;
const bigWarn = (total, direct) => (direct && total > BIG ? "Es muy pesado para recibirlo directo en un teléfono (puede fallar por falta de memoria). Mejor pídele que lo mande «por el computador»." : "");

// Archivos recibidos directo: quedan en la memoria de la página hasta guardarlos.
function addReceived(f) {
  $("#recvBox").hidden = false;
  const li = document.createElement("li");
  li.innerHTML = `<span class="nm">${esc(f.name)}</span><span class="sz">${fmt(f.size)}</span><a class="st" href="${f.url}" download="${esc(f.name)}">Guardar</a>`;
  $("#recvList").append(li);
}

/* ============================================================ conexión directa (WebRTC) */
function newLink(extra = {}) {
  const link = new PasaloP2P.Link({
    name: (me && me.name) || store.get("pasalo.name") || defaultName,
    hostIP: me && me.ip, // la dirección real de este teléfono, vista por el computador
    onincoming: async (offer, accept, reject) => {
      const who = offer.from || extra.fromName || "Otro teléfono";
      const ok = await askIncoming({
        title: `${who} quiere enviarte ${offer.files.length === 1 ? "un archivo" : offer.files.length + " archivos"}`,
        sub: fmt(offer.total) + " · " + offer.files.slice(0, 3).map((f) => f.name).join(", ") + (offer.files.length > 3 ? "…" : ""),
        warn: bigWarn(offer.total, true),
      });
      if (ok) { keepAwake(true); accept(); showX("Recibiendo…", "", 0, { cancel: () => link.cancel() }); } else reject();
    },
    onprogress: progressUI,
    onfile: addReceived,
    ondone: (i) => { showX("¡Listo!", `Recibiste ${i.files === 1 ? "1 archivo" : i.files + " archivos"} de ${i.from} (${fmt(i.bytes)}).`, 100, { cls: "ok" }); keepAwake(false); hideXLater(); extra.onDone && extra.onDone(); },
    onerror: (m) => { showX("No se pudo recibir", m, null, { cls: "bad" }); keepAwake(false); },
    onstate: (s) => extra.onstate && extra.onstate(s, link),
  });
  return link;
}

/* ---- con el computador de sala ---- */
const room = { after: 0, peers: [], pending: new Map(), links: new Map(), polling: false };

const roomPost = (path, body) => fetch("api/room/" + path, { method: "POST", headers: JSON_H, body: JSON.stringify(body) });

async function joinRoom() {
  const r = await roomPost("join", { name: store.get("pasalo.name") || defaultName });
  if (!r.ok) throw new Error("no pude entrar a la sala");
  me = await r.json();
  $("#meBtn").hidden = false;
  $("#meBtn").textContent = me.name;
}

async function pollLoop() {
  if (room.polling) return;
  room.polling = true;
  while (mode === "pc") {
    try {
      const r = await fetch(`api/room/poll?id=${encodeURIComponent(me.id)}&after=${room.after}`, { cache: "no-store" });
      if (r.status === 404) { await joinRoom(); continue; } // el computador nos sacó de la sala (estuvimos callados): se vuelve a entrar
      if (!r.ok) throw new Error("http " + r.status);
      const j = await r.json();
      room.after = j.next;
      for (const m of j.msgs) handleRoomMsg(m).catch(() => {});
    } catch { await sleep(1500); }
  }
}

async function refreshPeers() {
  if (mode !== "pc" || !me) return;
  try {
    const r = await fetch("api/room/peers?id=" + encodeURIComponent(me.id), { cache: "no-store" });
    if (!r.ok) return;
    room.peers = (await r.json()).peers;
  } catch { return; }
  const box = $("#peers");
  const sig = JSON.stringify(room.peers);
  if (box.dataset.sig !== sig) {
    box.dataset.sig = sig;
    box.innerHTML = room.peers.map((p) => `<button class="peer" data-id="${esc(p.id)}"><span>${esc(p.name)}<small>Toca para enviarle archivos</small></span><span class="go">Enviar ›</span></button>`).join("");
  }
  $("#noPeers").hidden = room.peers.length > 0;
}

function waitAnswer(peerId, ms) {
  return new Promise((resolve, reject) => {
    const t = setTimeout(() => { room.pending.delete(peerId); reject(new Error("sin respuesta")); }, ms);
    room.pending.set(peerId, { resolve: (v) => { clearTimeout(t); room.pending.delete(peerId); resolve(v); }, reject: (e) => { clearTimeout(t); room.pending.delete(peerId); reject(e); } });
  });
}

async function handleRoomMsg(m) {
  const d = m.data || {};
  switch (m.kind) {
    case "p2p-offer": { // otro teléfono quiere conectarse directo: se contesta solo (los archivos igual piden permiso)
      let link;
      const fin = () => { setTimeout(() => { try { link.close(); } catch { /* ya cerrado */ } }, 4000); };
      link = newLink({ fromName: m.fromName, onDone: fin });
      room.links.set(m.from, link);
      setTimeout(() => { if (link.state !== "open") { link.close(); room.links.delete(m.from); } }, 30000);
      try {
        const answer = await link.acceptOffer(d.signal);
        await roomPost("send", { from: me.id, to: m.from, kind: "p2p-answer", data: { signal: answer } });
      } catch {
        await roomPost("send", { from: me.id, to: m.from, kind: "p2p-reject", data: {} }).catch(() => {});
        link.close();
      }
      break;
    }
    case "p2p-answer": { const p = room.pending.get(m.from); p && p.resolve(d.signal); break; }
    case "p2p-reject": { const p = room.pending.get(m.from); p && p.reject(new Error("no pudo")); break; }
    case "relay-ready": await receiveRelay(m, d); break;
    case "relay-end":
      showX(d.accepted ? "¡Listo!" : "Lo rechazó", d.accepted ? `${m.fromName} ya recibió los archivos.` : `${m.fromName} no quiso recibir los archivos.`, d.accepted ? 100 : null, { cls: d.accepted ? "ok" : "bad" });
      hideXLater();
      break;
  }
}

async function sendDirect(peer, files) {
  const link = newLink({});
  try {
    showX("Conectando con " + peer.name + "…", "Directo, sin pasar por el computador.", null);
    const signal = await link.createOffer();
    const answered = waitAnswer(peer.id, 12000);
    const r = await roomPost("send", { from: me.id, to: peer.id, kind: "p2p-offer", data: { signal } });
    if (r.status === 404) throw new Fatal(peer.name + " ya no está conectado.");
    await link.acceptAnswer(await answered);
    await new Promise((res, rej) => {
      if (link.state === "open") return res();
      const t = setTimeout(() => rej(new Error("no abrió")), 10000);
      const iv = setInterval(() => { if (link.state === "open") { clearTimeout(t); clearInterval(iv); res(); } else if (link.state === "failed" || link.state === "closed") { clearTimeout(t); clearInterval(iv); rej(new Error("no abrió")); } }, 100);
    });
    showX("Esperando que " + peer.name + " acepte…", "", null, { cancel: () => link.cancel() });
    keepAwake(true);
    try {
      const res = await link.sendFiles(files);
      showX("¡Listo!", `Enviaste ${res.files === 1 ? "1 archivo" : res.files + " archivos"} a ${peer.name} (${fmt(res.bytes)}).`, 100, { cls: "ok" });
      hideXLater();
    } catch (e) {
      if (e.message === "rechazado") throw new Fatal(peer.name + " rechazó el envío.");
      if (e.message === "cancelado" || /canceló/.test(e.message)) throw new Fatal("Envío cancelado.");
      throw e;
    }
  } finally {
    keepAwake(false);
    try { link.close(); } catch { /* ya cerrado */ }
  }
}

/* ---- de paso por el computador (buzón) ---- */
async function sendViaComputer(peer, files) {
  const ctx = { session: null, canceled: false, xhr: null };
  const total = files.reduce((a, f) => a + f.size, 0);
  const cancel = () => { ctx.canceled = true; if (ctx.xhr) ctx.xhr.abort(); if (ctx.session) fetch("api/cancel/" + ctx.session, { method: "POST" }).catch(() => {}); };
  showX("Preparando el envío por el computador…", "", null, { cancel });
  keepAwake(true);
  try {
    const r = await roomPost("relay/offer", { id: me.id, to: peer.id, files: files.map((f) => ({ name: f.name, size: f.size, mtime: Math.floor((f.lastModified || 0) / 1000) })) });
    const j = await r.json().catch(() => ({}));
    if (r.status === 409) throw new Fatal("El computador no está en modo Recibir. Pulsa «Recibir» allá.");
    if (r.status === 404) throw new Fatal(peer.name + " ya no está conectado.");
    if (r.status === 507) throw new Fatal("No alcanza el espacio en el computador: hacen falta " + fmt(j.need || total) + " y tiene " + fmt(j.free || 0) + " libres.");
    if (!r.ok || !j.session) throw new Fatal(j.error || "El computador no pudo recibir. Intenta de nuevo.");
    ctx.session = j.session;
    let done = 0;
    for (let i = 0; i < files.length; i++) {
      await uploadFile(ctx, i, files[i], (sent) => {
        const pct = Math.floor(((done + sent) / Math.max(total, 1)) * 100);
        showX(`Enviando por el computador ${files.length > 1 ? `(${i + 1} de ${files.length})` : ""}`, `${fmt(done + sent)} de ${fmt(total)} · ${pct}%`, pct, { cancel });
      }, () => showX("Se cortó la conexión. Reconectando…", "", null, { cancel, cls: "bad" }));
      done += files[i].size;
    }
    const fin = await fetch("api/finish/" + ctx.session, { method: "POST" });
    if (fin.status === 409) throw new Fatal(peer.name + " se desconectó antes de recibir.");
    if (!fin.ok) throw new Fatal("El computador no pudo terminar de guardar los archivos.");
    showX("Listo en el computador", `Esperando que ${peer.name} los acepte y los baje…`, 100, { cls: "ok" });
  } catch (e) {
    if (ctx.canceled) throw new Fatal("Envío cancelado.");
    if (ctx.session) fetch("api/cancel/" + ctx.session, { method: "POST" }).catch(() => {});
    throw e;
  } finally { keepAwake(false); }
}

async function receiveRelay(m, d) {
  const total = d.total || 0;
  const ok = await askIncoming({
    title: `${m.fromName} quiere enviarte ${d.files.length === 1 ? "un archivo" : d.files.length + " archivos"}`,
    sub: fmt(total) + " · llegan por el computador · " + d.files.slice(0, 3).map((f) => f.name).join(", ") + (d.files.length > 3 ? "…" : ""),
  });
  if (!ok) { roomPost("relay/end", { id: me.id, sid: d.sid, accepted: false }); return; }
  $("#pullBox").hidden = false;
  const idq = "?id=" + encodeURIComponent(me.id);
  $("#pullList").innerHTML =
    d.files.map((f, i) => `<li><span class="nm">${esc(f.name)}</span><span class="sz">${fmt(f.size)}</span><a class="st" href="relay/${d.sid}/${i}${idq}" download>Bajar</a></li>`).join("") +
    (d.files.length > 1 ? `<li><span class="nm"><b>Todos en un .zip</b></span><span class="sz">${fmt(total)}</span><a class="st" href="relay/${d.sid}/zip${idq}" download>Bajar</a></li>` : "");
  $("#pullDone").onclick = async () => {
    await roomPost("relay/end", { id: me.id, sid: d.sid, accepted: true });
    $("#pullBox").hidden = true;
    $("#pullList").innerHTML = "";
  };
}

/* ---- enviar a otro teléfono desde la lista de la sala ---- */
let sendTarget = null;
$("#peers").addEventListener("click", (e) => {
  const b = e.target.closest(".peer");
  if (!b) return;
  sendTarget = room.peers.find((p) => p.id === b.dataset.id);
  if (sendTarget) $("#p2pFile").click();
});
$("#p2pFile").addEventListener("change", async (e) => {
  const files = [...e.target.files];
  e.target.value = "";
  const peer = sendTarget;
  if (!files.length || !peer) return;
  try {
    if ($("#viaPc").checked) await sendViaComputer(peer, files);
    else {
      try { await sendDirect(peer, files); }
      catch (err) {
        if (err instanceof Fatal) throw err;
        showX("No se pudo conectar directo con " + peer.name, "Probando por el computador…", null);
        await sendViaComputer(peer, files);
      }
    }
  } catch (err) {
    showX("No se pudo enviar", err instanceof Fatal ? err.message : "Revisa la conexión e intenta de nuevo.", null, { cls: "bad" });
  }
});

/* ============================================================ conectar con un código (sin computador) */
const pair = { link: null, scanning: false, stream: null };

function setPair(view) {
  for (const id of ["pStart", "pShow", "pScan"]) $("#" + id).hidden = id !== view;
  $("#pErr").hidden = true;
}
function pairError(msg) { $("#pErr").textContent = msg; $("#pErr").hidden = !msg; }

function drawQR(text) {
  const q = qrcode(0, "L");
  q.addData(text, "Byte");
  q.make();
  $("#pQR").innerHTML = q.createSvgTag({ scalable: true, margin: 2 });
}

function openPair() {
  $("#ovPair").hidden = false;
  setPair("pStart");
  $("#pText").value = "";
  pair.mode = null;
}
async function closePair() {
  stopScan();
  $("#ovPair").hidden = true;
  if (pair.link && pair.link.state !== "open") { pair.link.close(); pair.link = null; }
}

function onPairState(state, link) {
  if (link !== pair.link) return;
  if (state === "open") {
    $("#ovPair").hidden = true;
    stopScan();
    $("#linkBox").hidden = false;
    $("#linkWho").textContent = link.peerName || "El otro teléfono";
  } else if (state === "failed" || state === "closed") {
    $("#linkBox").hidden = true;
    if (!$("#ovPair").hidden) pairError("No se pudo conectar. Revisa que los dos estén en la misma red Wi-Fi e intenta de nuevo.");
  }
}

async function makeCode() {
  try {
    pair.mode = "make";
    pair.link = newLink({ onstate: onPairState });
    pair.link.o.onhello = (n) => { $("#linkWho").textContent = n; };
    setPair("pShow");
    $("#pShowText").textContent = "Creando tu código…";
    $("#pQR").innerHTML = "";
    $("#pNext").hidden = true;
    const code = await pair.link.createOffer();
    pair.code = code;
    drawQR(code);
    $("#pShowText").textContent = "Muestra este código al otro teléfono (que pulse «escanearlo»).";
    $("#pNext").hidden = false;
  } catch (e) { pairError("No pude crear el código: " + e.message); }
}

async function useCode(text) {
  try {
    pairError("");
    if (pair.mode === "make") { // me llegó la respuesta del otro teléfono
      $("#pWait").hidden = false;
      await pair.link.acceptAnswer(text);
      stopScan();
      setPair("pShow");
      $("#pNext").hidden = true;
      $("#pWait").hidden = false;
      return;
    }
    // me llegó la oferta del otro teléfono: se contesta con otro código
    pair.mode = "join";
    stopScan();
    pair.link = newLink({ onstate: onPairState });
    pair.link.o.onhello = (n) => { $("#linkWho").textContent = n; };
    const answer = await pair.link.acceptOffer(text);
    setPair("pShow");
    $("#pShowText").textContent = "Ahora muestra este código al otro teléfono (él lo escanea con «Escanear su código»).";
    $("#pNext").hidden = true;
    $("#pWait").hidden = false;
    pair.code = answer;
    drawQR(answer);
  } catch (e) {
    pairError(e.message || "Ese código no sirve.");
    if (pair.mode === "join") { pair.link && pair.link.close(); pair.link = null; }
  }
}

/* ---- leer códigos con la cámara ---- */
function stopScan() {
  pair.scanning = false;
  if (pair.stream) { pair.stream.getTracks().forEach((t) => t.stop()); pair.stream = null; }
  const v = $("#pVideo");
  v.srcObject = null;
}

async function startScan() {
  if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
    pairError("Este navegador no deja usar la cámara aquí. Usa «Pegar el código» (copia el texto del otro teléfono y mándalo por WhatsApp).");
    $("#pPaste").open = true;
    return;
  }
  try {
    pair.stream = await navigator.mediaDevices.getUserMedia({ video: { facingMode: { ideal: "environment" } }, audio: false });
  } catch {
    pairError("No pude abrir la cámara. Dale permiso al navegador, o usa «Pegar el código».");
    $("#pPaste").open = true;
    return;
  }
  const prev = pair.mode;
  setPair("pScan");
  const v = $("#pVideo");
  v.srcObject = pair.stream;
  await v.play().catch(() => {});
  pair.scanning = true;
  const canvas = document.createElement("canvas");
  const g = canvas.getContext("2d", { willReadFrequently: true });
  const det = "BarcodeDetector" in window ? new BarcodeDetector({ formats: ["qr_code"] }) : null;
  while (pair.scanning) {
    await sleep(140);
    if (!v.videoWidth) continue;
    const w = Math.min(720, v.videoWidth), h = Math.round((v.videoHeight * w) / v.videoWidth);
    canvas.width = w; canvas.height = h;
    g.drawImage(v, 0, 0, w, h);
    let text = null;
    try {
      if (det) { const r = await det.detect(canvas); if (r.length) text = r[0].rawValue; }
      if (!text) { const im = g.getImageData(0, 0, w, h); const c = jsQR(im.data, w, h, { inversionAttempts: "dontInvert" }); if (c) text = c.data; }
    } catch { /* este cuadro no sirvió */ }
    if (text && /^PS[01]\./.test(text)) { pair.mode = prev; await useCode(text); return; }
  }
}

$("#pairBtn").onclick = openPair;
$("#pClose").onclick = closePair;
$("#pMake").onclick = makeCode;
$("#pJoin").onclick = () => { pair.mode = "join"; startScan(); };
$("#pScanAnswer").onclick = () => { pair.mode = "make"; startScan(); };
$("#pPasteGo").onclick = () => { const t = $("#pText").value.trim(); if (t) useCode(t); };
$("#pCopy").onclick = async () => { try { await navigator.clipboard.writeText(pair.code || ""); $("#pCopy").textContent = "Copiado ✓"; } catch { $("#pText").value = pair.code || ""; $("#pPaste").open = true; } };
$("#linkClose").onclick = () => { if (pair.link) pair.link.close(); pair.link = null; $("#linkBox").hidden = true; };
$("#linkFile").addEventListener("change", async (e) => {
  const files = [...e.target.files];
  e.target.value = "";
  const link = pair.link;
  if (!files.length || !link || link.state !== "open") return;
  try {
    showX("Esperando que " + (link.peerName || "el otro teléfono") + " acepte…", "", null, { cancel: () => link.cancel() });
    keepAwake(true);
    const res = await link.sendFiles(files);
    showX("¡Listo!", `Enviaste ${res.files === 1 ? "1 archivo" : res.files + " archivos"} (${fmt(res.bytes)}).`, 100, { cls: "ok" });
    hideXLater();
  } catch (err) {
    showX("No se pudo enviar", err.message === "rechazado" ? "El otro teléfono rechazó el envío." : err.message, null, { cls: "bad" });
  } finally { keepAwake(false); }
});

/* ============================================================ el nombre */
$("#meBtn").onclick = async () => {
  const n = prompt("¿Con qué nombre te ven los otros teléfonos?", (me && me.name) || defaultName);
  if (!n || !n.trim()) return;
  store.set("pasalo.name", n.trim().slice(0, 30));
  if (me) { await roomPost("leave", { id: me.id }).catch(() => {}); await joinRoom(); }
};

/* ============================================================ arranque */
$("#file").addEventListener("change", (e) => {
  pc.picked = [...e.target.files];
  e.target.value = "";
  $("#againBtn").hidden = true;
  $("#progress").hidden = true;
  drawPicked();
});
$("#sendBtn").onclick = sendToComputer;
$("#cancelBtn").onclick = () => { pc.canceled = true; if (pc.xhr) pc.xhr.abort(); if (pc.session) fetch("api/cancel/" + pc.session, { method: "POST" }).catch(() => {}); };
$("#againBtn").onclick = () => { $("#progress").hidden = true; $("#againBtn").hidden = true; $("#list").innerHTML = ""; $("#pickBtn").hidden = false; };

window.addEventListener("pagehide", () => { if (me && navigator.sendBeacon) navigator.sendBeacon("api/room/leave", new Blob([JSON.stringify({ id: me.id })], { type: "application/json" })); });

async function boot() {
  await refresh(); // decide el modo: con computador o solo
  if (!window.RTCPeerConnection) { $("#phoneHint").textContent = "Este navegador no permite la conexión directa entre teléfonos."; $("#pairBtn").hidden = true; }
  if (mode === "pc") {
    $("#sendCard").hidden = false;
    $("#phoneHint").textContent = "Pasa archivos a otro teléfono que tenga abierta esta misma página.";
    $("#peersBox").hidden = false;
    try { await joinRoom(); pollLoop(); refreshPeers(); setInterval(refreshPeers, 4000); } catch { $("#peersBox").hidden = true; }
    setInterval(() => { if (!pc.busy) refresh(); }, 3000);
  } else {
    $("#who").textContent = "Sin computador";
    $("#phoneHint").textContent = "Pasa archivos de teléfono a teléfono, directo por la red Wi-Fi, sin instalar nada y sin internet.";
    $("#ver").textContent = "";
    if ("serviceWorker" in navigator) navigator.serviceWorker.register("sw.js").catch(() => {});
  }
}
boot();
