"use strict";
/* Pásalo v2.1 — interfaz. Habla con el programa por /api (solo en este equipo). */

const TOKEN = document.querySelector('meta[name="pasalo-token"]').content;
const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const ic = (name, cls = "") => `<svg class="ic ${cls}" aria-hidden="true"><use href="icons.svg#i-${name}"/></svg>`;

let st = null; // último estado enviado por el programa
let view = "home";
let lastOpenSeq = 0;
let firstState = true;
const dismissed = new Set(); // envíos que la persona ya cerró
const sentTo = {}; // id de transferencia -> id de equipo
const prevTransferState = new Map(); // para avisos sonoros al terminar
let shownIncoming = "";
let fileQuery = "";
let dragDepth = 0;
let sendMode = "code";
let quitRequested = false;
let platformSynced = false;

const isMac = () => st?.os === "darwin";
const osLabel = (os) => os === "darwin" ? "Mac" : os === "windows" ? "Windows" : os === "linux" ? "Linux" : "";

/* ------------------------------------------------------------ utilidades */
const nf = new Intl.NumberFormat("es-CO", { maximumFractionDigits: 1 });
function fmtBytes(n) {
  if (!n || n < 0) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return (i === 0 ? Math.round(n) : nf.format(n)) + " " + u[i];
}
function fmtEta(s) {
  if (s < 60) return s + " s";
  if (s < 3600) return Math.ceil(s / 60) + " min";
  if (s < 86400) return Math.floor(s / 3600) + " h " + Math.round((s % 3600) / 60) + " min";
  const d = Math.floor(s / 86400);
  const h = Math.round((s % 86400) / 3600);
  return h > 0 ? `${d} d ${h} h` : `${d} d`;
}
function ago(ms) {
  const s = Math.max(0, Math.round((Date.now() - ms) / 1000));
  if (s < 45) return "hace un momento";
  if (s < 3600) return "hace " + Math.round(s / 60) + " min";
  if (s < 86400) return "hace " + Math.round(s / 3600) + " h";
  return new Date(ms).toLocaleDateString("es-CO");
}
const plural = (n, a, b) => n + " " + (n === 1 ? a : b);
const setText = (el, t) => { if (el && el.textContent !== t) el.textContent = t; };
const setHidden = (el, h) => { if (el && el.hidden !== h) el.hidden = h; };
const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const baseName = (p) => p.replace(/[\\/]+$/, "").split(/[\\/]/).pop() || p;
const same = (a, b) => a.toLowerCase().replace(/[\\/]+$/, "") === b.toLowerCase().replace(/[\\/]+$/, "");
const store = {
  get(k) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* sin almacenamiento */ } },
  del(k) { try { localStorage.removeItem(k); } catch { /* sin almacenamiento */ } },
};

const TYPES = {
  image: ["jpg", "jpeg", "png", "gif", "webp", "bmp", "svg", "heic", "tif", "tiff", "ico", "raw"],
  video: ["mp4", "mkv", "mov", "avi", "wmv", "webm", "flv", "m4v", "mpg", "mpeg"],
  audio: ["mp3", "wav", "flac", "ogg", "m4a", "aac", "wma", "opus"],
  sheet: ["xls", "xlsx", "csv", "ods"],
  zip: ["zip", "rar", "7z", "tar", "gz", "iso", "bz2", "xz"],
  code: ["js", "ts", "py", "ps1", "json", "html", "css", "sh", "bat", "cs", "java", "go", "xml", "yml", "yaml", "sql", "md", "cmd"],
  doc: ["pdf", "doc", "docx", "txt", "rtf", "odt", "ppt", "pptx", "odp"],
};
const TYPE_ICON = { image: "file-image", video: "file-video", audio: "file-audio", sheet: "file-spreadsheet", zip: "file-archive", code: "file-code", doc: "file-text" };
function fileKind(name, isDir) {
  if (isDir) return "folder";
  const ext = (name.split(".").pop() || "").toLowerCase();
  for (const k in TYPES) if (TYPES[k].includes(ext)) return k;
  return "other";
}

/* ------------------------------------------------------------ tema (claro / oscuro / sistema) */
const mqDark = window.matchMedia("(prefers-color-scheme: dark)");
function getThemePref() {
  const v = store.get("pasalo.theme");
  return (v === "light" || v === "dark") ? v : "auto";
}
function isDarkEffective() {
  const p = getThemePref();
  return p === "dark" || (p === "auto" && mqDark.matches);
}
function applyTheme(pref) {
  if (pref === "light" || pref === "dark") {
    document.documentElement.dataset.theme = pref;
    store.set("pasalo.theme", pref);
  } else {
    delete document.documentElement.dataset.theme;
    store.del("pasalo.theme");
  }
  syncThemeControls();
}
function syncThemeControls() {
  const pref = getThemePref();
  const dark = isDarkEffective();
  const iconEl = $("#themeIcon");
  if (iconEl) iconEl.innerHTML = `<use href="icons.svg#i-${dark ? "sun" : "moon"}"/>`;
  const btn = $("#btnTheme");
  if (btn) {
    const label = pref === "auto" ? "Tema: Sistema (clic para cambiar)" : pref === "dark" ? "Tema: Oscuro (clic para cambiar)" : "Tema: Claro (clic para cambiar)";
    btn.title = label;
    btn.setAttribute("aria-label", label);
  }
  $$("#themeSeg button").forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.themeVal === pref)));
}
mqDark.addEventListener("change", syncThemeControls);

/* ------------------------------------------------------------ sonido sutil (Web Audio API) */
let audioCtx = null;
function playChime(kind) {
  if (!st || st.muteSound) return;
  try {
    const AC = window.AudioContext || window.webkitAudioContext;
    if (!AC) return;
    if (!audioCtx) audioCtx = new AC();
    if (audioCtx.state === "suspended") audioCtx.resume().catch(() => {});
    const now = audioCtx.currentTime;
    const notes = kind === "incoming" ? [587.33, 783.99] : [523.25, 659.25, 783.99];
    notes.forEach((freq, idx) => {
      const osc = audioCtx.createOscillator();
      const gain = audioCtx.createGain();
      osc.type = "sine";
      osc.frequency.setValueAtTime(freq, now + idx * 0.085);
      gain.gain.setValueAtTime(0.0001, now + idx * 0.085);
      gain.gain.exponentialRampToValueAtTime(0.06, now + idx * 0.085 + 0.02);
      gain.gain.exponentialRampToValueAtTime(0.0001, now + idx * 0.085 + 0.28);
      osc.connect(gain);
      gain.connect(audioCtx.destination);
      osc.start(now + idx * 0.085);
      osc.stop(now + idx * 0.085 + 0.3);
    });
  } catch { /* sin audio */ }
}

/* ------------------------------------------------------------ comunicación */
async function api(path, body) {
  const r = await fetch("/api/" + path, {
    method: body === undefined ? "GET" : "POST",
    headers: { "X-Pasalo-Token": TOKEN, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let j = {};
  try { j = await r.json(); } catch { /* sin cuerpo */ }
  if (!r.ok) throw new Error(j.error || "Algo salió mal. Intenta de nuevo.");
  return j;
}
async function act(path, body = {}) {
  try { return await api(path, body); } catch (e) { toast(e.message, "error"); return null; }
}

let offlineTimer = null;
function connect() {
  const es = new EventSource("/api/events?t=" + encodeURIComponent(TOKEN));
  es.onmessage = (e) => {
    clearTimeout(offlineTimer); offlineTimer = null;
    setHidden($("#offline"), true);
    st = JSON.parse(e.data);
    checkCompletionChimes();
    render();
  };
  es.onerror = () => {
    if (quitRequested) {
      setText($("#offline"), "Pásalo se cerró correctamente. Ya puedes cerrar esta ventana.");
      setHidden($("#offline"), false);
      return;
    }
    if (!offlineTimer) offlineTimer = setTimeout(() => setHidden($("#offline"), false), 4000);
  };
}

function checkCompletionChimes() {
  if (!st) return;
  for (const t of st.transfers) {
    const prev = prevTransferState.get(t.id);
    if (!firstState && prev && prev !== "done" && t.status === "done") {
      playChime("done");
    }
    prevTransferState.set(t.id, t.status);
  }
}

/* ------------------------------------------------------------ avisos */
function toast(msg, kind = "info", ms = 4200) {
  const t = document.createElement("div");
  t.className = "toast " + kind;
  t.innerHTML = ic(kind === "ok" ? "circle-check" : kind === "error" ? "triangle-alert" : "info");
  const s = document.createElement("span");
  s.textContent = msg;
  t.append(s);
  $("#toasts").append(t);
  setTimeout(() => { t.classList.add("out"); setTimeout(() => t.remove(), 220); }, ms);
  while ($("#toasts").children.length > 3) $("#toasts").firstChild.remove();
}

/* ------------------------------------------------------------ listas sin parpadeo */
function reconcile(container, items, keyFn, make, update) {
  const map = container._m || (container._m = new Map());
  const seen = new Set();
  let prev = null;
  for (const it of items) {
    const k = keyFn(it);
    seen.add(k);
    let el = map.get(k);
    if (!el) { el = make(it); map.set(k, el); }
    update(el, it);
    const want = prev ? prev.nextSibling : container.firstChild;
    if (el !== want) container.insertBefore(el, want);
    prev = el;
  }
  for (const [k, el] of map) if (!seen.has(k)) { el.remove(); map.delete(k); }
}

/* ------------------------------------------------------------ sparkline SVG */
function renderSparkline(svg, samples, tone = "blue") {
  if (!svg) return;
  if (!samples || samples.length < 2) {
    svg.innerHTML = "";
    return;
  }
  const vb = (svg.getAttribute("viewBox") || "0 0 240 42").split(" ").map(Number);
  const W = vb[2] || 240, H = vb[3] || 42;
  const max = Math.max(...samples, 1);
  const padY = 4;
  const step = W / Math.max(samples.length - 1, 1);
  const pts = samples.map((v, i) => {
    const x = +(i * step).toFixed(1);
    const y = +(H - padY - (v / max) * (H - padY * 2)).toFixed(1);
    return [x, y];
  });
  const line = pts.map(([x, y], i) => (i === 0 ? `M${x},${y}` : `L${x},${y}`)).join(" ");
  const area = `${line} L${W},${H} L0,${H} Z`;
  const stroke = tone === "coral" ? "var(--coral)" : "var(--blue)";
  const last = pts[pts.length - 1];
  svg.innerHTML =
    `<path d="${area}" fill="${stroke}" opacity="0.14"/>` +
    `<path d="${line}" fill="none" stroke="${stroke}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>` +
    `<circle cx="${last[0]}" cy="${last[1]}" r="3" fill="${stroke}"/>`;
}

/* ------------------------------------------------------------ navegación fluida */
const prefersReducedMotion = () => window.matchMedia("(prefers-reduced-motion: reduce)").matches;
function go(v, opts = {}) {
  if (v === view) return;
  if (view === "send") act("scan", { on: false });
  if (view === "receive") act("receive", { on: false });
  view = v;
  if (v === "send") act("scan", { on: true });
  if (v === "receive") act("receive", { on: true });
  const apply = () => {
    showView(true);
    render();
  };
  if (!opts.instant && typeof document.startViewTransition === "function" && !prefersReducedMotion()) {
    document.startViewTransition(apply);
  } else {
    apply();
  }
}
function showView(moveFocus = false) {
  for (const v of ["home", "send", "receive", "mobile"]) {
    const el = $("#view-" + v);
    const on = v === view;
    if (el.hidden === on) {
      el.hidden = !on;
      if (on && typeof document.startViewTransition !== "function") {
        el.style.animation = "none"; void el.offsetWidth; el.style.animation = "";
      }
    }
  }
  $$(".seg-nav .seg-btn").forEach((b) => {
    if (b.dataset.nav === view) b.setAttribute("aria-current", "page");
    else b.removeAttribute("aria-current");
  });
  window.scrollTo(0, 0);
  if (moveFocus) {
    const h = $(`#view-${view} h1`);
    if (h) h.focus({ preventScroll: true });
  }
}

function renderNotesInto(headEl, cardEl, listEl, notes) {
  const arr = notes || [];
  setHidden(headEl, arr.length === 0);
  setHidden(cardEl, arr.length === 0);
  if (!arr.length) { listEl.dataset.sig = ""; listEl.innerHTML = ""; return; }
  const sig = arr.map((n) => n.id).join(",");
  if (listEl.dataset.sig === sig) return;
  listEl.dataset.sig = sig;
  listEl.innerHTML = arr.map((n) => `
    <li class="note-item" data-note-id="${esc(n.id)}">
      <div class="grow">
        <pre>${esc(n.text)}</pre>
        <div class="meta">${esc(n.from)} · ${ago(n.created)}</div>
      </div>
      <div class="acts">
        <button type="button" class="btn btn-ghost btn-sm act-copy-note">${ic("copy")}Copiar</button>
        <button type="button" class="x-btn act-rm-note" aria-label="Quitar nota" title="Quitar">${ic("x")}</button>
      </div>
    </li>`).join("");
}

function syncPlatformCopy() {
  if (platformSynced || !st?.os) return;
  platformSynced = true;
  if (!isMac()) return;
  setText($("#homeKbdPill"), "⌘O · ⌘V");
  setText($("#sendSubKbd"), "⌘V");
  const sdh = $("#sendDropHint");
  if (sdh) sdh.innerHTML = "Puedes soltar archivos aquí, pegarlos con <b>⌘V</b> desde Finder o elegir una carpeta de varios TB.";
  const doh = $("#dropOverlayHint");
  if (doh) doh.innerHTML = "Se agregarán automáticamente a la lista de envío.<br>Para carpetas o archivos de más de 100 MB usa <b>⌘C</b> y <b>⌘V</b>.";
  const pf = $("#pasteFiles");
  if (pf) pf.title = "Pegar archivos copiados en Finder (⌘V)";
  const ap = $("#addPaste");
  if (ap) ap.title = "Pegar desde el portapapeles (⌘V)";
}

/* ------------------------------------------------------------ pintar */
function render() {
  if (!st) return;
  syncPlatformCopy();
  if (firstState) {
    firstState = false;
    lastOpenSeq = st.openSeq;
    if (st.openSeq > 0 && st.openMode === "send") { view = "home"; go("send", { instant: true }); }
    else showView(false);
  } else if (st.openSeq > lastOpenSeq) {
    lastOpenSeq = st.openSeq;
    if (st.openMode === "send") {
      for (const t of st.transfers) {
        if (t.dir === "send" && !isBusyStatus(t.status) && t.status !== "paused") dismissed.add(t.id);
      }
      go("send");
    }
  }
  renderTop();
  if (view === "home") renderHome();
  if (view === "send") renderSend();
  if (view === "receive") renderReceive();
  if (view === "mobile") renderMobile();
  renderIncoming();
  renderSettings();
}

function renderTop() {
  setText($("#meName"), st.device.name);
  const ip = st.device.ips[0] || "";
  setText($("#meIp"), ip);
  setHidden($("#meIp"), !ip);

  // Badges de navegación
  const selLen = st.selection.length;
  setHidden($("#navSendCount"), selLen === 0);
  if (selLen > 0) setText($("#navSendCount"), String(selLen));
  setHidden($("#navRecvDot"), !st.receiving);
  setHidden($("#navMobileDot"), !(st.webShare && st.webShare.active));

  // Estado de conexión en barra superior (Código P2P sin cuentas o Tailscale opcional)
  const r = st.remote || { state: "off" };
  const c = st.code || {};
  const pill = $("#netPill");
  if (c.ready && c.code) {
    pill.className = "net-pill is-ok";
    setText($("#netPillText"), "Código: " + c.code);
  } else if (r.state === "connected") {
    pill.className = "net-pill is-ok";
    setText($("#netPillText"), "Mis equipos");
  } else if (r.state === "needs_login") {
    pill.className = "net-pill is-warn";
    setText($("#netPillText"), "Iniciar sesión");
  } else if (r.state === "starting") {
    pill.className = "net-pill is-busy";
    setText($("#netPillText"), "Conectando…");
  } else {
    pill.className = "net-pill is-ok";
    setText($("#netPillText"), "P2P sin cuentas");
  }
}

/* ---- transferencias (filas compartidas) ---- */
function makeTransferRow() {
  const li = document.createElement("li");
  li.className = "row tr";
  li.innerHTML = `
    <span class="fi">${ic("arrow-up-right")}</span>
    <div class="grow"><div class="name"></div><div class="meta"></div></div>
    <span class="pill"></span>
    <button type="button" class="btn btn-primary btn-sm act-resume" hidden>${ic("play")}Reanudar</button>
    <button type="button" class="btn btn-ghost btn-sm act-open" hidden>${ic("folder-open")}Abrir carpeta</button>
    <button type="button" class="x-btn act-rm" aria-label="Quitar de la lista" title="Quitar de la lista" hidden>${ic("x")}</button>
    <div class="prog"><div class="progress"><div class="bar"></div></div><div class="line"><span class="l"></span><span class="r"></span></div></div>`;
  return li;
}
const isBusyStatus = (s) => s === "preparing" || s === "waiting" || s === "active" || s === "reconnecting";
async function copyText(text, label = "Copiado al portapapeles.") {
  try {
    await navigator.clipboard.writeText(text);
    toast(label, "ok");
  } catch {
    const ta = document.createElement("textarea");
    ta.value = text; ta.style.position = "fixed"; ta.style.opacity = "0";
    document.body.append(ta); ta.select();
    try { document.execCommand("copy"); toast(label, "ok"); } catch { toast("No pude copiar automáticamente.", "info"); }
    ta.remove();
  }
}

function renderRemoteBar(el, mode) {
  const r = st.remote || { state: "off" };
  const sig = JSON.stringify([r.state, r.ip || "", r.account || "", r.error || "", r.peersCount || 0, r.onlinePeers || 0, mode]);
  if (el.dataset.sig === sig) return;
  el.dataset.sig = sig;
  const noPeers = r.state === "connected" && mode === "send" && !r.peersCount;
  el.className = "remote-bar" + (noPeers ? " is-warn" : r.state === "connected" ? " is-ok" : r.state === "needs_login" ? " is-warn" : "");
  if (r.state === "off") {
    if (mode === "recv") {
      el.innerHTML = `<div class="grow"><b>Misma cuenta (Mis equipos · opcional)</b><span>Vincula tus propios computadores para recibir sin código y a máxima velocidad.</span></div>
        <button type="button" class="btn btn-ghost btn-sm" data-rem="enable">${ic("laptop")}Activar</button>`;
    } else {
      el.innerHTML = `<div class="grow"><b>Misma cuenta (Mis equipos · velocidad máxima)</b><span>Vincula tus propios PCs una sola vez para que aparezcan solos sin pedir código.</span></div>
        <button type="button" class="btn btn-primary btn-sm" data-rem="enable">${ic("laptop")}Activar Mis equipos</button>`;
    }
  } else if (r.state === "starting") {
    el.innerHTML = `${ic("loader-circle", "spin")}<div class="grow"><b>Conectando Mis equipos…</b><span>Preparando túnel directo cifrado.</span></div>
      <button type="button" class="btn btn-quiet btn-sm" data-rem="disable">Cancelar</button>`;
  } else if (r.state === "needs_login") {
    el.innerHTML = `<div class="grow"><b>Inicia sesión una vez (Mis equipos)</b><span>Usa la <b>misma cuenta gratuita</b> en tus propios computadores.</span></div>
      <button type="button" class="btn btn-primary btn-sm" data-rem="open-auth">${ic("external-link")}Iniciar sesión</button>`;
  } else if (r.state === "connected") {
    let info;
    if (mode === "recv") {
      info = `IP Mis equipos: <span class="mono">${esc(r.ip || "")}</span>${r.account ? " · " + esc(r.account) : ""}`;
    } else if (!r.peersCount) {
      info = `Aún no hay otro equipo vinculado a ${r.account ? "<b>" + esc(r.account) + "</b>" : "tu cuenta"}. En el otro PC activa «Mis equipos» con la misma cuenta.`;
    } else {
      info = `Cuenta ${r.account ? "<b>" + esc(r.account) + "</b> · " : ""}${plural(r.peersCount, "equipo vinculado", "equipos vinculados")} (${r.onlinePeers || 0} en línea).`;
    }
    el.innerHTML = `<div class="grow"><b>${noPeers ? "Falta vincular tu otro equipo" : "Mis equipos conectado"}</b><span>${info}</span></div>` +
      (mode === "recv" && r.ip ? `<button type="button" class="btn btn-ghost btn-sm" data-copy="${esc(r.ip)}">${ic("copy")}Copiar IP</button>` : `<button type="button" class="btn btn-quiet btn-sm" data-open-settings>Ajustes</button>`);
  } else {
    el.innerHTML = `<div class="grow"><b>No se pudo conectar Mis equipos</b><span>${esc(r.error || "Intenta de nuevo.")}</span></div>
      <button type="button" class="btn btn-primary btn-sm" data-rem="enable">Reintentar</button>`;
  }
}

function updateTransferRow(li, t) {
  const send = t.dir === "send";
  const busy = isBusyStatus(t.status);
  const paused = t.status === "paused";
  li.classList.toggle("busy", busy);
  li.classList.toggle("paused", paused);
  li.classList.toggle("is-recv", !send);
  li.dataset.id = t.id;
  const fi = $(".fi", li);
  fi.className = "fi " + (send ? "up" : "down");
  if (fi.dataset.dir !== t.dir) { fi.dataset.dir = t.dir; fi.innerHTML = ic(send ? "arrow-up-right" : "arrow-down-to-line"); }
  const peer = t.peer || "otro equipo";
  const titles = {
    send: {
      preparing: "Preparando envío a " + peer,
      waiting: "Esperando a " + peer,
      active: "Enviando a " + peer,
      reconnecting: "Reconectando con " + peer,
      paused: "Envío a " + peer + " en pausa",
      done: "Enviado a " + peer,
      error: "No se pudo enviar a " + peer,
      rejected: peer + " rechazó el envío",
      canceled: "Envío a " + peer + " cancelado",
    },
    recv: {
      active: "Recibiendo de " + peer,
      done: "Recibido de " + peer,
      error: "No se pudo recibir de " + peer,
      canceled: "Recepción de " + peer + " cancelada",
    },
  };
  setText($(".name", li), (titles[send ? "send" : "recv"][t.status]) || peer);

  let meta;
  if (t.status === "active" && t.current) meta = t.current;
  else if (t.status === "reconnecting") meta = t.err || "Progreso guardado; reconectando…";
  else if (t.status === "paused") meta = t.err || "En pausa · puedes reanudar donde quedó";
  else if (t.status === "waiting") meta = "Esperando que acepten en el otro equipo";
  else if ((t.status === "error" || t.status === "canceled" || t.status === "rejected") && t.err) meta = t.err;
  else meta = [t.files ? plural(t.files, "archivo", "archivos") : "", t.total ? fmtBytes(t.total) : "", ago(t.ended || t.started)].filter(Boolean).join(" · ");
  setText($(".meta", li), meta);

  const pill = $(".pill", li);
  const pct = t.total ? Math.min(100, Math.floor((t.done / t.total) * 100)) : 0;
  const P = {
    preparing: ["busy", "Preparando"],
    waiting: ["busy", "Esperando"],
    active: ["busy", pct + "%"],
    reconnecting: ["warn", "Reconectando"],
    paused: ["warn", `Pausa · ${pct}%`],
    done: ["ok", "Listo"],
    error: ["bad", "Falló"],
    rejected: ["bad", "Rechazado"],
    canceled: ["warn", "Cancelado"],
  }[t.status] || ["busy", t.status];
  pill.className = "pill " + P[0];
  setText(pill, P[1]);

  setHidden($(".act-resume", li), !(send && t.canResume));
  setHidden($(".act-open", li), !(t.dir === "recv" && t.status === "done" && t.canReveal));
  setHidden($(".act-rm", li), busy);
  if (busy || paused) {
    const indet = (t.status !== "active" && t.status !== "reconnecting" && !paused) || !t.total;
    $(".progress", li).classList.toggle("indet", indet);
    $(".bar", li).style.transform = indet ? "" : `scaleX(${t.done / t.total})`;
    setText($(".l", li), (t.status === "active" || t.status === "reconnecting" || paused) ? `${fmtBytes(t.done)} de ${fmtBytes(t.total)}` : "");
    setText($(".r", li), t.status === "active" && t.speed > 0 ? `${fmtBytes(t.speed)}/s · faltan ${fmtEta(t.eta)}` : paused ? "Progreso guardado" : "");
  }
}
function bindTransferList(list) {
  list.addEventListener("click", async (e) => {
    const li = e.target.closest(".tr");
    if (!li) return;
    const id = li.dataset.id;
    if (e.target.closest(".act-resume")) {
      dismissed.delete(id);
      const r = await act("transfer/resume", { id });
      if (r) go("send");
    } else if (e.target.closest(".act-open")) {
      act("reveal", { id });
    } else if (e.target.closest(".act-rm")) {
      act("transfer/remove", { id });
    }
  });
}

/* ---- inicio ---- */
function renderHome() {
  setText($("#homeDevName"), st.device.name);
  setText($("#homeLocalIp"), st.device.ips[0] || "Sin Wi-Fi");

  const r = st.remote || { state: "off" };
  const rb = $("#homeRemoteBtn");
  setHidden(rb, false);
  rb.className = "ns-item ns-btn" + (r.state === "connected" ? " is-ok" : r.state === "needs_login" ? " is-warn" : "");
  setText($("#homeRemoteVal"),
    r.state === "connected" ? (r.ip || "Conectado") :
    r.state === "needs_login" ? "Iniciar sesión" :
    r.state === "starting" ? "Conectando…" : "Activar"
  );
  setText($("#homeRecvBadge"), st.receiving && st.code?.code ? "Código: " + st.code.code : "Genera tu código");

  renderNotesInto($("#homeNotesHead"), $("#homeNotesCard"), $("#homeNotesList"), st.notes);

  const list = $("#recentList");
  const items = st.transfers;
  setHidden($("#recentHead"), items.length === 0);
  setHidden(list, items.length === 0);
  reconcile(list, items, (t) => t.id, makeTransferRow, updateTransferRow);
  const ig = st.integration;
  const wantUpdate = !!(ig.supported && ig.installed && ig.needsUpdate);
  const wantInstall = !!(ig.supported && !ig.installed && store.get("pasalo.hideInstall") !== "1");
  setHidden($("#installBanner"), !(wantUpdate || wantInstall));
  if (wantUpdate) {
    setText($("#installBannerTitle"), `Actualiza Pásalo instalado a v${st.version}`);
    setText($("#installBannerDesc"), `La versión instalada en el menú Inicio sigue en ${ig.installedVersion ? "v" + ig.installedVersion : "una versión anterior"}. Pulsa Actualizar para reemplazarla sin desinstalar.`);
    setText($("#installNow"), "Actualizar");
    setHidden($("#installLater"), true);
  } else if (wantInstall) {
    setText($("#installBannerTitle"), "Instala Pásalo en este equipo");
    $("#installBannerDesc").innerHTML = "Así podrás enviar con clic derecho en cualquier archivo (<i>Enviar con Pásalo</i> o <i>Enviar a → Pásalo</i>), anclarlo a la barra de tareas y desinstalarlo desde Windows.";
    setText($("#installNow"), "Instalar");
    setHidden($("#installLater"), false);
  }
  $("#clearRecent").disabled = !items.some((t) => !isBusyStatus(t.status));
}

/* ---- enviar ---- */
function makeFileRow() {
  const li = document.createElement("li");
  li.className = "row";
  li.innerHTML = `<span class="fi"></span><div class="grow"><div class="name"></div><div class="meta"></div></div>
    <button type="button" class="x-btn" aria-label="Quitar" title="Quitar">${ic("x")}</button>`;
  return li;
}
function updateFileRow(li, it) {
  li.dataset.id = it.id;
  const kind = fileKind(it.name, it.isDir);
  const fi = $(".fi", li);
  const cls = "fi t-" + kind;
  if (fi.className !== cls) {
    fi.className = cls;
    fi.innerHTML = ic(kind === "folder" ? "folder" : TYPE_ICON[kind] || "file");
  }
  setText($(".name", li), it.name);
  setText($(".meta", li), it.isDir
    ? (it.ready ? `Carpeta · ${plural(it.count, "archivo", "archivos")} · ${fmtBytes(it.size)}` : "Carpeta · calculando…")
    : fmtBytes(it.size));
}
function makeDevice(d) {
  const b = document.createElement("button");
  b.type = "button";
  b.className = "device";
  b.innerHTML = `<span class="fi">${ic("laptop")}</span><div class="grow" style="flex:1;min-width:0"><div class="name" style="font-weight:700"></div><div class="meta mono faint"></div></div>
    <span class="go">Enviar ${ic("arrow-right")}</span>`;
  b.addEventListener("click", () => sendTo(b.dataset.id));
  return b;
}
function updateDevice(b, d) {
  b.dataset.id = d.id;
  const nameEl = $(".name", b);
  const label = d.name;
  const wantCode = !!d.p2pCode;
  const wantRemote = !!d.remote && !wantCode;
  const wantManual = !!d.manual && !wantRemote && !wantCode;
  const tagText = wantCode ? "Por código P2P" : wantRemote ? (d.routeWarn ? "Internet · Relé" : "Por Internet") : wantManual ? "por IP" : "";
  const tagCls = wantRemote && d.routeWarn ? "tag-warn" : (wantCode || wantRemote) ? "tag-remote" : "tag-manual";
  const curEl = $(".tag-remote, .tag-manual, .tag-warn", nameEl);
  const curTag = curEl?.textContent || "";
  const curCls = curEl?.className || "";
  if (nameEl.firstChild?.nodeValue !== label || curTag !== tagText || (tagText && curCls !== tagCls)) {
    nameEl.textContent = label;
    if (tagText) {
      const t = document.createElement("span");
      t.className = tagCls;
      t.textContent = tagText;
      nameEl.append(t);
    }
  }
  const baseMeta = wantCode ? "Código: " + d.p2pCode : d.addr;
  const peerOS = osLabel(d.os);
  setText($(".meta", b), [baseMeta, d.route || "", peerOS].filter(Boolean).join(" · "));
}
async function sendTo(deviceId) {
  if (!st.selection.length) {
    const c = $("#filesCard");
    c.classList.remove("shake"); void c.offsetWidth; c.classList.add("shake");
    toast("Primero elige qué quieres enviar.", "info");
    return;
  }
  const r = await act("send", { deviceId });
  if (r) sentTo[r.id] = deviceId;
}
function currentSend() {
  return st.transfers.find((t) => t.dir === "send" && !dismissed.has(t.id));
}
function syncSpeedButtons() {
  const cur = String(st?.maxSpeedMBps || 0);
  $$("#tpSpeedSeg button, #speedSeg button").forEach((b) => {
    b.setAttribute("aria-pressed", String(b.dataset.speed === cur));
  });
}
function renderSend() {
  const sel = st.selection;
  setHidden($("#sendEmpty"), sel.length > 0);
  setHidden($("#sendFilled"), sel.length === 0);

  const showFilter = sel.length > 5;
  setHidden($("#fileFilterWrap"), !showFilter);
  if (!showFilter && fileQuery) {
    fileQuery = "";
    $("#fileFilter").value = "";
  }
  const q = fileQuery.trim().toLowerCase();
  const visible = q ? sel.filter((i) => i.name.toLowerCase().includes(q)) : sel;
  setText($("#fileFilterCount"), q ? `${visible.length} / ${sel.length}` : "");
  reconcile($("#sendItems"), visible, (i) => i.id, makeFileRow, updateFileRow);

  const total = sel.reduce((a, b) => a + b.size, 0);
  const busyCalc = sel.some((i) => !i.ready);
  setHidden($("#clearFiles"), sel.length === 0);
  setText($("#sendSum"), `${plural(sel.length, "elemento", "elementos")} · ${fmtBytes(total)}${busyCalc ? "…" : ""}`);

  const tt = $("#sendTextTargets");
  if (tt) {
    const sig = st.devices.map((d) => `${d.id}:${d.name}`).join("|");
    if (tt.dataset.sig !== sig) {
      tt.dataset.sig = sig;
      if (st.devices.length) {
        tt.innerHTML = st.devices.map((d) =>
          `<button type="button" class="btn btn-primary btn-sm act-send-text" data-dev="${esc(d.id)}">${ic("send")}Enviar a ${esc(d.name)}</button>`
        ).join("");
      } else {
        tt.innerHTML = `<span class="hint" style="margin:0">Conecta un equipo por código P2P o en el mismo Wi-Fi para enviarle texto.</span>`;
      }
    }
  }

  const t = currentSend();
  setHidden($("#devicesPanel"), !!t);
  setHidden($("#tpSend"), !t);
  setHidden($("#scanLine"), !!t);
  setHidden($("#btnRescan"), !!t);
  if (t) return renderSendPanel(t);

  const r = st.remote || { state: "off" };
  $$("#sendModeSeg .mode-tab").forEach((b) => b.setAttribute("aria-selected", String(b.dataset.sendMode === sendMode)));
  setHidden($("#sendAccDot"), r.state !== "connected");
  setHidden($("#codeConnectBox"), sendMode !== "code");
  setHidden($("#sendRemoteBar"), sendMode !== "account");
  if (sendMode === "account") renderRemoteBar($("#sendRemoteBar"), "send");

  reconcile($("#deviceList"), st.devices, (d) => d.id, makeDevice, updateDevice);
  setHidden($("#noDevices"), st.devices.length > 0);

  if (st.devices.length === 0) {
    if (sendMode === "account") {
      if (r.state === "connected") {
        setText($("#noDevicesTitle"), r.peersCount ? "Esperando que el otro equipo abra «Recibir»" : "Vincula tu otro computador");
        $("#noDevicesDesc").innerHTML = r.peersCount
          ? "En tu otro PC abre Pásalo → <b>Recibir</b> con la misma cuenta y aparecerá aquí al instante."
          : "En el otro equipo abre Pásalo → <b>Recibir</b> y activa <b>Misma cuenta (Mis equipos)</b> con tu misma cuenta.";
      } else {
        setText($("#noDevicesTitle"), "Activa «Mis equipos» arriba");
        $("#noDevicesDesc").innerHTML = "Ideal para tus propios computadores: inicias sesión una sola vez y se encuentran solos sin escribir código.";
      }
    } else {
      setText($("#noDevicesTitle"), "Escribe el código del otro equipo arriba");
      $("#noDevicesDesc").innerHTML = "No necesita tu cuenta ni iniciar sesión. Si ambos están en el mismo Wi-Fi, también aparecerá solo aquí.";
    }
  }
  const line = $("#scanLine");
  if (!st.discoveryOk && r.state !== "connected") {
    line.innerHTML = "Listo para código P2P";
    line.removeAttribute("title");
  } else if (line.firstChild?.className !== "scan-dot") {
    line.innerHTML = '<span class="scan-dot"></span>Buscando…';
    line.removeAttribute("title");
  }
}
function renderSendPanel(t) {
  const p = $("#tpSend");
  p.dataset.state = t.status;
  p.dataset.id = t.id;
  const peer = t.peer || "el otro equipo";
  const pct = t.total ? Math.min(100, Math.floor((t.done / t.total) * 100)) : 0;
  const T = {
    preparing: ["Preparando…", "Revisando los archivos."],
    waiting: [`Esperando a ${peer}…`, "En el otro equipo debe pulsar Aceptar."],
    active: [`Enviando a ${peer}`, `Archivo ${Math.min(t.filesDone + 1, t.files)} de ${t.files}`],
    reconnecting: [`Reconectando con ${peer}…`, t.err || "El progreso quedó guardado. Reintentando automáticamente."],
    paused: [`Envío en pausa (${pct}%)`, t.err || "El progreso quedó guardado. Pulsa Reanudar cuando quieras."],
    done: [`¡Listo! Enviado a ${peer}`, `${plural(t.files, "archivo", "archivos")} · ${fmtBytes(t.total)}`],
    error: ["No se pudo enviar", t.err],
    rejected: [`${peer} rechazó el envío`, "Puedes intentarlo de nuevo cuando quieras."],
    canceled: ["Envío cancelado", t.err || ""],
  }[t.status] || ["", ""];
  setText($("#tpTitle"), T[0]);
  setText($("#tpSub"), T[1]);

  const rtEl = $("#tpRoute");
  const showRoute = !!t.route && (t.status === "waiting" || t.status === "active" || t.status === "reconnecting" || t.status === "paused" || t.status === "done");
  setHidden(rtEl, !showRoute);
  if (showRoute && rtEl) {
    rtEl.className = "route-pill" + (t.routeWarn ? " is-warn" : "");
    setText(rtEl, t.route);
    rtEl.title = t.routeWarn
      ? "La red bloqueó la ruta directa y el tráfico pasa por un servidor relé. Prueba usar Código P2P o cambiar de Wi-Fi/VPN."
      : "Ruta directa cifrada de extremo a extremo";
  }

  const showProg = t.status === "preparing" || t.status === "waiting" || t.status === "active" || t.status === "reconnecting" || t.status === "paused" || t.status === "done";
  const indet = t.status === "preparing" || t.status === "waiting" || ((t.status === "active" || t.status === "reconnecting") && !t.total);
  $("#tpProg").classList.toggle("indet", indet);
  if (showProg) {
    $("#tpBar").style.transform = indet ? "" : `scaleX(${t.status === "done" ? 1 : t.total ? t.done / t.total : 0})`;
  }
  setText($("#tpPct"), (t.status === "active" || t.status === "reconnecting" || t.status === "paused") ? pct + "%" : t.status === "done" ? "100%" : "");
  setText($("#tpSpeed"),
    t.status === "active" && t.speed > 0
      ? `${fmtBytes(t.speed)}/s · faltan ${fmtEta(t.eta)}`
      : (t.status === "active" || t.status === "reconnecting" || t.status === "paused")
        ? `${fmtBytes(t.done)} de ${fmtBytes(t.total)}`
        : ""
  );
  setText($("#tpFile"), t.current || "");

  // Gráfica sparkline en vivo
  const hist = t.speedHistory || [];
  const showSpark = (t.status === "active" || t.status === "reconnecting" || t.status === "paused") && hist.length >= 2;
  setHidden($("#tpSparkWrap"), !showSpark);
  if (showSpark) {
    renderSparkline($("#tpSpark"), hist, "blue");
    const peak = Math.max(...hist);
    setText($("#tpPeak"), peak > 0 ? `Máx ${fmtBytes(peak)}/s` : "");
  }

  // Botón Reanudar (en pausa o error reanudable)
  const canResume = !!t.canResume && (t.status === "paused" || t.status === "error");
  setHidden($("#tpResume"), !canResume);
  // Si es error y ya mostramos Reanudar, ocultar Reintentar duplicado
  setHidden($("#tpRetry"), !(t.status === "rejected" || t.status === "canceled" || (t.status === "error" && !canResume)));
  syncSpeedButtons();
}

/* ---- recibir ---- */
function renderReceive() {
  const on = st.receiving;
  setText($("#rxName"), st.device.name);
  $("#rxRadar").classList.toggle("paused", !on);
  setText($("#rxTitle"), on ? "Listo para recibir" : "Recibir en pausa");
  setText($("#rxToggle"), on ? "Dejar de recibir" : "Volver a recibir");
  $("#rxToggle").className = "btn " + (on ? "btn-ghost" : "btn-coral");

  // Tarjeta de código P2P directo sin cuentas
  const code = st.code?.code || "";
  setHidden($("#rxCodeCard"), !on);
  if (on) {
    setText($("#rxCodeVal"), code || "Generando…");
    $("#rxCopyCode").disabled = !code;
  }

  const ips = $("#rxIps");
  const labels = st.device.ips.map((ip) => (st.device.port === 47625 ? ip : `${ip}:${st.device.port}`));
  const remIp = st.remote?.state === "connected" ? (st.remote.ip || "") : "";
  const sig = labels.join("|") + "::" + remIp;
  if (ips.dataset.sig !== sig) {
    ips.dataset.sig = sig;
    let html = "";
    if (remIp) {
      html += `<button type="button" class="chip-ip remote mono" data-copy="${esc(remIp)}" title="Dirección de Mis equipos (Tailscale)">${ic("copy")}Mis equipos: ${esc(remIp)}</button>`;
    }
    html += labels.map((l) => `<button type="button" class="chip-ip mono" data-copy="${esc(l)}" title="Solo funciona si ambos equipos están en el mismo Wi-Fi">${ic("copy")}Solo mismo Wi-Fi: ${esc(l)}</button>`).join("");
    ips.innerHTML = html || '<span class="faint">Sin conexión a una red</span>';
  }
  setHidden($("#rxRemoteBar"), false);
  renderRemoteBar($("#rxRemoteBar"), "recv");
  setText($("#destPath"), st.dest);
  setHidden($("#destFree"), !st.destFree);
  if (st.destFree) setText($("#destFreeText"), "Espacio libre en este disco: " + fmtBytes(st.destFree));

  const chips = $("#destChips");
  const opts = st.destOptions.map((o) => ({ ...o, on: same(o.path, st.dest) }));
  const custom = !opts.some((o) => o.on);
  const sig2 = JSON.stringify([opts.map((o) => [o.key, o.on]), custom, custom ? st.dest : ""]);
  if (chips.dataset.sig !== sig2) {
    chips.dataset.sig = sig2;
    const iconFor = { downloads: "download", desktop: "monitor", documents: "file-text", videos: "file-video", pictures: "file-image" };
    chips.innerHTML =
      opts.map((o) => `<button type="button" class="chip" data-path="${esc(o.path)}" aria-pressed="${o.on}">${ic(iconFor[o.key] || "folder")}${esc(o.label)}</button>`).join("") +
      (custom ? `<button type="button" class="chip" aria-pressed="true" data-path="${esc(st.dest)}">${ic("folder")}${esc(baseName(st.dest))}</button>` : "") +
      `<button type="button" class="chip" id="chipOther">${ic("folder-plus")}Otra carpeta…</button>`;
  }
  const ask = $("#askConfirm");
  if (ask.checked !== st.askConfirm) ask.checked = st.askConfirm;

  const list = $("#rxList");
  const all = st.transfers.filter((t) => t.dir === "recv");
  const live = all.find((t) => t.status === "active");
  setHidden($("#rxActive"), !live);
  if (live) {
    const pct = live.total ? Math.min(100, Math.floor((live.done / live.total) * 100)) : 0;
    $("#rxActive").dataset.id = live.id;
    setText($("#raTitle"), "Recibiendo de " + (live.peer || "otro equipo"));
    setText($("#raPct"), pct + "%");
    const raRt = $("#raRoute");
    setHidden(raRt, !live.route);
    if (live.route && raRt) {
      raRt.className = "route-pill sm" + (live.routeWarn ? " is-warn" : "");
      setText(raRt, live.route);
      raRt.title = live.routeWarn
        ? "Conexión por relé (más lenta que directa). Prueba Código P2P o revisa firewall/VPN."
        : "Ruta de conexión";
    }
    $("#raBar").style.transform = `scaleX(${live.total ? live.done / live.total : 0})`;
    setText($("#raFile"), `${live.current ? live.current + " · " : ""}${fmtBytes(live.done)} de ${fmtBytes(live.total)}`);
    setText($("#raSpeed"), live.speed > 0 ? `${fmtBytes(live.speed)}/s · faltan ${fmtEta(live.eta)}` : "");
    const hist = live.speedHistory || [];
    setHidden($("#raSpark"), hist.length < 2);
    if (hist.length >= 2) renderSparkline($("#raSpark"), hist, "coral");
  }
  renderNotesInto($("#rxNotesHead"), $("#rxNotesCard"), $("#rxNotesList"), st.notes);
  const rx = all.filter((t) => t !== live);
  reconcile(list, rx, (t) => t.id, makeTransferRow, updateTransferRow);
  let none = $("#rxNone");
  if (!rx.length && !none) {
    none = document.createElement("li"); none.id = "rxNone"; none.className = "none";
    none.textContent = "Todavía no has recibido nada en esta sesión.";
    list.append(none);
  } else if (rx.length && none) none.remove();
}

/* ---- celular / navegador QR ---- */
function renderMobile() {
  const ws = st.webShare || { active: false };
  setHidden($("#mobOff"), !!ws.active);
  setHidden($("#mobOn"), !ws.active);
  const qr = $("#mobQr");
  if (ws.active) {
    if (qr && qr.dataset.url !== ws.url) {
      qr.dataset.url = ws.url || "";
      qr.innerHTML = ws.qrSvg || "";
    }
    setText($("#mobUrl"), ws.url || "");
    const connected = (ws.hits || 0) > 0;
    setHidden($("#mobConnectedBadge"), !connected);
    if (connected) {
      setText($("#mobConnectedTxt"), ws.lastClient ? `Celular conectado (${ws.lastClient})` : "Celular conectado");
    }
    const eps = ws.endpoints || [];
    const epWrap = $("#mobEndpoints");
    setHidden(epWrap, eps.length < 2);
    if (epWrap && eps.length >= 2) {
      const sig = eps.map((e) => `${e.ip}:${e.selected ? 1 : 0}`).join("|");
      if (epWrap.dataset.sig !== sig) {
        epWrap.dataset.sig = sig;
        epWrap.innerHTML = eps.map((e) =>
          `<button type="button" class="chip-ip${e.selected ? " remote" : ""} act-mob-ip" data-ip="${esc(e.ip)}" title="Usar esta red para el QR">${esc(e.label)} · <span class="mono">${esc(e.ip)}</span></button>`
        ).join("");
      }
    }
  } else if (qr) {
    qr.dataset.url = "";
  }
  const sel = st.selection || [];
  setHidden($("#mobClearFiles"), sel.length === 0);
  setHidden($("#mobFilesList"), sel.length === 0);
  setHidden($("#mobFilesHint"), sel.length > 0);
  reconcile($("#mobFilesList"), sel, (i) => i.id, makeFileRow, updateFileRow);

  renderNotesInto($("#mobNotesHead"), $("#mobNotesCard"), $("#mobNotesList"), st.notes);

  const mobRx = st.transfers.filter((t) => t.dir === "recv" && t.peer === "Celular / Navegador");
  setHidden($("#mobRxHead"), mobRx.length === 0);
  setHidden($("#mobRxList"), mobRx.length === 0);
  reconcile($("#mobRxList"), mobRx, (t) => t.id, makeTransferRow, updateTransferRow);
}

/* ---- solicitud entrante ---- */
function renderIncoming() {
  const inc = st.incoming[0];
  const ov = $("#ovIncoming");
  setHidden(ov, !inc);
  if (!inc) { shownIncoming = ""; return; }
  ov.dataset.id = inc.id;
  const title = $("#inTitle");
  const b = document.createElement("b");
  b.textContent = inc.from;
  title.replaceChildren(b, ` quiere enviarte ${inc.count === 1 ? "un archivo" : inc.count + " archivos"}`);
  setText($("#inSub"), fmtBytes(inc.total) + (inc.addr ? " · desde " + inc.addr : ""));
  const names = $("#inNames");
  const lines = inc.names.map((n) => baseName(n));
  const extra = inc.count - lines.length;
  names.innerHTML = lines.map((n) => `<div>${esc(n)}</div>`).join("") + (extra > 0 ? `<div class="faint">y ${extra} más…</div>` : "");
  setText($("#inDest"), baseName(st.dest));
  $("#inDest").title = st.dest;
  setHidden($("#inTrustWrap"), !inc.canTrust);
  setHidden($("#inMore"), st.incoming.length < 2);
  setText($("#inMore"), `Hay ${st.incoming.length - 1} solicitud(es) más esperando.`);
  if (shownIncoming !== inc.id) {
    shownIncoming = inc.id;
    const chk = $("#inTrust");
    if (chk) chk.checked = false;
    playChime("incoming");
    $("#inYes").focus();
  }
}

/* ---- ajustes ---- */
function renderSettings() {
  if (!$("#ovSettings").hidden) {
    syncThemeControls();
    syncSpeedButtons();
    const soundEl = $("#soundToggle");
    if (soundEl && soundEl.checked !== !st.muteSound) soundEl.checked = !st.muteSound;

    const r = st.remote || { state: "off" };
    setHidden($("#remOff"), r.state !== "off");
    setHidden($("#remStarting"), r.state !== "starting");
    setHidden($("#remLogin"), r.state !== "needs_login");
    setHidden($("#remConnected"), r.state !== "connected");
    setHidden($("#remError"), r.state !== "error");
    if (r.state === "connected") {
      $("#remInfo").innerHTML =
        `Dirección remota: <span class="mono">${esc(r.ip || "—")}</span>` +
        (r.account ? ` · Cuenta: <b>${esc(r.account)}</b>` : "") +
        (r.dnsName ? `<br>Nombre en red: <span class="mono">${esc(r.dnsName)}</span>` : "");
    }
    if (r.state === "error") setText($("#remErrMsg"), r.error || "Error al conectar.");

    const ig = st.integration;
    setHidden($("#setWin"), !ig.supported);
    setHidden($("#setNotInstalled"), ig.installed);
    setHidden($("#setInstalled"), !ig.installed);
    if (ig.installed) {
      setText($("#setInstVer"), ig.installedVersion ? `Instalado · v${ig.installedVersion}` : "Instalado");
      setHidden($("#setUpdateNow"), !ig.needsUpdate);
      if (ig.needsUpdate) {
        $("#setUpdateNow").innerHTML = `${ic("refresh-cw")}Actualizar copia instalada a v${esc(st.version)}`;
      }
    }
    const sh = ig.share || {};
    setHidden($("#shareBox"), !sh.supported);
    setHidden($("#shareOff"), !!sh.registered);
    setHidden($("#shareOn"), !sh.registered);
    $("#shareInstall").disabled = !!sh.busy;
    $("#shareRemove").disabled = !!sh.busy;
    setText($("#shareInstall"), sh.busy ? "Un momento…" : "Activar en Compartir");
    if (sh.registered) setHidden($("#shareDev"), true);

    const trusted = st.trustedPeers || [];
    setHidden($("#trustedEmpty"), trusted.length > 0);
    const tl = $("#trustedList");
    setHidden(tl, trusted.length === 0);
    const tsig = trusted.map((p) => p.fp).join(",");
    if (tl && tl.dataset.sig !== tsig) {
      tl.dataset.sig = tsig;
      tl.innerHTML = trusted.map((p) => `
        <li class="trusted-row">
          <div class="grow">
            <b>${esc(p.name)}</b>
            <span class="mono">${esc((p.fp || "").slice(0, 16))}…${p.addedAt ? " · " + ago(p.addedAt) : ""}</span>
          </div>
          <button type="button" class="btn btn-danger btn-sm act-rm-trusted" data-fp="${esc(p.fp)}">Quitar</button>
        </li>`).join("");
    }

    const dev = st.device;
    const myOS = osLabel(st.os);
    $("#setAbout").innerHTML =
      `Pásalo ${esc(st.version)}${myOS ? " · " + esc(myOS) : ""}<br>` +
      `Dirección local: <span class="mono">${esc(dev.ips.join(", ") || "sin red")}</span> · puerto <span class="mono">${dev.port}</span><br>` +
      (r.state === "connected" && r.ip ? `Dirección por Internet: <span class="mono">${esc(r.ip)}</span><br>` : "") +
      `Búsqueda automática: ${st.discoveryOk ? "activa" : "no disponible"}<br>` +
      `Datos: <span class="mono">${esc(st.dataDir)}</span>`;
    setHidden($("#btnQuitApp"), st.os === "windows");
  }
}
function openSettings(scrollToId = "") {
  setHidden($("#ovSettings"), false);
  act("integration", { action: "share-refresh" });
  if (st) $("#setName").value = st.device.name;
  renderSettings();
  if (scrollToId) {
    const el = $("#" + scrollToId);
    if (el) el.scrollIntoView({ behavior: prefersReducedMotion() ? "auto" : "smooth", block: "center" });
  }
}
function closeSettings() { setHidden($("#ovSettings"), true); }

/* ------------------------------------------------------------ pegar y arrastrar archivos */
async function pasteFromClipboard() {
  const r = await act("files/paste");
  if (r && r.added > 0) {
    toast(`Se ${r.added === 1 ? "agregó 1 elemento" : "agregaron " + r.added + " elementos"} desde el portapapeles.`, "ok");
    if (view !== "send") go("send");
  }
}

async function uploadDroppedFiles(dt) {
  const items = dt?.items ? [...dt.items] : [];
  const files = [];
  let hadDir = false;
  if (items.length) {
    for (const item of items) {
      if (item.kind !== "file") continue;
      const entry = typeof item.webkitGetAsEntry === "function" ? item.webkitGetAsEntry() : null;
      if (entry && entry.isDirectory) { hadDir = true; continue; }
      const f = item.getAsFile();
      if (f) files.push(f);
    }
  } else if (dt?.files) {
    files.push(...dt.files);
  }
  const fm = isMac() ? "Finder" : "el Explorador";
  const ck = isMac() ? "⌘C" : "Ctrl+C";
  const pk = isMac() ? "⌘V" : "Ctrl+V";
  if (!files.length) {
    if (hadDir) toast(`Para enviar carpetas usa ${ck} y ${pk} desde ${fm} o el botón Carpeta.`, "info", 5500);
    return;
  }
  const maxOne = 100 * 1024 * 1024;
  const big = files.find((f) => f.size > maxOne);
  if (big) {
    toast(`«${big.name}» pesa más de 100 MB: cópialo con ${ck} y pégalo aquí con ${pk} (funciona hasta +2 TB sin copiar nada).`, "info", 6500);
    return;
  }
  const fd = new FormData();
  for (const f of files) fd.append("file", f, f.name);
  try {
    const r = await fetch("/api/files/drop", {
      method: "POST",
      headers: { "X-Pasalo-Token": TOKEN },
      body: fd,
    });
    let j = {};
    try { j = await r.json(); } catch { /* sin cuerpo */ }
    if (!r.ok) throw new Error(j.error || "No pude agregar los archivos arrastrados.");
    const extra = hadDir ? ` (las carpetas se agregan con ${pk} o el botón Carpeta)` : "";
    toast(`Se ${j.added === 1 ? "agregó 1 archivo" : "agregaron " + j.added + " archivos"}${extra}.`, "ok");
    if (view !== "send") go("send");
  } catch (e) {
    toast(e.message, "error", 6000);
  }
}

/* ------------------------------------------------------------ eventos */
async function pick(kind) {
  const r = await act("files/pick", { kind });
  if (r && !r.canceled && r.added === 0 && kind === "folder") toast("Esa carpeta ya estaba en la lista.", "info");
}

function bind() {
  $("#brand").onclick = () => go("home");
  $$(".seg-nav .seg-btn").forEach((b) => (b.onclick = () => go(b.dataset.nav)));
  $$("[data-back]").forEach((b) => (b.onclick = () => go("home")));

  $("#btnSettings").onclick = () => openSettings();
  $("#setClose").onclick = closeSettings;
  $("#ovSettings").addEventListener("mousedown", (e) => { if (e.target.id === "ovSettings") closeSettings(); });

  $("#btnTheme").onclick = () => {
    const next = isDarkEffective() ? "light" : "dark";
    applyTheme(next);
  };
  $("#themeSeg").addEventListener("click", (e) => {
    const b = e.target.closest("button[data-theme-val]");
    if (b) applyTheme(b.dataset.themeVal);
  });

  $("#netPill").onclick = () => {
    if (st?.code?.ready && st.code.code) copyText(st.code.code, "Código " + st.code.code + " copiado.");
    else if (st?.remote?.state === "needs_login") act("remote", { action: "open-auth" });
    else if (view !== "receive") go("receive");
    else openSettings("setRemote");
  };
  $("#homeRemoteBtn").onclick = () => {
    const s = st?.remote?.state;
    if (s === "off") act("remote", { action: "enable" });
    else if (s === "needs_login") act("remote", { action: "open-auth" });
    else openSettings("setRemote");
  };
  $("#me").onclick = () => {
    const ip = st?.device?.ips?.[0];
    if (ip) copyText(ip, "Tu dirección local (" + ip + ") fue copiada.");
    else openSettings();
  };

  $("#goSend").onclick = () => { go("send"); if (st && !st.selection.length) pick("files"); };
  $("#goRecv").onclick = () => go("receive");
  $("#goMobile").onclick = () => go("mobile");

  $("#pickFiles").onclick = () => pick("files");
  $("#pickFolder").onclick = () => pick("folder");
  $("#pasteFiles").onclick = pasteFromClipboard;
  $("#addFiles").onclick = () => pick("files");
  $("#addFolder").onclick = () => pick("folder");
  $("#addPaste").onclick = pasteFromClipboard;
  $("#clearFiles").onclick = () => { fileQuery = ""; $("#fileFilter").value = ""; act("files/clear"); };
  $("#fileFilter").addEventListener("input", (e) => { fileQuery = e.target.value; renderSend(); });
  $("#sendItems").addEventListener("click", (e) => {
    const x = e.target.closest(".x-btn");
    if (x) act("files/remove", { id: x.closest(".row").dataset.id });
  });

  // Acciones delegadas para barras de conexión, copiar, notas rápidas y equipos de confianza
  document.addEventListener("click", async (e) => {
    const remBtn = e.target.closest("[data-rem]");
    if (remBtn) { act("remote", { action: remBtn.dataset.rem }); return; }
    const copyBtn = e.target.closest("[data-copy]");
    if (copyBtn) { copyText(copyBtn.dataset.copy, "Dirección copiada."); return; }
    if (e.target.closest("[data-open-settings]")) { openSettings("setRemote"); return; }

    const copyNote = e.target.closest(".act-copy-note");
    if (copyNote) {
      const id = copyNote.closest(".note-item")?.dataset.noteId;
      const note = (st?.notes || []).find((n) => n.id === id);
      if (note) copyText(note.text, "Texto copiado al portapapeles.");
      return;
    }
    const rmNote = e.target.closest(".act-rm-note");
    if (rmNote) {
      const id = rmNote.closest(".note-item")?.dataset.noteId;
      if (id) act("text/remove", { id });
      return;
    }
    const sendTextBtn = e.target.closest(".act-send-text");
    if (sendTextBtn) {
      const devId = sendTextBtn.dataset.dev;
      const txt = ($("#sendTextInput")?.value || "").trim();
      if (!txt) { toast("Escribe o pega un texto antes de enviarlo.", "info"); return; }
      sendTextBtn.disabled = true;
      const r = await act("text/send", { deviceId: devId, text: txt });
      sendTextBtn.disabled = false;
      if (r) {
        $("#sendTextInput").value = "";
        toast("Texto enviado correctamente.", "ok");
      }
      return;
    }
    const rmTrust = e.target.closest(".act-rm-trusted");
    if (rmTrust) {
      const fp = rmTrust.dataset.fp;
      if (fp && await act("trusted/remove", { fp })) toast("Equipo quitado de confianza.", "ok");
    }
  });

  $("#btnRescan").onclick = async () => {
    const b = $("#btnRescan");
    const icon = $("svg", b);
    if (icon) icon.classList.add("spin");
    b.disabled = true;
    await act("scan/now");
    setTimeout(() => {
      if (icon) icon.classList.remove("spin");
      b.disabled = false;
    }, 900);
  };

  // Selector de modo en Enviar: Sin cuenta (Código) vs Misma cuenta (Mis equipos)
  $("#sendModeSeg").addEventListener("click", (e) => {
    const b = e.target.closest("button[data-send-mode]");
    if (!b || b.dataset.sendMode === sendMode) return;
    sendMode = b.dataset.sendMode;
    renderSend();
  });

  // Conectar por código P2P directo (sin cuentas)
  const connectCode = async () => {
    const v = $("#codeInput").value.trim();
    if (!v) { toast("Escribe el código que aparece en la pantalla Recibir del otro equipo.", "info"); return; }
    const b = $("#codeGo");
    b.disabled = true;
    setText(b, "Conectando…");
    try {
      const r = await api("code/connect", { code: v });
      toast(`Conectado directo con ${r.name || "el otro equipo"}. Toca su nombre para enviar.`, "ok", 5500);
      $("#codeInput").value = "";
    } catch (e) {
      toast(e.message, "error", 8000);
    } finally {
      b.disabled = false;
      setText(b, "Conectar");
    }
  };
  $("#codeGo").onclick = connectCode;
  $("#codeInput").addEventListener("keydown", (e) => { if (e.key === "Enter") connectCode(); });

  // Copiar / rotar código en Recibir
  $("#rxCopyCode").onclick = () => {
    if (st?.code?.code) copyText(st.code.code, `Código ${st.code.code} copiado. Pásalo por WhatsApp.`);
  };
  $("#rxRotateCode").onclick = async () => {
    const r = await act("code/rotate");
    if (r?.code) toast(`Nuevo código generado: ${r.code}`, "ok", 3500);
  };

  const manual = async () => {
    const v = $("#manualAddr").value.trim();
    if (!v) { toast("Escribe un código, IP o nombre del otro equipo.", "info"); return; }
    const b = $("#manualGo");
    b.disabled = true;
    setText(b, "Buscando…");
    try {
      await api("manual", { addr: v });
      toast("Equipo encontrado y agregado a la lista.", "ok");
      $("#manualAddr").value = "";
    } catch (e) {
      toast(e.message, "error", 7500);
    } finally {
      b.disabled = false;
      setText(b, "Conectar");
    }
  };
  $("#manualGo").onclick = manual;
  $("#manualAddr").addEventListener("keydown", (e) => { if (e.key === "Enter") manual(); });

  // panel de progreso del envío
  const curId = () => $("#tpSend").dataset.id;
  $("#tpPause").onclick = () => act("transfer/pause", { id: curId() });
  $("#tpResume").onclick = () => act("transfer/resume", { id: curId() });
  $("#tpCancel").onclick = () => act("transfer/cancel", { id: curId() });
  $("#tpClose").onclick = () => { dismissed.add(curId()); render(); };
  $("#tpMore").onclick = () => { dismissed.add(curId()); render(); };
  $("#tpFinish").onclick = async () => { dismissed.add(curId()); await act("files/clear"); go("home"); };
  $("#tpRetry").onclick = async () => {
    const id = curId();
    const cur = st.transfers.find((x) => x.id === id);
    const dev = sentTo[id] || cur?.deviceId;
    if (!dev || !st.devices.some((d) => d.id === dev)) {
      dismissed.add(id); render();
      toast("Ese equipo ya no aparece. Elígelo de nuevo en la lista.", "info");
      return;
    }
    dismissed.add(id);
    sendTo(dev);
  };

  // límite de velocidad en vivo (en panel de envío y en ajustes)
  const onSpeedClick = (e) => {
    const b = e.target.closest("button[data-speed]");
    if (!b) return;
    const v = Number(b.dataset.speed);
    act("settings", { maxSpeedMBps: v }).then((r) => {
      if (r) toast(v > 0 ? `Velocidad limitada a ${v} MB/s.` : "Velocidad sin límite.", "ok", 2600);
    });
  };
  $("#tpSpeedSeg").addEventListener("click", onSpeedClick);
  $("#speedSeg").addEventListener("click", onSpeedClick);

  // recibir
  $("#rxToggle").onclick = () => act("receive", { on: !st.receiving });
  $("#destPick").onclick = () => act("dest/pick");
  $("#destChips").addEventListener("click", (e) => {
    const c = e.target.closest(".chip");
    if (!c) return;
    if (c.id === "chipOther") act("dest/pick");
    else act("dest", { path: c.dataset.path });
  });
  $("#askConfirm").onchange = (e) => act("settings", { askConfirm: e.target.checked });
  $("#soundToggle").onchange = (e) => act("settings", { muteSound: !e.target.checked });
  $("#raCancel").onclick = () => act("transfer/cancel", { id: $("#rxActive").dataset.id });
  bindTransferList($("#rxList"));
  bindTransferList($("#recentList"));
  bindTransferList($("#mobRxList"));
  $("#clearRecent").onclick = () => act("transfer/clear");
  $("#clearNotesHome").onclick = () => act("text/clear");
  $("#clearNotesRx").onclick = () => act("text/clear");
  $("#clearNotesMob").onclick = () => act("text/clear");

  // celular / navegador QR
  $("#mobStart").onclick = async () => { if (await act("webshare", { action: "start" })) toast("Portal QR activado.", "ok"); };
  $("#mobStop").onclick = async () => { if (await act("webshare", { action: "stop" })) toast("Portal QR apagado.", "info"); };
  $("#mobRotate").onclick = async () => { if (await act("webshare", { action: "rotate" })) toast("Nuevo código QR generado.", "ok"); };
  $("#mobCopyUrl").onclick = () => { if (st?.webShare?.url) copyText(st.webShare.url, "Enlace del portal QR copiado."); };
  $("#mobTestSelf").onclick = () => act("webshare", { action: "open-self" });
  $("#mobOpenWifi").onclick = () => act("webshare", { action: "open-wifi" });
  $("#mobOpenFirewall").onclick = () => act("webshare", { action: "open-firewall" });
  $("#mobEndpoints").addEventListener("click", (e) => {
    const b = e.target.closest(".act-mob-ip");
    if (b && b.dataset.ip) act("webshare", { action: "select", ip: b.dataset.ip });
  });
  $("#mobPickFiles").onclick = () => pick("files");
  $("#mobPickFolder").onclick = () => pick("folder");
  $("#mobClearFiles").onclick = () => act("files/clear");
  $("#mobFilesList").addEventListener("click", (e) => {
    const x = e.target.closest(".x-btn");
    if (x) act("files/remove", { id: x.closest(".row").dataset.id });
  });
  $("#mobShareText").onclick = async () => {
    const txt = ($("#mobTextInput").value || "").trim();
    if (!txt) { toast("Escribe o pega un texto primero.", "info"); return; }
    if (await act("text/share", { text: txt })) {
      $("#mobTextInput").value = "";
      toast("Texto visible ahora en el celular.", "ok");
    }
  };

  // solicitud entrante
  const respond = (accept) => {
    const id = $("#ovIncoming").dataset.id;
    const trust = accept && !!$("#inTrust")?.checked;
    if (id) act("incoming/respond", { id, accept, trust });
  };
  $("#inYes").onclick = () => respond(true);
  $("#inNo").onclick = () => respond(false);
  $("#inChange").onclick = () => act("dest/pick");

  // aviso si se intenta cerrar la ventana con una transferencia en curso
  window.addEventListener("beforeunload", (e) => {
    if (!quitRequested && st?.transfers?.some((t) => isBusyStatus(t.status))) {
      e.preventDefault();
      e.returnValue = "";
    }
  });

  // ajustes: conexión por Internet
  $("#remEnable").onclick = () => act("remote", { action: "enable" });
  $("#remRetry").onclick = () => act("remote", { action: "enable" });
  $("#remOpenAuth").onclick = () => act("remote", { action: "open-auth" });
  $("#remCopyAuth").onclick = () => { if (st.remote?.authUrl) copyText(st.remote.authUrl, "Enlace de inicio de sesión copiado."); };
  $("#remCopyIp").onclick = () => { if (st.remote?.ip) copyText(st.remote.ip, "Dirección remota copiada."); };
  $("#remDisable").onclick = () => act("remote", { action: "disable" });
  $("#remCancelStart").onclick = () => act("remote", { action: "disable" });
  $("#remCancelLogin").onclick = () => act("remote", { action: "disable" });
  $("#remDisableErr").onclick = () => act("remote", { action: "disable" });
  $("#remLogout").onclick = async () => { if (await act("remote", { action: "logout" })) toast("Sesión remota cerrada.", "ok"); };
  $("#openDataDir").onclick = () => act("open-data");
  $("#btnQuitApp").onclick = async () => {
    quitRequested = true;
    closeSettings();
    await act("quit");
    setText($("#offline"), "Pásalo se cerró correctamente. Ya puedes cerrar esta ventana.");
    setHidden($("#offline"), false);
    window.close();
  };

  // ajustes generales y Windows
  const saveName = async () => { const r = await act("settings", { name: $("#setName").value }); if (r) toast("Nombre guardado.", "ok"); };
  $("#setNameSave").onclick = saveName;
  $("#setName").addEventListener("keydown", (e) => { if (e.key === "Enter") saveName(); });
  const install = async (btn, isUpdate = false) => {
    btn.disabled = true;
    const r = await act("integration", { action: "install" });
    btn.disabled = false;
    if (r) {
      toast(
        isUpdate
          ? `Listo. Pásalo instalado se actualizó a v${st?.version || ""}.`
          : "Listo. Ya aparece en clic derecho, menú Inicio y Aplicaciones instaladas.",
        "ok",
        6000
      );
    }
  };
  $("#installNow").onclick = (e) => install(e.currentTarget, !!(st?.integration?.installed && st?.integration?.needsUpdate));
  $("#setInstall").onclick = (e) => install(e.currentTarget, false);
  $("#setUpdateNow").onclick = (e) => install(e.currentTarget, true);
  $("#installLater").onclick = () => { store.set("pasalo.hideInstall", "1"); render(); };
  const shareInstall = async () => {
    setHidden($("#shareMsg"), true);
    try {
      await api("integration", { action: "share-install" });
      setHidden($("#shareDev"), true);
      toast("Listo: Pásalo ya sale en Compartir.", "ok", 6000);
    } catch (e) {
      if (e.message === "MODO_PROGRAMADOR") setHidden($("#shareDev"), false);
      else { const m = $("#shareMsg"); m.textContent = e.message; setHidden(m, false); }
    }
  };
  $("#shareInstall").onclick = shareInstall;
  $("#shareDevRetry").onclick = shareInstall;
  $("#shareDevOpen").onclick = () => act("integration", { action: "devsettings" });
  $("#shareRemove").onclick = async () => { if (await act("integration", { action: "share-uninstall" })) toast("Se quitó de Compartir.", "ok"); };
  $("#setUninstall").onclick = async () => {
    if (await act("integration", { action: "uninstall" })) {
      toast("Pásalo se desinstaló (Inicio, clic derecho y Aplicaciones instaladas). Al cerrar esta ventana se limpiará la carpeta instalada.", "ok", 7000);
    }
  };

  // atajos de teclado (Escape, Ctrl+V pegar archivos, Ctrl+O abrir archivos)
  document.addEventListener("keydown", (e) => {
    const inField = e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement;
    if (!$("#ovIncoming").hidden) {
      if (e.key === "Escape") { e.preventDefault(); respond(false); }
      return;
    }
    if (e.key === "Escape") {
      if (!$("#ovSettings").hidden) closeSettings();
      else if (view !== "home" && !inField) go("home");
      return;
    }
    if (!inField && $("#ovSettings").hidden && (e.ctrlKey || e.metaKey)) {
      const k = e.key.toLowerCase();
      if (k === "v") {
        e.preventDefault();
        pasteFromClipboard();
      } else if (k === "o") {
        e.preventDefault();
        if (view !== "send") go("send");
        pick("files");
      }
    }
  });

  // arrastrar y soltar archivos en cualquier parte de la ventana
  const setDragUI = (on) => {
    setHidden($("#dropOverlay"), !on);
    $("#sendEmpty").classList.toggle("is-drag", on);
  };
  window.addEventListener("dragenter", (e) => {
    if (!e.dataTransfer || ![...e.dataTransfer.types].includes("Files")) return;
    e.preventDefault();
    dragDepth++;
    setDragUI(true);
  });
  window.addEventListener("dragover", (e) => {
    if (!e.dataTransfer || ![...e.dataTransfer.types].includes("Files")) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
  });
  window.addEventListener("dragleave", () => {
    dragDepth = Math.max(0, dragDepth - 1);
    if (dragDepth === 0) setDragUI(false);
  });
  window.addEventListener("drop", (e) => {
    e.preventDefault();
    dragDepth = 0;
    setDragUI(false);
    if (e.dataTransfer && ((e.dataTransfer.items && e.dataTransfer.items.length) || (e.dataTransfer.files && e.dataTransfer.files.length))) {
      uploadDroppedFiles(e.dataTransfer);
    }
  });

  window.addEventListener("contextmenu", (e) => {
    if (!(e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement)) e.preventDefault();
  });
}

syncThemeControls();
bind();
showView(false);
connect();
// refresco ligero para "hace un momento…" y para quitar equipos que desaparecen
setInterval(() => { if (st) render(); }, 5000);
