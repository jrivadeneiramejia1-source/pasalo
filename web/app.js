"use strict";
/* Pásalo — interfaz. Habla con el programa por /api (solo en este equipo). */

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
let shownIncoming = "";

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
const setText = (el, t) => { if (el.textContent !== t) el.textContent = t; };
const setHidden = (el, h) => { if (el.hidden !== h) el.hidden = h; };
const esc = (s) => s.replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const baseName = (p) => p.replace(/[\\/]+$/, "").split(/[\\/]/).pop() || p;
const same = (a, b) => a.toLowerCase().replace(/[\\/]+$/, "") === b.toLowerCase().replace(/[\\/]+$/, "");
const store = {
  get(k) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* sin almacenamiento */ } },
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
    render();
  };
  es.onerror = () => {
    if (!offlineTimer) offlineTimer = setTimeout(() => setHidden($("#offline"), false), 4000);
  };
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
  setTimeout(() => { t.classList.add("out"); setTimeout(() => t.remove(), 260); }, ms);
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

/* ------------------------------------------------------------ navegación */
function go(v) {
  if (v === view) return;
  if (view === "send") act("scan", { on: false });
  if (view === "receive") act("receive", { on: false });
  view = v;
  if (v === "send") act("scan", { on: true });
  if (v === "receive") act("receive", { on: true });
  showView();
  render();
}
function showView() {
  for (const v of ["home", "send", "receive"]) {
    const el = $("#view-" + v);
    const on = v === view;
    if (el.hidden === on) {
      el.hidden = !on;
      if (on) { el.style.animation = "none"; void el.offsetWidth; el.style.animation = ""; }
    }
  }
  window.scrollTo(0, 0);
}

/* ------------------------------------------------------------ pintar */
function render() {
  if (!st) return;
  if (firstState) {
    firstState = false;
    lastOpenSeq = st.openSeq;
    if (st.openSeq > 0 && st.openMode === "send") { view = "home"; go("send"); }
    else showView();
  } else if (st.openSeq > lastOpenSeq) {
    lastOpenSeq = st.openSeq;
    if (st.openMode === "send") {
      for (const t of st.transfers) {
        if (t.dir === "send" && !isBusyStatus(t.status)) dismissed.add(t.id);
      }
      go("send");
    }
  }
  renderTop();
  if (view === "home") renderHome();
  if (view === "send") renderSend();
  if (view === "receive") renderReceive();
  renderIncoming();
  renderSettings();
}

function renderTop() {
  setText($("#meName"), st.device.name);
  const ip = st.device.ips[0] || "";
  setText($("#meIp"), ip);
  setHidden($("#meIp"), !ip);
}

/* ---- transferencias (filas compartidas) ---- */
function makeTransferRow() {
  const li = document.createElement("li");
  li.className = "row tr";
  li.innerHTML = `
    <span class="fi">${ic("arrow-up-right")}</span>
    <div class="grow"><div class="name"></div><div class="meta"></div></div>
    <span class="pill"></span>
    <button class="btn btn-ghost btn-sm act-open" hidden>${ic("folder-open")}Abrir carpeta</button>
    <button class="x-btn act-rm" aria-label="Quitar de la lista" title="Quitar de la lista" hidden>${ic("x")}</button>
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
  const sig = JSON.stringify([r.state, r.ip || "", r.account || "", r.error || "", mode]);
  if (el.dataset.sig === sig) return;
  el.dataset.sig = sig;
  el.className = "remote-bar" + (r.state === "connected" ? " is-ok" : r.state === "needs_login" ? " is-warn" : "");
  if (r.state === "off") {
    el.innerHTML = `<div class="grow"><b>¿El otro equipo está en otro Wi-Fi o ciudad?</b><span>Activa la conexión por Internet (integrada, sin instalar nada).</span></div>
      <button class="btn btn-ghost btn-sm" data-rem="enable">${ic("wifi")}Activar por Internet</button>`;
  } else if (r.state === "starting") {
    el.innerHTML = `${ic("loader-circle", "spin")}<div class="grow"><b>Conectando por Internet…</b><span>Preparando túnel cifrado directo.</span></div>
      <button class="btn btn-quiet btn-sm" data-rem="disable">Cancelar</button>`;
  } else if (r.state === "needs_login") {
    el.innerHTML = `<div class="grow"><b>Inicia sesión una vez para conectar por Internet</b><span>Usa la misma cuenta gratuita en ambos computadores.</span></div>
      <button class="btn btn-primary btn-sm" data-rem="open-auth">${ic("external-link")}Iniciar sesión</button>`;
  } else if (r.state === "connected") {
    const info = mode === "recv"
      ? `Dirección remota: <span class="mono">${esc(r.ip || "")}</span>${r.account ? " · " + esc(r.account) : ""}`
      : `Buscando también tus equipos remotos${r.account ? " (" + esc(r.account) + ")" : ""}`;
    el.innerHTML = `<div class="grow"><b>Conectado por Internet</b><span>${info}</span></div>` +
      (mode === "recv" && r.ip ? `<button class="btn btn-ghost btn-sm" data-copy="${esc(r.ip)}">${ic("copy")}Copiar IP</button>` : `<button class="btn btn-quiet btn-sm" data-open-settings>Ajustes</button>`);
  } else {
    el.innerHTML = `<div class="grow"><b>No se pudo conectar por Internet</b><span>${esc(r.error || "Intenta de nuevo.")}</span></div>
      <button class="btn btn-ghost btn-sm" data-rem="enable">Reintentar</button>`;
  }
}

function updateTransferRow(li, t) {
  const send = t.dir === "send";
  const busy = isBusyStatus(t.status);
  li.classList.toggle("busy", busy);
  li.classList.toggle("is-recv", !send);
  li.dataset.id = t.id;
  const fi = $(".fi", li);
  fi.className = "fi " + (send ? "up" : "down");
  if (fi.dataset.dir !== t.dir) { fi.dataset.dir = t.dir; fi.innerHTML = ic(send ? "arrow-up-right" : "arrow-down-to-line"); }
  const peer = t.peer || "otro equipo";
  const titles = {
    send: { preparing: "Preparando envío a " + peer, waiting: "Esperando a " + peer, active: "Enviando a " + peer, reconnecting: "Reconectando con " + peer, done: "Enviado a " + peer, error: "No se pudo enviar a " + peer, rejected: peer + " rechazó el envío", canceled: "Envío a " + peer + " cancelado" },
    recv: { active: "Recibiendo de " + peer, done: "Recibido de " + peer, error: "No se pudo recibir de " + peer, canceled: "Recepción de " + peer + " cancelada" },
  };
  setText($(".name", li), (titles[send ? "send" : "recv"][t.status]) || peer);

  let meta;
  if (t.status === "active" && t.current) meta = t.current;
  else if (t.status === "reconnecting") meta = t.err || "Progreso guardado; reconectando…";
  else if (t.status === "waiting") meta = "Esperando que acepten en el otro equipo";
  else if ((t.status === "error" || t.status === "canceled" || t.status === "rejected") && t.err) meta = t.err;
  else meta = [t.files ? plural(t.files, "archivo", "archivos") : "", t.total ? fmtBytes(t.total) : "", ago(t.ended || t.started)].filter(Boolean).join(" · ");
  setText($(".meta", li), meta);

  const pill = $(".pill", li);
  const pct = t.total ? Math.min(100, Math.floor((t.done / t.total) * 100)) : 0;
  const P = {
    preparing: ["busy", "Preparando"], waiting: ["busy", "Esperando"], active: ["busy", pct + "%"], reconnecting: ["warn", "Reconectando"],
    done: ["ok", "Listo"], error: ["bad", "Falló"], rejected: ["bad", "Rechazado"], canceled: ["warn", "Cancelado"],
  }[t.status] || ["busy", t.status];
  pill.className = "pill " + P[0];
  setText(pill, P[1]);

  setHidden($(".act-open", li), !(t.dir === "recv" && t.status === "done" && t.canReveal));
  setHidden($(".act-rm", li), busy);
  if (busy) {
    const indet = (t.status !== "active" && t.status !== "reconnecting") || !t.total;
    $(".progress", li).classList.toggle("indet", indet);
    $(".bar", li).style.transform = indet ? "" : `scaleX(${t.done / t.total})`;
    setText($(".l", li), (t.status === "active" || t.status === "reconnecting") ? `${fmtBytes(t.done)} de ${fmtBytes(t.total)}` : "");
    setText($(".r", li), t.status === "active" && t.speed > 0 ? `${fmtBytes(t.speed)}/s · faltan ${fmtEta(t.eta)}` : "");
  }
}
function bindTransferList(list) {
  list.addEventListener("click", (e) => {
    const li = e.target.closest(".tr");
    if (!li) return;
    const id = li.dataset.id;
    if (e.target.closest(".act-open")) act("reveal", { id });
    else if (e.target.closest(".act-rm")) act("transfer/remove", { id });
  });
}

/* ---- inicio ---- */
function renderHome() {
  const list = $("#recentList");
  const items = st.transfers;
  setHidden($("#recentHead"), items.length === 0);
  setHidden(list, items.length === 0);
  reconcile(list, items, (t) => t.id, makeTransferRow, updateTransferRow);
  const ig = st.integration;
  setHidden($("#installBanner"), !(ig.supported && !ig.installed && store.get("pasalo.hideInstall") !== "1"));
  $("#clearRecent").disabled = !items.some((t) => !isBusyStatus(t.status));
}

/* ---- enviar ---- */
function makeFileRow() {
  const li = document.createElement("li");
  li.className = "row";
  li.innerHTML = `<span class="fi"></span><div class="grow"><div class="name"></div><div class="meta"></div></div>
    <button class="x-btn" aria-label="Quitar" title="Quitar">${ic("x")}</button>`;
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
  const wantRemote = !!d.remote;
  const wantManual = !!d.manual && !wantRemote;
  if (nameEl.firstChild?.nodeValue !== label || !!$(".tag-manual", nameEl) !== wantManual || !!$(".tag-remote", nameEl) !== wantRemote) {
    nameEl.textContent = label;
    if (wantRemote) { const t = document.createElement("span"); t.className = "tag-remote"; t.textContent = "Por Internet"; nameEl.append(t); }
    else if (wantManual) { const t = document.createElement("span"); t.className = "tag-manual"; t.textContent = "por IP"; nameEl.append(t); }
  }
  setText($(".meta", b), d.addr);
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
function renderSend() {
  const sel = st.selection;
  setHidden($("#sendEmpty"), sel.length > 0);
  setHidden($("#sendFilled"), sel.length === 0);
  reconcile($("#sendItems"), sel, (i) => i.id, makeFileRow, updateFileRow);
  const total = sel.reduce((a, b) => a + b.size, 0);
  const busyCalc = sel.some((i) => !i.ready);
  setHidden($("#clearFiles"), sel.length === 0);
  setText($("#sendSum"), `${plural(sel.length, "elemento", "elementos")} · ${fmtBytes(total)}${busyCalc ? "…" : ""}`);

  const t = currentSend();
  setHidden($("#devicesPanel"), !!t);
  setHidden($("#tpSend"), !t);
  setHidden($("#scanLine"), !!t);
  if (t) return renderSendPanel(t);

  reconcile($("#deviceList"), st.devices, (d) => d.id, makeDevice, updateDevice);
  setHidden($("#noDevices"), st.devices.length > 0);
  renderRemoteBar($("#sendRemoteBar"), "send");
  const line = $("#scanLine");
  if (!st.discoveryOk && st.remote?.state !== "connected") {
    line.innerHTML = "Búsqueda automática no disponible";
    line.title = "Otro programa usa el puerto de búsqueda. Conecta con la dirección IP o activa Por Internet.";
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
    done: [`¡Listo! Enviado a ${peer}`, `${plural(t.files, "archivo", "archivos")} · ${fmtBytes(t.total)}`],
    error: ["No se pudo enviar", t.err],
    rejected: [`${peer} rechazó el envío`, "Puedes intentarlo de nuevo cuando quieras."],
    canceled: ["Envío cancelado", t.err || ""],
  }[t.status] || ["", ""];
  setText($("#tpTitle"), T[0]);
  setText($("#tpSub"), T[1]);
  const indet = t.status === "preparing" || t.status === "waiting" || ((t.status === "active" || t.status === "reconnecting") && !t.total);
  $("#tpProg").classList.toggle("indet", indet);
  $("#tpBar").style.transform = indet ? "" : `scaleX(${t.status === "done" ? 1 : t.done / t.total})`;
  setText($("#tpPct"), (t.status === "active" || t.status === "reconnecting") ? pct + "%" : t.status === "done" ? "100%" : "");
  setText($("#tpSpeed"), t.status === "active" && t.speed > 0 ? `${fmtBytes(t.speed)}/s · faltan ${fmtEta(t.eta)}` : (t.status === "active" || t.status === "reconnecting") ? `${fmtBytes(t.done)} de ${fmtBytes(t.total)}` : "");
  setText($("#tpFile"), t.current || "");
}

/* ---- recibir ---- */
function renderReceive() {
  const on = st.receiving;
  setText($("#rxName"), st.device.name);
  $("#rxRadar").classList.toggle("paused", !on);
  setText($("#rxTitle"), on ? "Listo para recibir" : "Recibir en pausa");
  setText($("#rxToggle"), on ? "Dejar de recibir" : "Volver a recibir");
  $("#rxToggle").className = "btn " + (on ? "btn-ghost" : "btn-coral");
  const ips = $("#rxIps");
  const labels = st.device.ips.map((ip) => (st.device.port === 47625 ? ip : `${ip}:${st.device.port}`));
  const remIp = st.remote?.state === "connected" ? (st.remote.ip || "") : "";
  const sig = labels.join("|") + "::" + remIp;
  if (ips.dataset.sig !== sig) {
    ips.dataset.sig = sig;
    let html = "";
    if (remIp) {
      html += `<button type="button" class="chip-ip remote mono" data-copy="${esc(remIp)}" title="Dirección por Internet (clic para copiar)">${ic("copy")}Internet: ${esc(remIp)}</button>`;
    }
    html += labels.map((l) => `<span class="chip-ip mono" title="Dirección en tu Wi-Fi / red local">${esc(l)}</span>`).join("");
    ips.innerHTML = html || '<span class="faint">Sin conexión a una red</span>';
  }
  renderRemoteBar($("#rxRemoteBar"), "recv");
  setText($("#destPath"), st.dest);
  setHidden($("#destFree"), !st.destFree);
  if (st.destFree) setText($("#destFree"), "Espacio libre en este disco: " + fmtBytes(st.destFree));
  const chips = $("#destChips");
  const opts = st.destOptions.map((o) => ({ ...o, on: same(o.path, st.dest) }));
  const custom = !opts.some((o) => o.on);
  const sig2 = JSON.stringify([opts.map((o) => [o.key, o.on]), custom, custom ? st.dest : ""]);
  if (chips.dataset.sig !== sig2) {
    chips.dataset.sig = sig2;
    const iconFor = { downloads: "download", desktop: "monitor", documents: "file-text", videos: "file-video", pictures: "file-image" };
    chips.innerHTML =
      opts.map((o) => `<button class="chip" data-path="${esc(o.path)}" aria-pressed="${o.on}">${ic(iconFor[o.key] || "folder")}${esc(o.label)}</button>`).join("") +
      (custom ? `<button class="chip" aria-pressed="true" data-path="${esc(st.dest)}">${ic("folder")}${esc(baseName(st.dest))}</button>` : "") +
      `<button class="chip" id="chipOther">${ic("folder-plus")}Otra carpeta…</button>`;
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
    $("#raBar").style.transform = `scaleX(${live.total ? live.done / live.total : 0})`;
    setText($("#raFile"), `${live.current ? live.current + " · " : ""}${fmtBytes(live.done)} de ${fmtBytes(live.total)}`);
    setText($("#raSpeed"), live.speed > 0 ? `${fmtBytes(live.speed)}/s · faltan ${fmtEta(live.eta)}` : "");
  }
  const rx = all.filter((t) => t !== live);
  reconcile(list, rx, (t) => t.id, makeTransferRow, updateTransferRow);
  let none = $("#rxNone");
  if (!rx.length && !none) {
    none = document.createElement("li"); none.id = "rxNone"; none.className = "none";
    none.textContent = "Todavía no has recibido nada en esta sesión.";
    list.append(none);
  } else if (rx.length && none) none.remove();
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
  setHidden($("#inMore"), st.incoming.length < 2);
  setText($("#inMore"), `Hay ${st.incoming.length - 1} solicitud(es) más esperando.`);
  if (shownIncoming !== inc.id) { shownIncoming = inc.id; $("#inYes").focus(); }
}

/* ---- ajustes ---- */
function renderSettings() {
  if (!$("#ovSettings").hidden) {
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
    const sh = ig.share || {};
    setHidden($("#shareBox"), !sh.supported);
    setHidden($("#shareOff"), !!sh.registered);
    setHidden($("#shareOn"), !sh.registered);
    $("#shareInstall").disabled = !!sh.busy;
    $("#shareRemove").disabled = !!sh.busy;
    setText($("#shareInstall"), sh.busy ? "Un momento…" : "Activar en Compartir");
    if (sh.registered) setHidden($("#shareDev"), true);
    const dev = st.device;
    $("#setAbout").innerHTML =
      `Pásalo ${esc(st.version)}<br>` +
      `Dirección local: <span class="mono">${esc(dev.ips.join(", ") || "sin red")}</span> · puerto <span class="mono">${dev.port}</span><br>` +
      (r.state === "connected" && r.ip ? `Dirección por Internet: <span class="mono">${esc(r.ip)}</span><br>` : "") +
      `Búsqueda automática: ${st.discoveryOk ? "activa" : "no disponible"}<br>` +
      `Datos: <span class="mono">${esc(st.dataDir)}</span>`;
  }
}
function openSettings() {
  setHidden($("#ovSettings"), false);
  act("integration", { action: "share-refresh" });
  $("#setName").value = st.device.name;
  renderSettings();
}
function closeSettings() { setHidden($("#ovSettings"), true); }

/* ------------------------------------------------------------ eventos */
async function pick(kind) {
  const r = await act("files/pick", { kind });
  if (r && !r.canceled && r.added === 0 && kind === "folder") toast("Esa carpeta ya estaba en la lista.", "info");
}
function bind() {
  $("#brand").onclick = () => go("home");
  $$("[data-back]").forEach((b) => (b.onclick = () => go("home")));
  $("#btnSettings").onclick = openSettings;
  $("#setClose").onclick = closeSettings;
  $("#ovSettings").addEventListener("mousedown", (e) => { if (e.target.id === "ovSettings") closeSettings(); });

  $("#goSend").onclick = () => { go("send"); if (!st.selection.length) pick("files"); };
  $("#goRecv").onclick = () => go("receive");

  $("#pickFiles").onclick = () => pick("files");
  $("#pickFolder").onclick = () => pick("folder");
  $("#addFiles").onclick = () => pick("files");
  $("#addFolder").onclick = () => pick("folder");
  $("#clearFiles").onclick = () => act("files/clear");
  $("#sendItems").addEventListener("click", (e) => {
    const x = e.target.closest(".x-btn");
    if (x) act("files/remove", { id: x.closest(".row").dataset.id });
  });

  // Acciones delegadas para barras de conexión por Internet y copiar IP
  document.addEventListener("click", (e) => {
    const remBtn = e.target.closest("[data-rem]");
    if (remBtn) { act("remote", { action: remBtn.dataset.rem }); return; }
    const copyBtn = e.target.closest("[data-copy]");
    if (copyBtn) { copyText(copyBtn.dataset.copy, "Dirección copiada."); return; }
    if (e.target.closest("[data-open-settings]")) { openSettings(); }
  });

  const manual = async () => {
    const v = $("#manualAddr").value.trim();
    if (!v) { toast("Escribe la dirección del otro equipo.", "info"); return; }
    $("#manualGo").disabled = true;
    const r = await act("manual", { addr: v });
    $("#manualGo").disabled = false;
    if (r) { toast("Equipo encontrado.", "ok"); $("#manualAddr").value = ""; }
  };
  $("#manualGo").onclick = manual;
  $("#manualAddr").addEventListener("keydown", (e) => { if (e.key === "Enter") manual(); });

  // panel de progreso del envío
  const curId = () => $("#tpSend").dataset.id;
  $("#tpCancel").onclick = () => act("transfer/cancel", { id: curId() });
  $("#tpClose").onclick = () => dismissed.add(curId()) && render();
  $("#tpMore").onclick = () => { dismissed.add(curId()); render(); };
  $("#tpFinish").onclick = async () => { dismissed.add(curId()); await act("files/clear"); go("home"); };
  $("#tpRetry").onclick = async () => {
    const id = curId(), dev = sentTo[id];
    if (!dev || !st.devices.some((d) => d.id === dev)) { dismissed.add(id); render(); toast("Ese equipo ya no aparece. Elígelo de nuevo en la lista.", "info"); return; }
    dismissed.add(id);
    sendTo(dev);
  };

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
  $("#raCancel").onclick = () => act("transfer/cancel", { id: $("#rxActive").dataset.id });
  bindTransferList($("#rxList"));
  bindTransferList($("#recentList"));
  $("#clearRecent").onclick = () => st.transfers.filter((t) => !isBusyStatus(t.status)).forEach((t) => act("transfer/remove", { id: t.id }));

  // solicitud entrante
  const respond = (accept) => { const id = $("#ovIncoming").dataset.id; if (id) act("incoming/respond", { id, accept }); };
  $("#inYes").onclick = () => respond(true);
  $("#inNo").onclick = () => respond(false);
  $("#inChange").onclick = () => act("dest/pick");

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

  // ajustes
  const saveName = async () => { const r = await act("settings", { name: $("#setName").value }); if (r) toast("Nombre guardado.", "ok"); };
  $("#setNameSave").onclick = saveName;
  $("#setName").addEventListener("keydown", (e) => { if (e.key === "Enter") saveName(); });
  const install = async (btn) => {
    btn.disabled = true;
    const r = await act("integration", { action: "install" });
    btn.disabled = false;
    if (r) toast("Listo. Ya aparece en el clic derecho y en el menú Inicio.", "ok", 6000);
  };
  $("#installNow").onclick = (e) => install(e.currentTarget);
  $("#setInstall").onclick = (e) => install(e.currentTarget);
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
  $("#setUninstall").onclick = async () => { if (await act("integration", { action: "uninstall" })) toast("Se quitó la integración con Windows.", "ok"); };

  // teclado
  document.addEventListener("keydown", (e) => {
    if (!$("#ovIncoming").hidden) {
      if (e.key === "Escape") { e.preventDefault(); respond(false); }
      return;
    }
    if (e.key === "Escape") {
      if (!$("#ovSettings").hidden) closeSettings();
      else if (view !== "home" && !(e.target instanceof HTMLInputElement)) go("home");
    }
  });

  // no dejar que arrastrar un archivo cambie la página
  window.addEventListener("dragover", (e) => e.preventDefault());
  window.addEventListener("drop", (e) => {
    e.preventDefault();
    if (e.dataTransfer && e.dataTransfer.files.length) toast("Arrastrar aún no funciona: usa «Archivos» o clic derecho → Enviar con Pásalo.", "info", 5500);
  });
  window.addEventListener("contextmenu", (e) => { if (!(e.target instanceof HTMLInputElement)) e.preventDefault(); });
}

bind();
showView();
connect();
// refresco ligero para "hace un momento…" y para quitar equipos que desaparecen
setInterval(() => { if (st) render(); }, 5000);
