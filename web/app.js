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
  return Math.floor(s / 3600) + " h " + Math.round((s % 3600) / 60) + " min";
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
  if (view === "send") { act("scan", { on: false }); if (st && st.phone.share) act("phone/share", { on: false }); const d = $("#phoneSend"); if (d) d.open = false; }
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
    if (st.openMode === "send") go("send");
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
function updateTransferRow(li, t) {
  const send = t.dir === "send";
  const busy = t.status === "preparing" || t.status === "waiting" || t.status === "active";
  li.classList.toggle("busy", busy);
  li.classList.toggle("is-recv", !send);
  li.dataset.id = t.id;
  const fi = $(".fi", li);
  fi.className = "fi " + (send ? "up" : "down");
  if (fi.dataset.dir !== t.dir) { fi.dataset.dir = t.dir; fi.innerHTML = ic(send ? "arrow-up-right" : "arrow-down-to-line"); }
  const peer = t.peer || "otro equipo";
  const titles = {
    send: { preparing: "Preparando envío a " + peer, waiting: "Esperando a " + peer, active: "Enviando a " + peer, done: "Enviado a " + peer, error: "No se pudo enviar a " + peer, rejected: peer + " rechazó el envío", canceled: "Envío a " + peer + " cancelado" },
    recv: { active: "Recibiendo de " + peer, done: "Recibido de " + peer, error: "No se pudo recibir de " + peer, canceled: "Recepción de " + peer + " cancelada" },
  };
  setText($(".name", li), (titles[send ? "send" : "recv"][t.status]) || peer);

  let meta;
  if (t.status === "active" && t.note) meta = t.note;
  else if (t.status === "active" && t.current) meta = t.current;
  else if (t.status === "waiting") meta = "Esperando que acepten en el otro equipo";
  else if ((t.status === "error" || t.status === "canceled" || t.status === "rejected") && t.err) meta = t.err;
  else meta = [t.files ? plural(t.files, "archivo", "archivos") : "", t.total ? fmtBytes(t.total) : "", t.skipped ? plural(t.skipped, "omitido", "omitidos") : "", ago(t.ended || t.started)].filter(Boolean).join(" · ");
  setText($(".meta", li), meta);

  const pill = $(".pill", li);
  const pct = t.total ? Math.min(100, Math.floor((t.done / t.total) * 100)) : 0;
  const P = {
    preparing: ["busy", "Preparando"], waiting: ["busy", "Esperando"], active: ["busy", pct + "%"],
    done: ["ok", "Listo"], error: ["bad", "Falló"], rejected: ["bad", "Rechazado"], canceled: ["warn", "Cancelado"],
  }[t.status] || ["busy", t.status];
  pill.className = "pill " + P[0];
  setText(pill, P[1]);

  setHidden($(".act-open", li), !(t.dir === "recv" && t.status === "done" && t.canReveal));
  setHidden($(".act-rm", li), busy);
  if (busy) {
    const indet = t.status !== "active" || !t.total;
    $(".progress", li).classList.toggle("indet", indet);
    $(".bar", li).style.transform = indet ? "" : `scaleX(${t.done / t.total})`;
    setText($(".l", li), t.status === "active" ? `${fmtBytes(t.done)} de ${fmtBytes(t.total)}` : "");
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
  $("#clearRecent").disabled = !items.some((t) => !["preparing", "waiting", "active"].includes(t.status));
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
  b.innerHTML = `<span class="fi">${ic("laptop")}</span><div class="grow" style="flex:1;min-width:0"><div class="name" style="font-weight:700"></div><div class="meta mono faint"></div><div class="why"></div></div>
    <span class="go"></span>`;
  b.addEventListener("click", () => sendTo(b.dataset.id));
  return b;
}
function updateDevice(b, d) {
  b.dataset.id = d.id;
  const tag = d.via === "ip" ? "por IP" : d.via === "scan" ? "búsqueda a fondo" : "";
  const nameEl = $(".name", b);
  const sig = d.name + "|" + tag;
  if (nameEl.dataset.sig !== sig) {
    nameEl.dataset.sig = sig;
    nameEl.textContent = d.name;
    if (tag) { const t = document.createElement("span"); t.className = "tag-manual"; t.textContent = tag; nameEl.append(t); }
  }
  setText($(".meta", b), d.addr);
  const blocked = d.reach === "blocked";
  b.classList.toggle("is-blocked", blocked);
  const why = $(".why", b);
  setHidden(why, !blocked);
  setText(why, blocked ? d.reachWhy || "No se puede entrar a este equipo." : "");
  const go = $(".go", b);
  const label = blocked ? "Probar" : "Enviar";
  if (go.dataset.l !== label) { go.dataset.l = label; go.innerHTML = label + " " + ic("arrow-right"); }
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
  const deep = $("#deepGo");
  deep.disabled = st.deepScan;
  setText($("#deepLabel"), st.deepScan ? "Buscando a fondo…" : "Buscar a fondo");
  setHidden($("#deepHint"), st.devices.length > 0);
  renderPhoneBox($("#phoneSendBox"), "send");
  renderNetTools($("#netToolsSend"));
  const line = $("#scanLine");
  if (!st.discoveryOk) {
    line.innerHTML = "Búsqueda automática no disponible";
    line.title = "Otro programa usa el puerto de búsqueda. Conecta con la dirección IP.";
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
    active: [`Enviando a ${peer}`, t.note || `${plural(t.filesDone, "archivo enviado", "archivos enviados")} de ${t.files}`],
    done: [`¡Listo! Enviado a ${peer}`, `${plural(t.files, "archivo", "archivos")} · ${fmtBytes(t.total)}` + (t.skipped ? ` · ${plural(t.skipped, "no se pudo leer y se dejó fuera", "no se pudieron leer y se dejaron fuera")}` : "")],
    error: ["No se pudo enviar", t.err],
    rejected: [`${peer} rechazó el envío`, "Puedes intentarlo de nuevo cuando quieras."],
    canceled: ["Envío cancelado", t.err || ""],
  }[t.status] || ["", ""];
  setText($("#tpTitle"), T[0]);
  setText($("#tpSub"), T[1]);
  const indet = t.status === "preparing" || t.status === "waiting" || (t.status === "active" && !t.total);
  $("#tpProg").classList.toggle("indet", indet);
  $("#tpBar").style.transform = indet ? "" : `scaleX(${t.status === "done" ? 1 : t.done / t.total})`;
  setText($("#tpPct"), t.status === "active" ? pct + "%" : t.status === "done" ? "100%" : "");
  setText($("#tpSpeed"), t.status === "active" && t.speed > 0 ? `${fmtBytes(t.speed)}/s · faltan ${fmtEta(t.eta)}` : t.status === "active" ? `${fmtBytes(t.done)} de ${fmtBytes(t.total)}` : "");
  setText($("#tpFile"), t.current || "");
}

/* ---- recibir ---- */
function renderReceive() {
  const fw = st.firewall;
  const bad = fw.supported && (fw.status === "missing" || fw.status === "blocked");
  setHidden($("#fwBanner"), !bad);
  if (bad) {
    setText($("#fwTitle"), fw.status === "blocked" ? "Windows está bloqueando a Pásalo" : "Falta darle permiso a Pásalo en Windows");
    setText($("#fwText"), fw.status === "blocked"
      ? "Hay una regla del Firewall que lo bloquea (pasa cuando se pulsa «Cancelar» en el aviso de Windows). Mientras siga así, los otros equipos no pueden enviarte nada."
      : "Para que otros equipos te envíen archivos, Windows tiene que dar permiso a Pásalo. Se hace una sola vez.");
    $("#fwFix").disabled = fw.busy;
    setText($("#fwFix"), fw.busy ? "Esperando permiso…" : "Arreglar conexión");
  }
  renderPhoneBox($("#phoneRecvBox"), "recv");
  renderNetTools($("#netToolsRecv"));
  const on = st.receiving;
  setText($("#rxName"), st.device.name);
  $("#rxRadar").classList.toggle("paused", !on);
  setText($("#rxTitle"), on ? "Listo para recibir" : "Recibir en pausa");
  setText($("#rxToggle"), on ? "Dejar de recibir" : "Volver a recibir");
  $("#rxToggle").className = "btn " + (on ? "btn-ghost" : "btn-coral");
  const ips = $("#rxIps");
  const labels = st.device.ips.map((ip) => (st.device.port === 47625 ? ip : `${ip}:${st.device.port}`));
  const sig = labels.join("|");
  if (ips.dataset.sig !== sig) {
    ips.dataset.sig = sig;
    ips.innerHTML = labels.length
      ? labels.map((l) => `<span class="chip-ip mono" title="Dirección de este equipo en la red">${esc(l)}</span>`).join("")
      : '<span class="faint">Sin conexión a una red</span>';
  }
  setText($("#destPath"), st.dest);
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

/* ---- teléfono (código QR) ---- */
let phoneIdx = 0;
let phonePlain = store.get("pasalo.plain") === "1"; // código sin cifrar (el teléfono abre sin aviso de seguridad)
function renderPhoneBox(box, kind) {
  const ph = st.phone;
  const open = box.parentElement.open;
  if (!open) return; // no se dibuja (ni se pide la imagen) mientras está cerrado
  const plain = phonePlain && ph.httpUrls.length > 0;
  const urls = plain ? ph.httpUrls : ph.urls;
  const fw = st.firewall;
  const fwBad = fw.supported && (fw.status === "missing" || fw.status === "blocked");
  if (phoneIdx >= urls.length) phoneIdx = 0;
  const sig = JSON.stringify([kind, urls, phoneIdx, kind === "send" ? st.selection.length : st.receiving, ph.peers, plain, fwBad]);
  if (box.dataset.sig === sig) return;
  box.dataset.sig = sig;
  if (!urls.length) { box.innerHTML = '<p class="hint">Este equipo no está conectado a ninguna red.</p>'; return; }
  const u = urls[phoneIdx];
  const lead = kind === "send"
    ? (st.selection.length ? "El teléfono podrá bajar lo que elegiste en el paso 1." : "Primero elige en el paso 1 qué quieres enviar.")
    : (st.receiving ? "Desde el teléfono podrás enviar fotos, videos y archivos a este computador." : "Pulsa «Volver a recibir» para que el teléfono pueda enviar.");
  const short = u.replace(/^https?:\/\//, "").replace(/\/m\/.*$/, "");
  box.innerHTML = `
    <div class="phone-grid">
      <img class="qr" alt="Código QR para el teléfono" width="180" height="180" src="/api/qr?u=${encodeURIComponent(u)}&t=${encodeURIComponent(TOKEN)}">
      <div class="phone-steps">
        <p class="lead">${esc(lead)}</p>
        ${fwBad ? `<div class="warn-box" style="margin:8px 0"><b>Windows puede estar bloqueando al teléfono.</b> Si no abre, <button class="link-btn" data-act="fw">toca aquí para arreglar la conexión</button>.</div>` : ""}
        <ol class="steps">
          <li>Conecta el teléfono a la <b>misma red Wi-Fi</b> que este computador (o a la Wi-Fi que crees en «Sin Wi-Fi en común»).</li>
          <li>Abre la cámara y apunta al código.</li>
          ${plain
            ? "<li>Este código va <b>sin cifrar</b>: abre sin avisos, pero otros conectados a esta Wi-Fi podrían espiar. Úsalo solo en una red de confianza.</li>"
            : "<li>Si el navegador dice <i>«La conexión no es privada»</i>, toca <b>Avanzado → Continuar</b>. Es normal: Pásalo usa un certificado propio y nada sale a internet.</li>"}
        </ol>
        <p class="hint">${plain
          ? `<button class="link-btn" data-act="secure">Volver al código seguro (con aviso)</button>`
          : (ph.httpUrls.length ? `¿Al teléfono le sale un aviso rojo y no te deja seguir? <button class="link-btn" data-act="plain">Usar el código sin aviso</button>` : "")}
          · <button class="link-btn" data-act="rotate" title="Los iconos que hayas guardado en teléfonos dejarán de servir">Cambiar la clave</button></p>
        <p class="hint">${ph.peers.length
          ? `Teléfonos conectados ahora: <b>${ph.peers.map(esc).join("</b>, <b>")}</b>. Entre ellos también pueden pasarse archivos.`
          : "Si dos teléfonos abren este código, también pueden pasarse archivos entre ellos (directo, o por este computador si hace falta)."}</p>
        ${urls.length > 1 ? `<p class="hint">Si no abre, prueba con otra dirección:</p><div class="ips">${urls.map((x, i) => `<button class="chip" data-i="${i}" aria-pressed="${i === phoneIdx}">${esc(x.replace("https://", "").replace(/\/m\/.*$/, ""))}</button>`).join("")}</div>` : `<p class="hint">Dirección: <span class="mono">${esc(short)}</span></p>`}
      </div>
    </div>`;
}
function bindPhone() {
  $$(".phone-box").forEach((box) => box.addEventListener("click", (e) => {
    const c = e.target.closest(".chip[data-i]");
    if (c) { phoneIdx = +c.dataset.i; render(); return; }
    const b = e.target.closest("[data-act]");
    if (!b) return;
    const act = b.dataset.act;
    if (act === "plain" || act === "secure") { phonePlain = act === "plain"; store.set("pasalo.plain", phonePlain ? "1" : "0"); phoneIdx = 0; render(); }
    else if (act === "fw") fixFirewall(b);
    else if (act === "rotate" && confirm("Se cambia la clave del código. Los iconos o marcadores que hayas guardado en teléfonos dejarán de servir. ¿Continuar?")) { act2("phone/rotate"); }
  }));
  $("#phoneSend").addEventListener("toggle", (e) => {
    act("phone/share", { on: e.currentTarget.open });
    $("#phoneSendBox").dataset.sig = "";
    render();
  });
  $("#phoneRecv").addEventListener("toggle", () => { $("#phoneRecvBox").dataset.sig = ""; render(); });
  for (const id of ["#netRecv", "#noSameNet"]) $(id).addEventListener("toggle", () => { $("#netToolsRecv").dataset.sig = ""; $("#netToolsSend").dataset.sig = ""; render(); });
  document.addEventListener("click", async (e) => {
    const b = e.target.closest("[data-net]");
    if (!b) return;
    const [kind, what] = b.dataset.net.split("-");
    if (kind === "hs") {
      if (what === "start") toast("Creando la Wi-Fi… puede tardar unos segundos.", "info", 6000);
      const r = await act("hotspot", { action: what });
      if (r && what === "start") toast("Listo: tu Wi-Fi está prendida.", "ok");
    } else if (kind === "bt") {
      const r = await act("bluetooth", { action: what });
      if (r && what !== "settings") toast("Se abrió el asistente de Bluetooth de Windows. Elige ahí el teléfono y los archivos.", "info", 7000);
    }
  });
}

const act2 = (path, body) => act(path, body || {});

/* ---- Sin Wi-Fi en común: Wi-Fi propia, Bluetooth, cable ---- */
function renderNetTools(box) {
  if (!box.parentElement.open) return;
  const h = st.hotspot;
  const sig = JSON.stringify([h, st.bluetooth, st.phone.urls, st.phone.httpUrls, phonePlain]);
  if (box.dataset.sig === sig) return;
  box.dataset.sig = sig;
  const qr = (text, alt) => `<img class="qr" alt="${esc(alt)}" width="150" height="150" src="/api/qr?u=${encodeURIComponent(text)}&t=${encodeURIComponent(TOKEN)}">`;
  let html = "";
  if (h.supported) {
    if (h.on) {
      const list = phonePlain && st.phone.httpUrls.length ? st.phone.httpUrls : st.phone.urls;
      const url = list.find((u) => u.includes("192.168.137.")) || list[0];
      html += `<div class="net-block"><h4><svg class="ic"><use href="icons.svg#i-wifi"/></svg>Tu Wi-Fi está prendida</h4>
        <p class="muted">Nombre: <b class="mono">${esc(h.ssid)}</b> · Clave: <b class="mono">${esc(h.pass)}</b></p>
        <div class="phone-grid">
          <div><div class="cap">1. Conecta el teléfono</div>${qr(h.wifiQr, "Código para entrar a la Wi-Fi")}</div>
          ${url ? `<div><div class="cap">2. Abre Pásalo</div>${qr(url, "Código de Pásalo")}</div>` : ""}
          <div class="phone-steps"><ol class="steps"><li>En el otro equipo abre la cámara y apunta al primer código (o busca esa red Wi-Fi y escribe la clave).</li><li>Cuando se conecte, apunta al segundo código (si es otro computador con Pásalo, aparece solo en «Enviar»).</li></ol>
          <p class="hint">Apágala cuando termines.</p></div>
        </div>
        <button class="btn btn-ghost btn-sm" data-net="hs-stop">Apagar mi Wi-Fi</button></div>`;
    } else {
      html += `<div class="net-block"><h4><svg class="ic"><use href="icons.svg#i-wifi"/></svg>Crear mi propia Wi-Fi</h4>
        <p class="muted">Como ShareIt: este computador crea una red y el otro equipo (teléfono o computador) se conecta a ella. No hace falta que haya router ni que estén en la misma red.</p>
        <button class="btn btn-primary btn-sm" data-net="hs-start" ${h.busy ? "disabled" : ""}>${h.busy ? "Creando…" : "Crear Wi-Fi"}</button>
        <p class="hint">Windows pide tener alguna conexión (Wi-Fi o cable) para poder compartirla; si no, actívala a mano en Configuración → Red e Internet → Zona con cobertura inalámbrica móvil. Si tu compañero ya tiene su Wi-Fi o zona Wi-Fi del teléfono, solo conéctate a esa.</p></div>`;
    }
  }
  if (st.bluetooth) {
    html += `<div class="net-block"><h4><svg class="ic"><use href="icons.svg#i-send"/></svg>Por Bluetooth (sin Wi-Fi)</h4>
      <p class="muted">Abre el asistente de Bluetooth de Windows. Primero hay que <b>emparejar</b> el teléfono. Es muy lento (unos 100 a 300 KB por segundo): sirve para fotos y documentos, no para películas. En iPhone no funciona con Windows.</p>
      <div class="line" style="display:flex;gap:8px;flex-wrap:wrap">
        <button class="btn btn-ghost btn-sm" data-net="bt-settings">Emparejar</button>
        <button class="btn btn-ghost btn-sm" data-net="bt-send">Enviar por Bluetooth</button>
        <button class="btn btn-ghost btn-sm" data-net="bt-receive">Recibir por Bluetooth</button></div></div>`;
  }
  html += `<div class="net-block"><h4><svg class="ic"><use href="icons.svg#i-wifi-off"/></svg>Otras formas</h4><ol class="steps">
      <li><b>Con cable:</b> un cable de red directo entre los dos computadores. Espera un minuto a que Windows los reconozca; es lo más rápido.</li>
      <li><b>Zona Wi-Fi del teléfono:</b> actívala en el teléfono (Compartir internet) y conecta el computador a esa red. Funciona igual y no gasta datos para pasar archivos entre ustedes.</li>
      <li><b>Dos teléfonos sin computador:</b> uno activa su zona Wi-Fi, el otro se conecta, y abren la página «sin computador» de Pásalo (ver el README).</li></ol></div>`;
  box.innerHTML = html;
}

/* ---- Firewall ---- */
async function fixFirewall(btn) {
  btn.disabled = true;
  toast("Windows va a pedir permiso. Elige «Sí».", "info", 6000);
  const r = await act("firewall/fix");
  btn.disabled = false;
  if (r) toast("Listo: Windows ya deja entrar a Pásalo.", "ok", 6000);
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
    const fw = st.firewall;
    setHidden($("#setNet"), !fw.supported);
    if (fw.supported) {
      const okFw = fw.status === "ok";
      setHidden($("#fwOkLine"), !okFw);
      setHidden($("#fwBadLine"), okFw);
      if (!okFw) {
        const T = {
          blocked: ["Windows está bloqueando a Pásalo. ", "Hay una regla que lo bloquea. Pulsa «Arreglar conexión» para quitarla y dar permiso."],
          missing: ["Falta el permiso del Firewall. ", "Pulsa «Arreglar conexión» (se hace una sola vez)."],
        }[fw.status] || ["No pude revisar el Firewall. ", "Si otros equipos no logran enviarte archivos, pulsa «Arreglar conexión»."];
        setText($("#fwBadTitle"), T[0]);
        setText($("#fwBadText"), T[1]);
      }
      $("#setFwFix").disabled = fw.busy;
      setText($("#setFwFix").lastChild, fw.busy ? "Esperando permiso…" : okFw ? "Volver a aplicar el permiso" : "Arreglar conexión");
    }
    const dev = st.device;
    $("#setAbout").innerHTML =
      `Pásalo ${esc(st.version)}<br>` +
      `Dirección: <span class="mono">${esc(dev.ips.join(", ") || "sin red")}</span> · puerto <span class="mono">${dev.port}</span><br>` +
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
  if (r && r.added === 0 && kind === "folder") toast("Esa carpeta ya estaba en la lista.", "info");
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
  $("#clearRecent").onclick = () => st.transfers.filter((t) => !["preparing", "waiting", "active"].includes(t.status)).forEach((t) => act("transfer/remove", { id: t.id }));

  // solicitud entrante
  const respond = (accept) => { const id = $("#ovIncoming").dataset.id; if (id) act("incoming/respond", { id, accept }); };
  $("#inYes").onclick = () => respond(true);
  $("#inNo").onclick = () => respond(false);
  $("#inChange").onclick = () => act("dest/pick");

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

  // conexión
  $("#deepGo").onclick = () => act("scan/deep");
  $("#fwFix").onclick = (e) => fixFirewall(e.currentTarget);
  $("#setFwFix").onclick = (e) => fixFirewall(e.currentTarget);
  bindPhone();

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
