package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChunkBitsetLargeSizes(t *testing.T) {
	// Simula un archivo de 2.5 TiB con bloques de 8 MiB (sin asignar memoria de disco).
	const twoAndHalfTiB int64 = (2<<40) + (512<<30) + 12345
	const cs int64 = 8 << 20
	n := numChunks(twoAndHalfTiB, cs)
	if n != 327681 {
		t.Fatalf("numChunks = %d, esperaba 327681", n)
	}
	if last := chunkLength(twoAndHalfTiB, cs, n-1); last != 12345 {
		t.Fatalf("último bloque = %d, esperaba 12345", last)
	}
	bs := newChunkBitset(n)
	bs.set(0)
	bs.set(n - 1)
	enc := bs.encode()
	dec := decodeChunkBitset(enc, n)
	if !dec.has(0) || !dec.has(n-1) || dec.has(1) {
		t.Fatalf("round-trip de bitset falló")
	}
	if got := dec.receivedBytes(twoAndHalfTiB, cs); got != cs+12345 {
		t.Fatalf("receivedBytes = %d, esperaba %d", got, cs+12345)
	}
}

func TestV2ParallelChunksAndResumeAfterRestart(t *testing.T) {
	origCS := transferChunkSize
	transferChunkSize = 128 << 10 // 128 KiB para ejercitar múltiples bloques rápido
	defer func() { transferChunkSize = origCS }()

	rxDir := t.TempDir()
	rxData := filepath.Join(rxDir, "data")
	rxDest := filepath.Join(rxDir, "recibidos")
	if err := os.MkdirAll(rxDest, 0o755); err != nil {
		t.Fatal(err)
	}

	makeRX := func() *App {
		a := newApp(rxData)
		a.cfg.DeviceName = "PC-RIOHACHA"
		a.cfg.DestDir = rxDest
		a.cfg.AskConfirm = true
		cert, fp, err := loadOrCreateCert(a.dataDir)
		if err != nil {
			t.Fatal(err)
		}
		a.cert, a.fp = cert, fp
		if err := a.startPeerServer(0); err != nil {
			t.Fatal(err)
		}
		a.setReceiving(true)
		return a
	}

	rx1 := makeRX()
	tx := newTestApp(t, "PC-BOGOTA")

	src := t.TempDir()
	bigPath := filepath.Join(src, "video.mkv")
	write(t, bigPath, 1<<20+777, 5) // ~1 MiB = 9 bloques de 128 KiB
	smallPath := filepath.Join(src, "nota.txt")
	write(t, smallPath, 4096, 2)
	emptyPath := filepath.Join(src, "vacio.bin")
	write(t, emptyPath, 0, 0)

	// 1. Subir solo los primeros 5 bloques a rx1 (simulando corte a mitad de camino)
	rawBig, _ := os.ReadFile(bigPath)
	stBig, _ := os.Stat(bigPath)
	stSmall, _ := os.Stat(smallPath)
	stEmpty, _ := os.Stat(emptyPath)
	offerFiles := []offerFile{
		{Name: "video.mkv", Size: stBig.Size(), MTime: stBig.ModTime().Unix()},
		{Name: "nota.txt", Size: stSmall.Size(), MTime: stSmall.ModTime().Unix()},
		{Name: "vacio.bin", Size: stEmpty.Size(), MTime: stEmpty.ModTime().Unix()},
	}
	key := computeTransferKey(tx.cfg.DeviceID, offerFiles)
	offer := offerReq{
		From:        tx.selfInfo(),
		Files:       offerFiles,
		TransferKey: key,
		ChunkSize:   transferChunkSize,
	}

	client1 := tx.peerClient(rx1.fp)
	defer client1.CloseIdleConnections()
	base1 := fmt.Sprintf("https://127.0.0.1:%d", rx1.peerPort)

	// Aceptar solicitud en rx1 en segundo plano
	go func() {
		waitFor(t, "solicitud en rx1", func() bool {
			rx1.mu.Lock()
			defer rx1.mu.Unlock()
			return len(rx1.incoming) == 1
		})
		rx1.mu.Lock()
		in := rx1.incoming[0]
		rx1.mu.Unlock()
		in.decision <- true
	}()

	or1, err := tx.sendOfferRequest(t.Context(), client1, base1, offer)
	if err != nil {
		t.Fatal(err)
	}
	if or1.ChunkSize != transferChunkSize {
		t.Fatalf("chunkSize negociado = %d, esperaba %d", or1.ChunkSize, transferChunkSize)
	}

	dummyT := &Transfer{}
	for c := 0; c < 5; c++ {
		off := int64(c) * transferChunkSize
		clen := chunkLength(int64(len(rawBig)), transferChunkSize, c)
		if err := tx.uploadOneChunk(t.Context(), client1, base1, or1.Session, 0, c, rawBig[off:off+clen], dummyT); err != nil {
			t.Fatalf("falló bloque %d: %v", c, err)
		}
	}
	// Simular caída brusca de rx1 (guardando estado en disco y cerrando handles)
	rx1.failRecv(rx1.session(or1.Session), "corte simulado")

	// 2. Arrancar un rx2 completamente nuevo (como si el PC se hubiera reiniciado), con AskConfirm=true.
	rx2 := makeRX()
	link(rx2, tx)
	tx.addPaths([]string{bigPath, smallPath, emptyPath})

	// No respondemos ningún modal en rx2: debe auto-aprobar la reanudación de la misma TransferKey
	// y reanudar desde los 5 bloques ya guardados en disco.
	tr, err := tx.startSend(rx2.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "reanudación completada", func() bool {
		s := transferStatus(tx, tr.ID)
		return s == "done" || s == "error" || s == "rejected"
	})
	if s := transferStatus(tx, tr.ID); s != "done" {
		t.Fatalf("estado = %s (%s)", s, tx.findTransfer(tr.ID).Err)
	}
	sameContent(t, bigPath, filepath.Join(rxDest, "video.mkv"))
	sameContent(t, smallPath, filepath.Join(rxDest, "nota.txt"))
	sameContent(t, emptyPath, filepath.Join(rxDest, "vacio.bin"))
	if _, err := os.Stat(rx2.resumePath(key)); !os.IsNotExist(err) {
		t.Fatalf("el registro de reanudación debía eliminarse al terminar")
	}
}

func TestV2CorruptChunkIsRejected(t *testing.T) {
	rx := newTestApp(t, "RX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	client := rx.peerClient(rx.fp)
	defer client.CloseIdleConnections()
	base := fmt.Sprintf("https://127.0.0.1:%d", rx.peerPort)

	files := []offerFile{{Name: "a.bin", Size: 65536}}
	offer := offerReq{
		From:        peerInfo{ID: "sender1", Name: "TX"},
		Files:       files,
		TransferKey: computeTransferKey("sender1", files),
		ChunkSize:   65536,
	}
	or, err := rx.sendOfferRequest(t.Context(), client, base, offer)
	if err != nil {
		t.Fatal(err)
	}

	payload := bytes.Repeat([]byte{0x42}, 65536)
	badHash := sha256.Sum256([]byte("otro contenido"))
	req, _ := http.NewRequest("PUT", base+"/v1/chunk/"+or.Session+"/0/0", bytes.NewReader(payload))
	req.ContentLength = int64(len(payload))
	req.Header.Set("X-Chunk-SHA256", hex.EncodeToString(badHash[:]))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 422 {
		t.Fatalf("bloque corrupto devolvió %d, esperaba 422", resp.StatusCode)
	}

	// Comprobar que el bloque NO quedó marcado en /v1/status
	stResp, err := client.Get(base + "/v1/status/" + or.Session)
	if err != nil {
		t.Fatal(err)
	}
	var st offerResp
	_ = json.NewDecoder(stResp.Body).Decode(&st)
	stResp.Body.Close()
	if st.ChunkBits[0] != "" {
		t.Fatalf("un bloque corrupto no debía guardarse en ChunkBits: %+v", st.ChunkBits)
	}
}

func TestRemoteHelpersAndLanPreference(t *testing.T) {
	if got := sanitizeRemoteHostname("PC de José María (Bogotá)"); got != "pasalo-pc-de-jose-maria-bogota" {
		t.Fatalf("hostname inesperado: %q", got)
	}
	if !isTailscaleHost("100.80.12.34") || !isTailscaleHost("pasalo-pc.tail123.ts.net") {
		t.Fatalf("debía reconocer hosts de Tailscale")
	}
	if isTailscaleHost("192.168.1.20") {
		t.Fatalf("192.168.1.20 no es host de Tailscale")
	}

	a := newTestApp(t, "LOCAL")
	a.seenDevice(&Device{ID: "peer1", Name: "PC-CASA", Addr: "192.168.1.50", Port: 47625, Remote: false})
	// Si llega el mismo equipo por Internet mientras está en LAN, debe conservar la ruta LAN.
	a.seenDevice(&Device{ID: "peer1", Name: "PC-CASA", Addr: "100.80.1.5", Port: 47625, Remote: true})
	ds := a.snapshot().Devices
	if len(ds) != 1 || ds[0].Remote || ds[0].Addr != "192.168.1.50" {
		t.Fatalf("debía preferir la ruta LAN local: %+v", ds)
	}

	// Si pasa el TTL de LAN, sí acepta el remoto.
	a.mu.Lock()
	a.devices["peer1"].LastSeen = time.Now().Add(-2 * deviceTTL)
	a.mu.Unlock()
	a.seenDevice(&Device{ID: "peer1", Name: "PC-CASA", Addr: "100.80.1.5", Port: 47625, Remote: true})
	ds = a.snapshot().Devices
	if len(ds) != 1 || !ds[0].Remote || ds[0].Addr != "100.80.1.5" {
		t.Fatalf("debía aceptar ruta remota al vencer LAN: %+v", ds)
	}
}

func TestFreeDiskSpaceWorks(t *testing.T) {
	free, err := freeDiskSpace(t.TempDir())
	if err != nil || free == 0 {
		t.Fatalf("freeDiskSpace falló: free=%d err=%v", free, err)
	}
}

func TestV2AutoReconnectAfterSessionDrop(t *testing.T) {
	origCS, origDelay, origMax := transferChunkSize, reconnectInitialDelay, reconnectMaxDelay
	transferChunkSize = 128 << 10
	reconnectInitialDelay = 50 * time.Millisecond
	reconnectMaxDelay = 100 * time.Millisecond
	defer func() {
		transferChunkSize, reconnectInitialDelay, reconnectMaxDelay = origCS, origDelay, origMax
	}()

	rx, tx := newTestApp(t, "RX-AUTO"), newTestApp(t, "TX-AUTO")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	tx.setMaxSpeed(8)
	link(rx, tx)

	src := t.TempDir()
	big := filepath.Join(src, "grande.bin")
	write(t, big, 8<<20+333, 7) // 65 bloques de 128 KiB
	tx.addPaths([]string{big})

	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	// Esperar a que lleguen algunos bloques y luego tumbar la sesión en el receptor (simulando corte/reinicio).
	waitFor(t, "progreso inicial", func() bool {
		rx.mu.Lock()
		defer rx.mu.Unlock()
		return len(rx.sessions) == 1 && rx.transfers[0].done.Load() > 256<<10
	})
	rx.mu.Lock()
	var s *recvSession
	for _, v := range rx.sessions {
		s = v
	}
	rx.mu.Unlock()
	if s != nil {
		rx.failRecv(s, "corte de red simulado")
	}
	tx.setMaxSpeed(0)

	waitFor(t, "envío completado tras reconexión automática", func() bool {
		st := transferStatus(tx, tr.ID)
		return st == "done" || st == "error" || st == "canceled"
	})
	if st := transferStatus(tx, tr.ID); st != "done" {
		t.Fatalf("estado = %s (%s)", st, tx.findTransfer(tr.ID).Err)
	}
	sameContent(t, big, filepath.Join(rx.cfg.DestDir, "grande.bin"))
}
