"use strict";
/* Pásalo — conexión directa entre dos teléfonos (WebRTC).
   No hay servidor de por medio: los datos van de un teléfono al otro por la red
   local. Para conectarse, los teléfonos solo se intercambian un texto corto (la
   "señal"): por el computador de Pásalo, o con un código QR / copiando y pegando. */
(function (global) {
  const CHUNK_MAX = 65536; // tamaño máximo de cada trozo enviado
  const HIGH = 4 << 20; // si hay más que esto esperando salir, se pausa el envío
  const LOW = 1 << 20; // y se sigue cuando baja de esto
  const READ_SLICE = 1 << 20; // cuánto se lee del archivo de una vez
  const COMPACT_AT = 32 << 20; // al recibir, se junta en un Blob cada tanto para no llenar la memoria
  const ICE_WAIT = 3500;

  // Los navegadores esconden la dirección del teléfono detrás de un nombre «xxxx.local» (mDNS) y el otro teléfono
  // tiene que resolverlo; en muchas redes eso falla. Si se conoce la dirección real (el computador la ve al conectarse),
  // se pone en su lugar y la conexión no depende de mDNS.
  function revealHost(sdp, ip) {
    if (!ip || !/^\d{1,3}(\.\d{1,3}){3}$/.test(ip)) return sdp;
    return sdp.replace(/^(a=candidate:\S+ \d+ \S+ \d+ )[0-9a-fA-F-]+\.local( \d+ typ host.*)$/gm, "$1" + ip + "$2");
  }

  /* ------------------------------------------------------------ señales */
  const enc = new TextEncoder();
  const dec = new TextDecoder();

  function b64urlEncode(bytes) {
    let s = "";
    for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
    return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }
  function b64urlDecode(str) {
    const s = atob(str.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((str.length + 3) % 4));
    const out = new Uint8Array(s.length);
    for (let i = 0; i < s.length; i++) out[i] = s.charCodeAt(i);
    return out;
  }
  async function pipe(bytes, stream) {
    const out = new Response(new Blob([bytes]).stream().pipeThrough(stream));
    return new Uint8Array(await out.arrayBuffer());
  }
  const canCompress = typeof CompressionStream === "function" && typeof DecompressionStream === "function";

  // encodeSignal convierte la descripción de la conexión en un texto corto (cabe en un QR).
  async function encodeSignal(desc) {
    const raw = enc.encode(JSON.stringify({ t: desc.type, s: desc.sdp }));
    if (canCompress) {
      try { return "PS1." + b64urlEncode(await pipe(raw, new CompressionStream("deflate-raw"))); } catch { /* sigue sin comprimir */ }
    }
    return "PS0." + b64urlEncode(raw);
  }
  async function decodeSignal(text) {
    const t = String(text || "").replace(/\s+/g, "");
    const m = /^PS([01])\.([A-Za-z0-9_-]+)$/.exec(t);
    if (!m) throw new Error("Ese código no es de Pásalo.");
    let raw = b64urlDecode(m[2]);
    if (m[1] === "1") {
      if (!canCompress) throw new Error("Este navegador es muy viejo para leer ese código.");
      raw = await pipe(raw, new DecompressionStream("deflate-raw"));
    }
    const j = JSON.parse(dec.decode(raw));
    if ((j.t !== "offer" && j.t !== "answer") || typeof j.s !== "string") throw new Error("Ese código no es de Pásalo.");
    return { type: j.t, sdp: j.s };
  }

  /* ------------------------------------------------------------ conexión */
  const uid = () => Math.random().toString(16).slice(2, 10);
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

  class Link {
    // opts: { name, hostIP, onstate(state), onhello(name), onincoming(offer, accept, reject), onprogress(p), onfile(f), ondone(info), onerror(msg) }
    constructor(opts) {
      this.o = opts || {};
      this.pc = new RTCPeerConnection({ iceServers: [] }); // solo red local: nada sale a internet
      this.dc = null;
      this.state = "new"; // new | connecting | open | closed | failed
      this.peerName = "";
      this.tx = null; // envío en curso
      this.rx = null; // recepción en curso
      this.pc.onconnectionstatechange = () => {
        const s = this.pc.connectionState;
        if (s === "failed") this._set("failed");
        else if (s === "closed" || s === "disconnected") { if (this.state !== "failed") this._set("closed"); }
      };
    }

    _set(state) {
      if (this.state === state) return;
      this.state = state;
      if ((state === "closed" || state === "failed") && (this.tx || this.rx)) this._abort("Se cortó la conexión con el otro teléfono.");
      this.o.onstate && this.o.onstate(state);
    }

    _wire(dc) {
      this.dc = dc;
      dc.binaryType = "arraybuffer";
      dc.bufferedAmountLowThreshold = LOW;
      dc.onopen = () => {
        const max = (this.pc.sctp && this.pc.sctp.maxMessageSize) || 16384;
        this.chunk = Math.max(1024, Math.min(CHUNK_MAX, max));
        this._set("open");
        this._ctl({ t: "hello", name: this.o.name || "Teléfono" });
      };
      dc.onclose = () => this._set("closed");
      dc.onerror = () => {};
      dc.onmessage = (ev) => this._onMessage(ev);
      if (dc.readyState === "open") dc.onopen(); // el canal puede llegar ya abierto
    }

    // Espera a que el teléfono termine de reunir sus direcciones (se manda todo junto, sin ir mandando de a una).
    _ice() {
      return new Promise((resolve) => {
        if (this.pc.iceGatheringState === "complete") return resolve();
        const done = () => { clearTimeout(t); this.pc.removeEventListener("icegatheringstatechange", chk); resolve(); };
        const chk = () => { if (this.pc.iceGatheringState === "complete") done(); };
        const t = setTimeout(done, ICE_WAIT);
        this.pc.addEventListener("icegatheringstatechange", chk);
      });
    }

    // El que empieza: crea la señal de oferta.
    async createOffer() {
      this._set("connecting");
      this._wire(this.pc.createDataChannel("pasalo", { ordered: true }));
      await this.pc.setLocalDescription(await this.pc.createOffer());
      await this._ice();
      return this._localSignal();
    }
    // El que se une: recibe la oferta y devuelve la señal de respuesta.
    async acceptOffer(signal) {
      const d = await decodeSignal(signal);
      if (d.type !== "offer") throw new Error("Ese es un código de respuesta; aquí hace falta el del otro teléfono al empezar.");
      this._set("connecting");
      this.pc.ondatachannel = (e) => this._wire(e.channel);
      await this.pc.setRemoteDescription({ type: "offer", sdp: d.sdp });
      await this.pc.setLocalDescription(await this.pc.createAnswer());
      await this._ice();
      return this._localSignal();
    }
    _localSignal() {
      const d = this.pc.localDescription;
      return encodeSignal({ type: d.type, sdp: revealHost(d.sdp, this.o.hostIP) });
    }
    // El que empezó: recibe la respuesta y la conexión se completa sola.
    async acceptAnswer(signal) {
      const d = await decodeSignal(signal);
      if (d.type !== "answer") throw new Error("Ese es un código de oferta; aquí hace falta el de respuesta.");
      await this.pc.setRemoteDescription({ type: "answer", sdp: d.sdp });
    }

    close() {
      try { this.dc && this.dc.close(); } catch { /* ya cerrado */ }
      try { this.pc.close(); } catch { /* ya cerrado */ }
      this._set("closed");
    }

    _ctl(obj) {
      try { this.dc.send(JSON.stringify(obj)); } catch { /* el canal ya no está */ }
    }

    /* ---- enviar ---- */
    // files: lista de File. Devuelve una promesa que termina cuando el otro teléfono guardó todo.
    sendFiles(files) {
      if (this.state !== "open") return Promise.reject(new Error("Todavía no hay conexión con el otro teléfono."));
      if (this.tx) return Promise.reject(new Error("Ya hay un envío en curso."));
      const id = uid();
      const total = files.reduce((a, f) => a + f.size, 0);
      return new Promise((resolve, reject) => {
        const tx = (this.tx = { id, files, total, sent: 0, acks: 0, canceled: false, accepted: null, resolve, reject, wake: null });
        this._ctl({ t: "offer", id, files: files.map((f) => ({ name: f.name, size: f.size, type: f.type || "", mtime: f.lastModified || 0 })) });
        tx.onAnswer = (ok) => {
          if (!ok) return this._finishTx(new Error("rechazado"));
          this._pump(tx).catch((e) => this._finishTx(e));
        };
      });
    }

    _finishTx(err, info) {
      const tx = this.tx;
      if (!tx) return;
      this.tx = null;
      if (err) tx.reject(err);
      else tx.resolve(info || { files: tx.files.length, bytes: tx.total });
    }

    async _write(buf) {
      const dc = this.dc;
      while (dc.bufferedAmount > HIGH) {
        if (this.state !== "open") throw new Error("Se cortó la conexión con el otro teléfono.");
        await new Promise((r) => {
          const t = setTimeout(r, 250);
          dc.addEventListener("bufferedamountlow", () => { clearTimeout(t); r(); }, { once: true });
        });
      }
      dc.send(buf);
    }

    async _pump(tx) {
      for (let i = 0; i < tx.files.length; i++) {
        const f = tx.files[i];
        this._ctl({ t: "file", id: tx.id, i });
        for (let off = 0; off < f.size; off += READ_SLICE) {
          const slice = new Uint8Array(await f.slice(off, Math.min(f.size, off + READ_SLICE)).arrayBuffer());
          for (let p = 0; p < slice.length; p += this.chunk) {
            if (tx.canceled) throw new Error("cancelado");
            if (this.state !== "open") throw new Error("Se cortó la conexión con el otro teléfono.");
            const part = slice.subarray(p, Math.min(slice.length, p + this.chunk));
            await this._write(part);
            tx.sent += part.length;
            this.o.onprogress && this.o.onprogress({ dir: "send", name: f.name, i, n: tx.files.length, size: f.size, done: tx.sent, total: tx.total });
          }
        }
        this._ctl({ t: "end", id: tx.id, i });
      }
      this._ctl({ t: "done", id: tx.id });
      // espera a que el otro teléfono confirme que guardó todo
      const until = Date.now() + 60000;
      while (tx.acks < tx.files.length) {
        if (tx.canceled) throw new Error("cancelado");
        if (this.state !== "open") throw new Error("Se cortó la conexión con el otro teléfono.");
        if (Date.now() > until) throw new Error("El otro teléfono no confirmó que recibió todo.");
        await sleep(50);
      }
      this._finishTx(null);
    }

    cancel() {
      if (this.tx) { this._ctl({ t: "cancel", id: this.tx.id }); this.tx.canceled = true; }
      if (this.rx) { this._ctl({ t: "cancel", id: this.rx.id }); this._endRx(); }
    }

    _abort(msg) {
      if (this.tx) this._finishTx(new Error(msg));
      if (this.rx) { this._endRx(); this.o.onerror && this.o.onerror(msg); }
    }

    /* ---- recibir ---- */
    _endRx() {
      this.rx = null;
    }

    _onMessage(ev) {
      if (typeof ev.data !== "string") return this._onChunk(ev.data);
      let m;
      try { m = JSON.parse(ev.data); } catch { return; }
      switch (m.t) {
        case "hello":
          this.peerName = String(m.name || "Teléfono").slice(0, 40);
          this.o.onhello && this.o.onhello(this.peerName);
          break;
        case "offer": {
          if (this.rx) return this._ctl({ t: "reject", id: m.id, why: "busy" });
          const files = (m.files || []).map((f) => ({ name: String(f.name || "archivo"), size: Number(f.size) || 0, type: String(f.type || ""), mtime: Number(f.mtime) || 0 }));
          const total = files.reduce((a, f) => a + f.size, 0);
          const rx = (this.rx = { id: m.id, files, total, got: 0, i: -1, parts: [], partBytes: 0, fileBytes: 0, pending: true });
          const accept = () => { rx.pending = false; this._ctl({ t: "accept", id: m.id }); };
          const reject = () => { this._ctl({ t: "reject", id: m.id }); this._endRx(); };
          this.o.onincoming && this.o.onincoming({ from: this.peerName, files, total }, accept, reject);
          break;
        }
        case "accept": if (this.tx && this.tx.id === m.id) this.tx.onAnswer(true); break;
        case "reject": if (this.tx && this.tx.id === m.id) this.tx.onAnswer(false); break;
        case "file": {
          const rx = this.rx;
          if (!rx || rx.id !== m.id || rx.pending) return;
          rx.i = m.i; rx.parts = []; rx.partBytes = 0; rx.fileBytes = 0;
          break;
        }
        case "end": {
          const rx = this.rx;
          if (!rx || rx.id !== m.id || rx.i !== m.i) return;
          const f = rx.files[m.i];
          if (rx.fileBytes !== f.size) { this._ctl({ t: "cancel", id: rx.id }); this._endRx(); this.o.onerror && this.o.onerror("Llegó incompleto: " + f.name); return; }
          const blob = new Blob(rx.parts, { type: f.type || "application/octet-stream" });
          rx.parts = [];
          rx.saved = (rx.saved || 0) + 1;
          this.o.onfile && this.o.onfile({ name: f.name, size: f.size, type: f.type, blob, url: URL.createObjectURL(blob), i: m.i, n: rx.files.length });
          this._ctl({ t: "ack", id: rx.id, i: m.i });
          if (rx.saved === rx.files.length) { const info = { files: rx.files.length, bytes: rx.total, from: this.peerName }; this._endRx(); this.o.ondone && this.o.ondone(info); }
          break;
        }
        case "ack": if (this.tx && this.tx.id === m.id) this.tx.acks++; break;
        case "cancel":
          if (this.tx && this.tx.id === m.id) { this.tx.canceled = true; this._finishTx(new Error("El otro teléfono canceló.")); }
          if (this.rx && this.rx.id === m.id) { this._endRx(); this.o.onerror && this.o.onerror("El otro teléfono canceló."); }
          break;
      }
    }

    _onChunk(buf) {
      const rx = this.rx;
      if (!rx || rx.pending || rx.i < 0) return;
      rx.parts.push(buf);
      rx.partBytes += buf.byteLength;
      rx.fileBytes += buf.byteLength;
      rx.got += buf.byteLength;
      if (rx.partBytes >= COMPACT_AT) { rx.parts = [new Blob(rx.parts)]; rx.partBytes = 0; }
      const f = rx.files[rx.i];
      this.o.onprogress && this.o.onprogress({ dir: "recv", name: f.name, i: rx.i, n: rx.files.length, size: f.size, done: rx.got, total: rx.total });
    }
  }

  global.PasaloP2P = { Link, encodeSignal, decodeSignal, canCompress, revealHost };
})(window);
