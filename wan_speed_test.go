package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/vnet"
	"tailscale.com/ipn/ipnstate"
)

func TestP2PQuicEndToEndAndTrustedPeerMTLS(t *testing.T) {
	sig := newMemSignal()
	tx := newTestApp(t, "EmisorQUIC")
	rx := newTestApp(t, "ReceptorQUIC")
	tx.p2p.sig, rx.p2p.sig = sig, sig
	tx.p2p.iceServers, rx.p2p.iceServers = nil, nil

	// Activar confirmación manual en receptor y marcar emisor como equipo de confianza (mTLS sobre HTTP/3).
	rx.setAskConfirm(true)
	rx.mu.Lock()
	rx.cfg.TrustedPeers = append(rx.cfg.TrustedPeers, TrustedPeer{
		FP:      tx.fp,
		Name:    tx.cfg.DeviceName,
		AddedAt: time.Now().Unix(),
	})
	rx.mu.Unlock()
	rx.setReceiving(true)

	code := rx.p2p.snapshot().Code
	if code == "" {
		t.Fatalf("esperaba código P2P generado al entrar en Recibir")
	}

	dev, err := tx.connectByCode(code)
	if err != nil {
		t.Fatalf("connectByCode(%q): %v", code, err)
	}
	if !strings.HasPrefix(dev.Route, "QUIC") {
		t.Fatalf("esperaba ruta QUIC, obtuve %q", dev.Route)
	}

	tx.p2p.mu.Lock()
	ob := tx.p2p.outbounds[code]
	tx.p2p.mu.Unlock()
	if ob == nil || ob.quic == nil || ob.pc != nil {
		t.Fatalf("esperaba túnel QUIC activo sin respaldo WebRTC abierto")
	}

	// Preparar archivos variados: compresible (JSON), incompresible (pseudo-aleatorio), 12 pequeños (1-RTT) y vacío.
	src := t.TempDir()
	compPath := filepath.Join(src, "logs.json")
	compChunk := bytes.Repeat([]byte(`{"evento":"envio","ciudad":"Riohacha","estado":"ok","detalle":"texto repetitivo compresible"}`+"\n"), 32000)
	if err := os.WriteFile(compPath, compChunk, 0o644); err != nil {
		t.Fatal(err)
	}

	incompPath := filepath.Join(src, "muestra.bin")
	incomp := makeDeterministicRandom(3<<20 + 777)
	if err := os.WriteFile(incompPath, incomp, 0o644); err != nil {
		t.Fatal(err)
	}

	emptyPath := filepath.Join(src, "vacio.txt")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	smallDir := filepath.Join(src, "Notas")
	if err := os.MkdirAll(smallDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		p := filepath.Join(smallDir, fmt.Sprintf("nota-%02d.txt", i))
		data := bytes.Repeat([]byte(fmt.Sprintf("archivo pequeño #%02d con texto repetible para 1-RTT y Zstd\n", i)), 280)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	tx.addPaths([]string{compPath, incompPath, emptyPath, smallDir})
	tr, err := tx.startSend(dev.ID)
	if err != nil {
		t.Fatalf("startSend QUIC: %v", err)
	}

	// Sin responder modal en rx: debe auto-aprobarse gracias a mTLS de equipo de confianza sobre HTTP/3.
	waitFor(t, "envío QUIC + mTLS completado", func() bool {
		st := transferStatus(tx, tr.ID)
		return st == "done" || st == "error" || st == "canceled" || st == "rejected"
	})
	if st := transferStatus(tx, tr.ID); st != "done" {
		t.Fatalf("estado = %s (%s)", st, tx.findTransfer(tr.ID).Err)
	}
	if tr.done.Load() != tr.Total {
		t.Fatalf("progreso emisor = %d, esperaba Total = %d", tr.done.Load(), tr.Total)
	}

	sameContent(t, compPath, filepath.Join(rx.cfg.DestDir, "logs.json"))
	sameContent(t, incompPath, filepath.Join(rx.cfg.DestDir, "muestra.bin"))
	sameContent(t, emptyPath, filepath.Join(rx.cfg.DestDir, "vacio.txt"))
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("nota-%02d.txt", i)
		sameContent(t, filepath.Join(smallDir, name), filepath.Join(rx.cfg.DestDir, "Notas", name))
	}

	rx.mu.Lock()
	var rxDone, rxTotal int64
	if len(rx.transfers) > 0 {
		rxDone = rx.transfers[0].done.Load()
		rxTotal = rx.transfers[0].Total
	}
	rx.mu.Unlock()
	if rxDone != rxTotal {
		t.Fatalf("progreso receptor = %d, esperaba Total = %d", rxDone, rxTotal)
	}
}

func TestP2PLegacyWebRTCFallback(t *testing.T) {
	cases := []struct {
		name           string
		txDisableQuic  bool
		rxDisableQuic  bool
		wantRouteMatch string
	}{
		{
			name:           "v2.6_sender_to_v2.5_receiver",
			txDisableQuic:  false,
			rxDisableQuic:  true,
			wantRouteMatch: "WebRTC",
		},
		{
			name:           "v2.5_sender_to_v2.6_receiver",
			txDisableQuic:  true,
			rxDisableQuic:  false,
			wantRouteMatch: "WebRTC",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origCS := transferChunkSize
			transferChunkSize = 256 << 10
			defer func() { transferChunkSize = origCS }()

			sig := newMemSignal()
			tx := newTestApp(t, "TX-"+tc.name)
			rx := newTestApp(t, "RX-"+tc.name)
			tx.p2p.sig, rx.p2p.sig = sig, sig
			tx.p2p.iceServers, rx.p2p.iceServers = nil, nil
			tx.p2p.disableQuic = tc.txDisableQuic
			rx.p2p.disableQuic = tc.rxDisableQuic

			rx.setAskConfirm(false)
			rx.setReceiving(true)
			code := rx.p2p.snapshot().Code

			dev, err := tx.connectByCode(code)
			if err != nil {
				t.Fatalf("connectByCode(%q): %v", code, err)
			}
			if !strings.Contains(dev.Route, tc.wantRouteMatch) {
				t.Fatalf("esperaba ruta con %q, obtuve %q", tc.wantRouteMatch, dev.Route)
			}

			src := t.TempDir()
			fp := filepath.Join(src, "compat.bin")
			if err := os.WriteFile(fp, makeDeterministicRandom(768<<10+111), 0o644); err != nil {
				t.Fatal(err)
			}
			tx.addPaths([]string{fp})

			tr, err := tx.startSend(dev.ID)
			if err != nil {
				t.Fatalf("startSend fallback: %v", err)
			}
			waitFor(t, "transferencia compatibilidad WebRTC", func() bool {
				st := transferStatus(tx, tr.ID)
				return st == "done" || st == "error" || st == "canceled"
			})
			if st := transferStatus(tx, tr.ID); st != "done" {
				t.Fatalf("estado = %s (%s)", st, tx.findTransfer(tr.ID).Err)
			}
			sameContent(t, fp, filepath.Join(rx.cfg.DestDir, "compat.bin"))
		})
	}
}

func TestV3ZstdCompressionAndSingleRTTFinalize(t *testing.T) {
	rx := newTestApp(t, "RX-V3")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	client := rx.peerClient(rx.fp)
	defer client.CloseIdleConnections()
	base := fmt.Sprintf("https://127.0.0.1:%d", rx.peerPort)

	payload := bytes.Repeat([]byte("linea-de-prueba-zstd-pasalo-v26-0123456789\n"), 2000) // ~86 KB
	files := []offerFile{{Name: "reporte.txt", Size: int64(len(payload))}}
	offer := offerReq{
		From:        peerInfo{ID: "tx-v3", Name: "TX-V3"},
		Files:       files,
		TransferKey: computeTransferKey("tx-v3", files),
		ChunkSize:   256 << 10,
	}
	or, err := rx.sendOfferRequest(t.Context(), client, base, offer)
	if err != nil {
		t.Fatal(err)
	}
	if or.Proto < 3 {
		t.Fatalf("esperaba Proto >= 3, obtuve %d", or.Proto)
	}

	goodSum := sha256.Sum256(payload)
	goodHex := hex.EncodeToString(goodSum[:])

	// 1. Zstd corrupto debe devolver 422 sin contaminar done ni ChunkBits.
	badZstd := []byte("esto-no-es-zstd-valido-12345")
	reqBad, _ := http.NewRequest("PUT", base+"/v1/chunk/"+or.Session+"/0/0", bytes.NewReader(badZstd))
	reqBad.ContentLength = int64(len(badZstd))
	reqBad.Header.Set("X-Chunk-SHA256", goodHex)
	reqBad.Header.Set("X-Chunk-Encoding", "zstd")
	respBad, err := client.Do(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != 422 {
		t.Fatalf("zstd corrupto devolvió %d, esperaba 422", respBad.StatusCode)
	}
	if done := rx.session(or.Session).t.done.Load(); done != 0 {
		t.Fatalf("done tras zstd corrupto = %d, esperaba 0", done)
	}

	// 2. Zstd válido pero con contenido diferente al SHA-256 esperado → 422.
	wrongPayload := bytes.Repeat([]byte("otro-contenido-diferente-para-sha256\n"), len(payload)/37+1)[:len(payload)]
	wrongComp := zstdEncode(wrongPayload)
	reqMismatch, _ := http.NewRequest("PUT", base+"/v1/chunk/"+or.Session+"/0/0", bytes.NewReader(wrongComp))
	reqMismatch.ContentLength = int64(len(wrongComp))
	reqMismatch.Header.Set("X-Chunk-SHA256", goodHex)
	reqMismatch.Header.Set("X-Chunk-Encoding", "zstd")
	respMismatch, err := client.Do(reqMismatch)
	if err != nil {
		t.Fatal(err)
	}
	respMismatch.Body.Close()
	if respMismatch.StatusCode != 422 {
		t.Fatalf("zstd hash mismatch devolvió %d, esperaba 422", respMismatch.StatusCode)
	}
	if done := rx.session(or.Session).t.done.Load(); done != 0 {
		t.Fatalf("done tras mismatch = %d, esperaba 0", done)
	}

	// 3. Zstd válido + X-Finalize: 1 → 200 {"ok":true,"finalized":true} en 1 RTT sin llamar /v1/file-done.
	comp := zstdEncode(payload)
	if len(comp) >= len(payload)/2 {
		t.Fatalf("compresión Zstd esperada alta, wire=%d raw=%d", len(comp), len(payload))
	}
	reqOK, _ := http.NewRequest("PUT", base+"/v1/chunk/"+or.Session+"/0/0", bytes.NewReader(comp))
	reqOK.ContentLength = int64(len(comp))
	reqOK.Header.Set("X-Chunk-SHA256", goodHex)
	reqOK.Header.Set("X-Chunk-Encoding", "zstd")
	reqOK.Header.Set("X-Finalize", "1")
	respOK, err := client.Do(reqOK)
	if err != nil {
		t.Fatal(err)
	}
	var cr struct {
		Ok        bool `json:"ok"`
		Finalized bool `json:"finalized"`
	}
	_ = json.NewDecoder(respOK.Body).Decode(&cr)
	respOK.Body.Close()
	if respOK.StatusCode != 200 || !cr.Ok || !cr.Finalized {
		t.Fatalf("respuesta 1-RTT inesperada: status=%d body=%+v", respOK.StatusCode, cr)
	}
	if done := rx.session(or.Session).t.done.Load(); done != int64(len(payload)) {
		t.Fatalf("done lógico tras zstd = %d, esperaba %d", done, len(payload))
	}
	got, err := os.ReadFile(filepath.Join(rx.cfg.DestDir, "reporte.txt"))
	if err != nil {
		t.Fatalf("archivo no finalizado en 1 RTT: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("contenido descomprimido no coincide")
	}

	// 4. Reintento idempotente del mismo bloque ya finalizado no duplica done.
	reqRetry, _ := http.NewRequest("PUT", base+"/v1/chunk/"+or.Session+"/0/0", bytes.NewReader(comp))
	reqRetry.ContentLength = int64(len(comp))
	reqRetry.Header.Set("X-Chunk-SHA256", goodHex)
	reqRetry.Header.Set("X-Chunk-Encoding", "zstd")
	reqRetry.Header.Set("X-Finalize", "1")
	respRetry, err := client.Do(reqRetry)
	if err != nil {
		t.Fatal(err)
	}
	respRetry.Body.Close()
	if respRetry.StatusCode != 200 {
		t.Fatalf("reintento devolvió %d", respRetry.StatusCode)
	}
	if done := rx.session(or.Session).t.done.Load(); done != int64(len(payload)) {
		t.Fatalf("done tras reintento = %d, esperaba %d", done, len(payload))
	}
}

// dropPacketConn envuelve un net.Conn orientado a mensajes para descartar índices
// específicos de paquetes enviados y probar determinísticamente la recuperación RS-FEC.
type dropPacketConn struct {
	net.Conn
	mu    sync.Mutex
	count int
	drops map[int]bool
}

func (d *dropPacketConn) Write(p []byte) (int, error) {
	d.mu.Lock()
	d.count++
	n := d.count
	drop := d.drops[n]
	d.mu.Unlock()
	if drop {
		return len(p), nil
	}
	return d.Conn.Write(p)
}

func TestAdaptiveFECRecovery(t *testing.T) {
	c1, c2 := net.Pipe()
	// En la sonda inicial (txSeq < 240), RS-FEC usa D=10, P=2: perder 2 paquetes de los 10
	// debe recuperarse al 100% usando los 2 shards de paridad.
	lossy := &dropPacketConn{Conn: c1, drops: map[int]bool{3: true, 7: true}}
	txFEC := newFECPacketConn(lossy, 5*time.Millisecond)
	rxFEC := newFECPacketConn(c2, 5*time.Millisecond)
	defer txFEC.Close()
	defer rxFEC.Close()

	const total = 10
	want := make([][]byte, total)
	for i := 0; i < total; i++ {
		want[i] = []byte(fmt.Sprintf("paquete-quic-prueba-%02d-%s", i, strings.Repeat("x", 100+i*7)))
	}

	errCh := make(chan error, 1)
	go func() {
		for i := 0; i < total; i++ {
			if _, err := txFEC.WriteTo(want[i], txFEC.remoteAddr); err != nil {
				errCh <- err
				return
			}
		}
		errCh <- nil
	}()

	got := make(map[string]bool, total)
	buf := make([]byte, 2048)
	_ = rxFEC.SetReadDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < total; i++ {
		n, _, err := rxFEC.ReadFrom(buf)
		if err != nil {
			t.Fatalf("ReadFrom #%d falló (recibidos %d/%d): %v", i, len(got), total, err)
		}
		got[string(buf[:n])] = true
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	for i, w := range want {
		if !got[string(w)] {
			t.Fatalf("faltó recuperar el paquete #%d", i)
		}
	}
	st := rxFEC.stats()
	if st.Recovered != 2 {
		t.Fatalf("paquetes recuperados por RS-FEC = %d, esperaba 2", st.Recovered)
	}
}

func TestTailscalePeerRouteFormatting(t *testing.T) {
	if rt, warn := formatTailscalePeerRoute(nil); rt != "" || warn {
		t.Fatalf("nil peer = (%q, %v)", rt, warn)
	}
	if rt, warn := formatTailscalePeerRoute(&ipnstate.PeerStatus{CurAddr: "190.12.34.56:41641", Relay: "mia"}); rt != "Tailscale directo" || warn {
		t.Fatalf("directo = (%q, %v)", rt, warn)
	}
	if rt, warn := formatTailscalePeerRoute(&ipnstate.PeerStatus{PeerRelay: "100.64.0.9:1234"}); rt != "Tailscale relé P2P" || warn {
		t.Fatalf("peer relay = (%q, %v)", rt, warn)
	}
	if rt, warn := formatTailscalePeerRoute(&ipnstate.PeerStatus{Relay: "mia"}); rt != "Relé DERP (MIA) · más lento" || !warn {
		t.Fatalf("derp = (%q, %v)", rt, warn)
	}
}

// ---------------------------------------------------------------- prueba WAN real end-to-end sobre vnet

type testWANLink struct {
	router  *vnet.Router
	client  *vnet.Net
	server  *vnet.Net
	closers []func()
}

func newTestWANLink(t *testing.T, rtt time.Duration, lossPct, bwMbps int) *testWANLink {
	t.Helper()
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelError

	router, err := vnet.NewRouter(&vnet.RouterConfig{
		CIDR:          "10.0.0.0/24",
		QueueSize:     4096,
		LoggerFactory: lf,
	})
	if err != nil {
		t.Fatal(err)
	}
	cNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.0.0.10"}})
	if err != nil {
		t.Fatal(err)
	}
	sNet, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{"10.0.0.20"}})
	if err != nil {
		t.Fatal(err)
	}

	var closers []func()
	oneWay := rtt / 2
	wrap := func(base vnet.NIC, loss int, capBW bool) vnet.NIC {
		var cur vnet.NIC = base
		if capBW && bwMbps > 0 {
			bps := bwMbps * 1_000_000
			q, qerr := vnet.NewQueue(cur, vnet.NewTBFQueue(bps, 64<<10, 2<<20))
			if qerr != nil {
				t.Fatal(qerr)
			}
			cur = q
		}
		if oneWay > 0 {
			df, derr := vnet.NewDelayFilter(cur, vnet.WithDelay(oneWay))
			if derr != nil {
				t.Fatal(derr)
			}
			closers = append(closers, func() { _ = df.Close() })
			cur = df
		}
		if loss > 0 {
			lo, lerr := vnet.NewLossFilter(cur, loss, vnet.WithLossSeed(42))
			if lerr != nil {
				t.Fatal(lerr)
			}
			cur = lo
		}
		return cur
	}

	if err := router.AddNet(wrap(cNet, lossPct, false)); err != nil {
		t.Fatal(err)
	}
	if err := router.AddNet(wrap(sNet, lossPct, true)); err != nil {
		t.Fatal(err)
	}
	if err := router.Start(); err != nil {
		t.Fatal(err)
	}
	w := &testWANLink{router: router, client: cNet, server: sNet, closers: closers}
	t.Cleanup(func() {
		_ = w.router.Stop()
		for _, fn := range w.closers {
			fn()
		}
	})
	return w
}

func makeDeterministicRandom(size int) []byte {
	b := make([]byte, size)
	var x uint64 = 0x9e3779b97f4a7c15
	for i := 0; i < len(b); i += 8 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		rem := len(b) - i
		if rem > 8 {
			rem = 8
		}
		for j := 0; j < rem; j++ {
			b[i+j] = byte(x >> (8 * j))
		}
	}
	return b
}

func waitTransferLong(t *testing.T, a *App, id string, maxWait time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		st := transferStatus(a, id)
		if st == "done" || st == "error" || st == "canceled" || st == "rejected" {
			return st
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("tiempo agotado esperando transferencia %s", id)
	return ""
}

func TestRealAppWANSpeedComparison(t *testing.T) {
	const (
		wanRTT     = 80 * time.Millisecond
		wanLossPct = 1
		wanBWMbps  = 100
		fileSize   = 4 << 20 // 4 MiB incompresible
	)

	src := t.TempDir()
	incompPath := filepath.Join(src, "video-wan.bin")
	if err := os.WriteFile(incompPath, makeDeterministicRandom(fileSize), 0o644); err != nil {
		t.Fatal(err)
	}
	compPath := filepath.Join(src, "backup-wan.json")
	compData := bytes.Repeat([]byte(`{"usuario":"jeiler","archivo":"proyecto","datos":"repetitivo-para-prueba-wan-zstd-1234567890"}`+"\n"), 42000)
	if err := os.WriteFile(compPath, compData, 0o644); err != nil {
		t.Fatal(err)
	}
	smallDir := filepath.Join(src, "LotePequenos")
	if err := os.MkdirAll(smallDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		p := filepath.Join(smallDir, fmt.Sprintf("f-%02d.txt", i))
		d := bytes.Repeat([]byte(fmt.Sprintf("archivo pequeño #%02d sobre red WAN real con pérdida 1%%\n", i)), 600) // ~32 KiB
		if err := os.WriteFile(p, d, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	runCase := func(disableQuic bool, paths []string) (dur time.Duration, route string, fecRec uint64) {
		wan := newTestWANLink(t, wanRTT, wanLossPct, wanBWMbps)
		sig := newMemSignal()
		tx := newTestApp(t, "TX-WAN")
		rx := newTestApp(t, "RX-WAN")
		tx.p2p.sig, rx.p2p.sig = sig, sig
		tx.p2p.iceServers, rx.p2p.iceServers = nil, nil
		tx.p2p.netFactory = func() transport.Net { return wan.client }
		rx.p2p.netFactory = func() transport.Net { return wan.server }
		tx.p2p.disableQuic = disableQuic
		rx.p2p.disableQuic = disableQuic
		if !disableQuic {
			tx.p2p.skipWebRTCFallback = true
		}

		rx.setAskConfirm(false)
		rx.setReceiving(true)
		code := rx.p2p.snapshot().Code

		dev, err := tx.connectByCode(code)
		if err != nil {
			t.Fatalf("connectByCode (disableQuic=%v): %v", disableQuic, err)
		}
		tx.addPaths(paths)

		start := time.Now()
		tr, err := tx.startSend(dev.ID)
		if err != nil {
			t.Fatalf("startSend: %v", err)
		}
		if st := waitTransferLong(t, tx, tr.ID, 45*time.Second); st != "done" {
			t.Fatalf("transferencia WAN falló (disableQuic=%v): %s (%s)", disableQuic, st, tx.findTransfer(tr.ID).Err)
		}
		dur = time.Since(start)
		route = tx.p2p.routeFor(code)

		tx.p2p.mu.Lock()
		if ob := tx.p2p.outbounds[code]; ob != nil && ob.quic != nil && ob.quic.fec != nil {
			fecRec = ob.quic.fec.stats().Recovered
		}
		tx.p2p.mu.Unlock()
		rx.p2p.mu.Lock()
		for inb := range rx.p2p.inbounds {
			if inb.quic != nil && inb.quic.fec != nil {
				fecRec += inb.quic.fec.stats().Recovered
			}
		}
		rx.p2p.mu.Unlock()

		// Verificar integridad byte a byte del destino.
		for _, p := range paths {
			st, _ := os.Stat(p)
			if st.IsDir() {
				entries, _ := os.ReadDir(p)
				for _, e := range entries {
					sameContent(t, filepath.Join(p, e.Name()), filepath.Join(rx.cfg.DestDir, filepath.Base(p), e.Name()))
				}
			} else {
				sameContent(t, p, filepath.Join(rx.cfg.DestDir, filepath.Base(p)))
			}
		}
		return dur, route, fecRec
	}

	// 1. Archivo incompresible de 4 MiB en WAN real (80 ms RTT, 1% pérdida, 100 Mbps)
	legacyDur, legacyRoute, _ := runCase(true, []string{incompPath})
	quicDur, quicRoute, fecRec := runCase(false, []string{incompPath})

	legacyMBs := (float64(fileSize) / (1 << 20)) / legacyDur.Seconds()
	quicMBs := (float64(fileSize) / (1 << 20)) / quicDur.Seconds()
	speedup := legacyDur.Seconds() / quicDur.Seconds()
	t.Logf("WAN 80ms/1%%loss 4MiB incompresible | WebRTC (v2.5): %.2fs (%.2f MB/s) [%s] | QUIC+FEC (v2.6): %.2fs (%.2f MB/s) [%s, fecRec=%d] | mejora=%.1fx",
		legacyDur.Seconds(), legacyMBs, legacyRoute, quicDur.Seconds(), quicMBs, quicRoute, fecRec, speedup)

	if speedup < 3.0 {
		t.Fatalf("esperaba mejora >= 3.0x en WAN con pérdida, obtuve %.2fx (legacy=%.2fs, quic=%.2fs)", speedup, legacyDur.Seconds(), quicDur.Seconds())
	}

	// 2. Archivo compresible (~4 MiB JSON) con QUIC + FEC + Zstd
	compDur, compRoute, _ := runCase(false, []string{compPath})
	compMBs := (float64(len(compData)) / (1 << 20)) / compDur.Seconds()
	t.Logf("WAN 80ms/1%%loss %.1fMiB JSON compresible | QUIC+FEC+Zstd (v2.6): %.2fs (%.2f MB/s efectivo) [%s]",
		float64(len(compData))/(1<<20), compDur.Seconds(), compMBs, compRoute)

	// 3. Lote de 40 archivos pequeños (32 KiB c/u) con QUIC + FEC + 1-RTT X-Finalize
	smallDur, smallRoute, _ := runCase(false, []string{smallDir})
	t.Logf("WAN 80ms/1%%loss 40 archivos pequeños (32KiB) | QUIC+FEC+1-RTT (v2.6): %.2fs (%.1f arch/s) [%s]",
		smallDur.Seconds(), 40.0/smallDur.Seconds(), smallRoute)
}
