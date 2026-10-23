const { chromium, devices } = require('playwright');
// Prueba de punta a punta del emparejamiento con códigos QR (sin computador), con cámara simulada.
//   tools/build-pages.sh /tmp/pasalo-pages && node qr.js
// Necesita: npm install  (playwright, jsqr, pngjs) y un Chromium (CHROMIUM=/ruta si no es el de Playwright).
const http = require('http'), fs = require('fs'), path = require('path'), crypto = require('crypto'), os = require('os');
const TMP = fs.mkdtempSync(path.join(os.tmpdir(), 'pasalo-e2e-'));
fs.writeFileSync(path.join(TMP, 'big25.bin'), crypto.randomBytes(25_000_000));
fs.writeFileSync(path.join(TMP, 'small.txt'), crypto.randomBytes(777));
const { PNG } = require('pngjs'); const jsQR = require('jsqr');
const sha = (f) => crypto.createHash('sha256').update(fs.readFileSync(f)).digest('hex');
let fails = 0; const check = (n, ok) => { console.log(ok ? 'OK   ' : 'FALLA', n); if (!ok) fails++; };
const types = { '.html': 'text/html', '.js': 'text/javascript', '.svg': 'image/svg+xml', '.webmanifest': 'application/manifest+json' };
const ROOT = process.env.PAGES || '/tmp/pasalo-pages';
const srv = http.createServer((q, r) => {
  let p = decodeURIComponent(q.url.split('?')[0]); if (p.endsWith('/')) p += 'index.html';
  const f = path.join(ROOT, p);
  if (!f.startsWith(ROOT) || !fs.existsSync(f)) { r.statusCode = 404; return r.end('no'); }
  r.setHeader('Content-Type', types[path.extname(f)] || 'application/octet-stream'); r.end(fs.readFileSync(f));
}).listen(8766);
const URL = 'http://localhost:8766/';

function decodePng(buf) { const png = PNG.sync.read(buf); const r = jsQR(new Uint8ClampedArray(png.data), png.width, png.height); return r && r.data; }
// escribe un video de cámara falso (y4m) con la imagen de un QR en cada cuadro
function writeY4M(file, pngBuf, W = 640, H = 480) {
  const png = PNG.sync.read(pngBuf);
  const Y = Buffer.alloc(W * H, 255);
  const target = 440, k = Math.min(1, target / Math.max(png.width, png.height)); // se reduce para que quepa en el cuadro de video
  const w = Math.round(png.width * k), h = Math.round(png.height * k);
  const ox = Math.floor((W - w) / 2), oy = Math.floor((H - h) / 2);
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) {
    // promedio simple de los puntos de origen que caen en este punto
    const x0 = Math.floor(x / k), x1 = Math.max(x0 + 1, Math.floor((x + 1) / k)), y0 = Math.floor(y / k), y1 = Math.max(y0 + 1, Math.floor((y + 1) / k));
    let acc = 0, n = 0;
    for (let yy = y0; yy < y1 && yy < png.height; yy++) for (let xx = x0; xx < x1 && xx < png.width; xx++) { const i = (yy * png.width + xx) * 4; acc += 0.299 * png.data[i] + 0.587 * png.data[i + 1] + 0.114 * png.data[i + 2]; n++; }
    Y[(oy + y) * W + ox + x] = Math.round(acc / Math.max(n, 1));
  }
  const UV = Buffer.alloc((W / 2) * (H / 2), 128);
  const frame = Buffer.concat([Buffer.from('FRAME\n'), Y, UV, UV]);
  const parts = [Buffer.from(`YUV4MPEG2 W${W} H${H} F10:1 Ip A1:1 C420jpeg\n`)];
  for (let i = 0; i < 40; i++) parts.push(frame);
  fs.writeFileSync(file, Buffer.concat(parts));
}
const blank = Buffer.alloc(0);
(async () => {
  const camA = path.join(TMP, 'cam-A.y4m'), camB = path.join(TMP, 'cam-B.y4m');
  const white = new PNG({ width: 10, height: 10 }); white.data.fill(255); const whitePng = PNG.sync.write(white);
  writeY4M(camA, whitePng); writeY4M(camB, whitePng);
  const launch = (cam) => chromium.launch({ executablePath: process.env.CHROMIUM || undefined,
    args: ['--disable-features=WebRtcHideLocalIpsWithMdns', '--use-fake-ui-for-media-stream', '--use-fake-device-for-media-stream', '--use-file-for-fake-video-capture=' + cam] });
  const bA = await launch(camA), bB = await launch(camB);
  const mk = async (b, dev) => { const ctx = await b.newContext({ ...devices[dev], permissions: ['camera'] }); const p = await ctx.newPage(); p.on('pageerror', e => console.log('pageerror', e.message)); await p.goto(URL); return p; };
  const P1 = await mk(bA, 'iPhone 13'), P2 = await mk(bB, 'Pixel 5');
  await P1.waitForSelector('#phoneCard');
  check('sin computador: se ve "Sin computador" y no las tarjetas del PC', (await P1.textContent('#who')) === 'Sin computador' && await P1.isHidden('#sendCard') && await P1.isHidden('#peersBox'));
  check('el service worker queda registrado (uso sin internet)', await P1.evaluate(async () => { const r = await navigator.serviceWorker.getRegistration(); return !!r; }) || await P1.waitForFunction(async () => !!(await navigator.serviceWorker.getRegistration()), null, { timeout: 8000 }).then(() => true).catch(() => false));

  // P1 muestra su código
  await P1.click('#pairBtn'); await P1.click('#pMake');
  await P1.waitForSelector('#pQR svg', { timeout: 15000 });
  await P1.waitForSelector('#pNext:not([hidden])');
  const offerText = await P1.evaluate(() => pair.code);
  const qr1 = await P1.locator('#pQR').screenshot();
  const decoded1 = decodePng(qr1);
  check('el QR de P1 se lee y trae el código completo (' + offerText.length + ' caracteres)', decoded1 === offerText);

  // P2 lo escanea con la CÁMARA (video falso con ese QR)
  writeY4M(camB, qr1);
  await P2.click('#pairBtn'); await P2.click('#pJoin');
  await P2.waitForSelector('#pQR svg', { timeout: 30000 });
  const answerText = await P2.evaluate(() => pair.code);
  check('P2 leyó el QR con la cámara y mostró su respuesta', !!answerText && answerText.startsWith('PS'));
  const qr2 = await P2.locator('#pQR').screenshot();
  check('el QR de respuesta también se lee bien', decodePng(qr2) === answerText);

  // P1 escanea la respuesta con la cámara
  writeY4M(camA, qr2);
  await P1.click('#pScanAnswer');
  await P1.waitForSelector('#linkBox:not([hidden])', { timeout: 30000 });
  await P2.waitForSelector('#linkBox:not([hidden])', { timeout: 30000 });
  check('los dos quedaron conectados', true);
  await P1.waitForFunction(() => document.querySelector('#linkWho').textContent.length > 0);
  console.log('     P1 ve a:', await P1.textContent('#linkWho'), '| P2 ve a:', await P2.textContent('#linkWho'));

  // envío en los dos sentidos
  const hashBlob = (page, sel) => page.evaluate(async (sel) => { const a = document.querySelector(sel); const buf = await (await fetch(a.href)).arrayBuffer(); return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', buf))).map(b => b.toString(16).padStart(2, '0')).join(''); }, sel);
  await P1.setInputFiles('#linkFile', [path.join(TMP, 'big25.bin'), path.join(TMP, 'small.txt')]);
  await P2.waitForSelector('#ovIn:not([hidden])', { timeout: 20000 }); await P2.click('#inYes');
  await P2.waitForSelector('#recvList li:nth-child(2)', { timeout: 60000 });
  const names = await P2.$$eval('#recvList li .nm', e => e.map(x => x.textContent)); const hs = {};
  for (let i = 0; i < names.length; i++) hs[names[i]] = await hashBlob(P2, `#recvList li:nth-child(${i + 1}) a`);
  check('P1 → P2: archivos íntegros', hs['big25.bin'] === sha(path.join(TMP, 'big25.bin')) && hs['small.txt'] === sha(path.join(TMP, 'small.txt')));
  await P2.setInputFiles('#linkFile', [path.join(TMP, 'small.txt')]);
  await P1.waitForSelector('#ovIn:not([hidden])', { timeout: 20000 }); await P1.click('#inYes');
  await P1.waitForSelector('#recvList li', { timeout: 20000 });
  check('P2 → P1: archivo íntegro', (await hashBlob(P1, '#recvList li:nth-child(1) a')) === sha(path.join(TMP, 'small.txt')));
  // rechazo
  await P1.setInputFiles('#linkFile', [path.join(TMP, 'small.txt')]);
  await P2.waitForSelector('#ovIn:not([hidden])', { timeout: 20000 }); await P2.click('#inNo');
  await P1.waitForSelector('#xTitle:has-text("No se pudo enviar")', { timeout: 15000 });
  check('al rechazar, el emisor lo sabe', (await P1.textContent('#xStatus')).includes('rechaz'));
    await bA.close(); await bB.close(); srv.close();
  console.log(fails ? `\n${fails} FALLA(S)` : '\nTODO BIEN'); process.exit(fails ? 1 : 0);
})();
