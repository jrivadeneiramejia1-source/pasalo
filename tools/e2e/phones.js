const { chromium, devices } = require('playwright');
const fs = require('fs'), crypto = require('crypto');
// Prueba de punta a punta de teléfono ↔ teléfono contra un Pásalo real (con navegadores de verdad).
//   1) PASALO_DATA=/tmp/pasalo-e2e ./pasalo --no-window --data /tmp/pasalo-e2e   (imprime la dirección y el token)
//   2) PASALO_DATA=/tmp/pasalo-e2e node phones.js <token>
// Necesita: npm install  (playwright, jsqr, pngjs) y un Chromium (CHROMIUM=/ruta si no es el de Playwright).
const os = require('os'), nodePath = require('path');
const DATA = process.env.PASALO_DATA || '/tmp/pasalo-e2e';
const TMP = fs0().mkdtempSync(nodePath.join(os.tmpdir(), 'pasalo-e2e-'));
function fs0() { return require('fs'); }
const TA = process.argv[2];
const hdr = { 'X-Pasalo-Token': TA, 'Content-Type': 'application/json' };
const api = (p, b) => fetch('http://127.0.0.1:47611/api/' + p, b ? { method: 'POST', headers: hdr, body: JSON.stringify(b) } : { headers: hdr }).then(r => r.json());
const sha = (f) => crypto.createHash('sha256').update(fs.readFileSync(f)).digest('hex');
fs.writeFileSync(nodePath.join(TMP, 'big25.bin'), crypto.randomBytes(25_000_000));
fs.writeFileSync(nodePath.join(TMP, 'small.txt'), crypto.randomBytes(777));
const FILES = [nodePath.join(TMP, 'big25.bin'), nodePath.join(TMP, 'small.txt')];
let fails = 0;
const check = (name, ok) => { console.log((ok ? 'OK   ' : 'FALLA'), name); if (!ok) fails++; };

(async () => {
  await api('receive', { on: true });
  await api('settings', { askConfirm: false });
  let st = await api('state');
  // teléfonos de una prueba anterior que aún no salen de la sala confundirían los nombres: se espera a que se vacíe
  for (let i = 0; i < 70 && st.phone.peers.length; i++) { await new Promise(r => setTimeout(r, 1000)); st = await api('state'); }
  const urls = process.env.PASALO_PLAIN ? st.phone.httpUrls : st.phone.urls; // PASALO_PLAIN=1: por HTTP, sin cifrar
  const url = urls[0].replace(/^(https?:\/\/)[^:/]+/, '$1127.0.0.1');
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM || undefined, args: ['--disable-features=WebRtcHideLocalIpsWithMdns'] });
  const mk = async (name, dev, init) => {
    const ctx = await browser.newContext({ ...devices[dev], ignoreHTTPSErrors: true, acceptDownloads: true });
    if (init) await ctx.addInitScript(init);
    await ctx.addInitScript((n) => { try { localStorage.setItem('pasalo.name', n); } catch {} }, name);
    const page = await ctx.newPage();
    page.on('pageerror', e => console.log(name, 'pageerror:', e.message));
    await page.goto(url);
    await page.waitForSelector('#meBtn:not([hidden])');
    return page;
  };
  const hashBlob = (page, sel) => page.evaluate(async (sel) => {
    const a = document.querySelector(sel); const buf = await (await fetch(a.href)).arrayBuffer();
    return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', buf))).map(b => b.toString(16).padStart(2, '0')).join('');
  }, sel);

  // ---------- 1) conexión directa, con el computador solo de sala ----------
  let P1 = await mk('Ana', 'iPhone 13'), P2 = await mk('Luis', 'Pixel 5');
  await P1.waitForSelector('.peer:has-text("Luis")', { timeout: 15000 });
  await P2.waitForSelector('.peer:has-text("Ana")', { timeout: 15000 });
  check('los dos teléfonos se ven en la sala', true);
  let t0 = Date.now();
  const [fc] = await Promise.all([P1.waitForEvent('filechooser'), P1.click('.peer:has-text("Luis")')]);
  await fc.setFiles(FILES);
  await P2.waitForSelector('#ovIn:not([hidden])', { timeout: 20000 });
  check('el receptor ve la pregunta con el nombre del emisor', (await P2.textContent('#inTitle')).includes('Ana'));
  await P2.click('#inYes');
  await P2.waitForSelector('#recvList li:nth-child(2)', { timeout: 60000 });
  const names = await P2.$$eval('#recvList li .nm', e => e.map(x => x.textContent));
  const hs = {};
  for (let i = 0; i < names.length; i++) hs[names[i]] = await hashBlob(P2, `#recvList li:nth-child(${i + 1}) a`);
  check('llegaron los 2 archivos directo, íntegros (SHA-256)', hs['big25.bin'] === sha(FILES[0]) && hs['small.txt'] === sha(FILES[1]));
  await P1.waitForSelector('#xTitle:has-text("Listo")', { timeout: 20000 });
  console.log('     directo:', ((25e6 + 777) / 1e6 / ((Date.now() - t0) / 1000)).toFixed(1), 'MB/s (bucle local)');
  const st1 = await api('state');
  check('por el computador no pasó nada (ni se guardó en su carpeta)', !st1.transfers.some(t => /Ana|Luis/.test(t.peer)));
  await P1.context().close(); await P2.context().close();

  // ---------- 2) por el computador (buzón) ----------
  P1 = await mk('Ana', 'iPhone 13'); P2 = await mk('Luis', 'Pixel 5');
  await P1.waitForSelector('.peer:has-text("Luis")', { timeout: 15000 });
  await P1.check('#viaPc');
  const [fc2] = await Promise.all([P1.waitForEvent('filechooser'), P1.click('.peer:has-text("Luis")')]);
  await fc2.setFiles(FILES);
  await P2.waitForSelector('#ovIn:not([hidden])', { timeout: 30000 });
  check('el aviso dice que llega por el computador', (await P2.textContent('#inSub')).includes('por el computador'));
  await P2.click('#inYes');
  await P2.waitForSelector('#pullList li:nth-child(2)', { timeout: 10000 });
  const [dl] = await Promise.all([P2.waitForEvent('download'), P2.click('#pullList li:nth-child(1) a')]);
  const dlPath = await dl.path();
  const dname = dl.suggestedFilename();
  check('bajó por el computador íntegro: ' + dname, sha(dlPath) === sha(nodePath.join(TMP, dname)));
  const spoolBefore = fs.existsSync(nodePath.join(DATA, 'relay')) ? fs.readdirSync(nodePath.join(DATA, 'relay')).length : 0;
  check('mientras tanto el archivo está en el buzón (no en Descargas)', spoolBefore === 1);
  await P2.click('#pullDone');
  await P1.waitForSelector('#xTitle:has-text("Listo")', { timeout: 15000 });
  check('el emisor se entera de que lo recibieron', (await P1.textContent('#xStatus')).includes('Luis'));
  await sleepMs(300);
  check('al terminar, el buzón queda vacío', fs.readdirSync(nodePath.join(DATA, 'relay')).length === 0);
  await P1.context().close(); await P2.context().close();

  // ---------- 3) si la conexión directa no se puede, pasa sola por el computador ----------
  P1 = await mk('Ana', 'iPhone 13');
  P2 = await mk('Luis', 'Pixel 5', () => { delete window.RTCPeerConnection; delete window.webkitRTCPeerConnection; });
  await P1.waitForSelector('.peer:has-text("Luis")', { timeout: 15000 });
  const [fc3] = await Promise.all([P1.waitForEvent('filechooser'), P1.click('.peer:has-text("Luis")')]);
  await fc3.setFiles([FILES[1]]);
  await P2.waitForSelector('#ovIn:not([hidden])', { timeout: 40000 });
  check('sin WebRTC en el receptor, igual le llega (por el computador)', (await P2.textContent('#inSub')).includes('por el computador'));
  await P2.click('#inNo');
  await P1.waitForSelector('#xTitle:has-text("rechaz")', { timeout: 15000 }).catch(() => {});
  check('si rechaza, el emisor lo sabe', (await P1.textContent('#xTitle')).includes('rechaz') || (await P1.textContent('#xTitle')).includes('Lo rechaz'));
  check('y el buzón queda vacío', fs.readdirSync(nodePath.join(DATA, 'relay')).length === 0);
  await browser.close();
  console.log(fails ? `\n${fails} FALLA(S)` : '\nTODO BIEN');
  process.exit(fails ? 1 : 0);
})();
function sleepMs(ms) { return new Promise(r => setTimeout(r, ms)); }
