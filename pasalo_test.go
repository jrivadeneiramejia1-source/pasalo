package main

import (
	"bytes"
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
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func newTestApp(t *testing.T, name string) *App {
	t.Helper()
	dir := t.TempDir()
	a := newApp(filepath.Join(dir, "data"))
	a.cfg.DeviceName = name
	cert, fp, err := loadOrCreateCert(a.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	a.cert, a.fp = cert, fp
	if err := a.startPeerServer(0); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "recibidos")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	a.cfg.DestDir = dest
	a.p2p.sig = newMemSignal()
	a.p2p.iceServers = nil
	t.Cleanup(func() { a.p2p.stop() })
	return a
}

func write(t *testing.T, path string, size int, seed byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i%251) + seed
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("tiempo agotado esperando: %s", what)
}

func transferStatus(a *App, id string) string {
	t := a.findTransfer(id)
	if t == nil {
		return "?"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return t.Status
}

func link(rx, tx *App) {
	rx.mu.Lock()
	id, name, port, fp := rx.cfg.DeviceID, rx.cfg.DeviceName, rx.peerPort, rx.fp
	rx.mu.Unlock()
	tx.seenDevice(&Device{ID: id, Name: name, Addr: "127.0.0.1", Port: port, FP: fp})
}

func sameContent(t *testing.T, a, b string) {
	t.Helper()
	x, err1 := os.ReadFile(a)
	y, err2 := os.ReadFile(b)
	if err1 != nil || err2 != nil {
		t.Fatalf("no pude leer %s / %s: %v %v", a, b, err1, err2)
	}
	if string(x) != string(y) {
		t.Fatalf("el contenido de %s y %s no coincide", a, b)
	}
}

func TestSendFilesAndFolder(t *testing.T) {
	rx, tx := newTestApp(t, "PC-RECIBE"), newTestApp(t, "PC-ENVIA")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	link(rx, tx)

	src := t.TempDir()
	write(t, filepath.Join(src, "foto.jpg"), 3<<20+17, 1)
	write(t, filepath.Join(src, "vacio.txt"), 0, 0)
	write(t, filepath.Join(src, "Proyecto", "a.txt"), 1000, 2)
	write(t, filepath.Join(src, "Proyecto", "sub", "b.bin"), 2<<20, 3)
	// ya existe uno igual en destino: debe renombrar, no pisar
	write(t, filepath.Join(rx.cfg.DestDir, "foto.jpg"), 10, 9)
	if err := os.MkdirAll(filepath.Join(rx.cfg.DestDir, "Proyecto"), 0o755); err != nil {
		t.Fatal(err)
	}

	tx.addPaths([]string{filepath.Join(src, "foto.jpg"), filepath.Join(src, "vacio.txt"), filepath.Join(src, "Proyecto")})
	waitFor(t, "carpeta calculada", func() bool {
		st := tx.snapshot()
		for _, it := range st.Selection {
			if !it.Ready {
				return false
			}
		}
		return true
	})
	var id string
	rx.mu.Lock()
	rid := rx.cfg.DeviceID
	rx.mu.Unlock()
	tr, err := tx.startSend(rid)
	if err != nil {
		t.Fatal(err)
	}
	id = tr.ID
	waitFor(t, "envío terminado", func() bool { s := transferStatus(tx, id); return s == "done" || s == "error" })
	if s := transferStatus(tx, id); s != "done" {
		t.Fatalf("estado del envío = %s (%s)", s, tx.findTransfer(id).Err)
	}
	waitFor(t, "recepción terminada", func() bool {
		rx.mu.Lock()
		defer rx.mu.Unlock()
		return len(rx.transfers) == 1 && rx.transfers[0].Status == "done"
	})

	d := rx.cfg.DestDir
	sameContent(t, filepath.Join(src, "foto.jpg"), filepath.Join(d, "foto (1).jpg"))
	sameContent(t, filepath.Join(src, "vacio.txt"), filepath.Join(d, "vacio.txt"))
	sameContent(t, filepath.Join(src, "Proyecto", "a.txt"), filepath.Join(d, "Proyecto (1)", "a.txt"))
	sameContent(t, filepath.Join(src, "Proyecto", "sub", "b.bin"), filepath.Join(d, "Proyecto (1)", "sub", "b.bin"))
	if b, _ := os.ReadFile(filepath.Join(d, "foto.jpg")); len(b) != 10 {
		t.Fatalf("se pisó el archivo que ya existía")
	}
	// no deben quedar temporales
	var leftovers []string
	_ = filepath.WalkDir(d, func(p string, de os.DirEntry, _ error) error {
		if strings.HasSuffix(p, ".part") {
			leftovers = append(leftovers, p)
		}
		return nil
	})
	if len(leftovers) > 0 {
		t.Fatalf("quedaron temporales: %v", leftovers)
	}
	if got := rx.findTransfer(rx.transfers[0].ID).Reveal; !strings.HasSuffix(got, "Proyecto (1)") && got == "" {
		t.Fatalf("no se guardó la ruta para abrir la carpeta")
	}
}

func TestNotReceivingAndReject(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	link(rx, tx)
	src := t.TempDir()
	write(t, filepath.Join(src, "x.txt"), 100, 1)
	tx.addPaths([]string{filepath.Join(src, "x.txt")})
	rid := rx.cfg.DeviceID

	tr, err := tx.startSend(rid)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "error por no recibir", func() bool { return transferStatus(tx, tr.ID) == "error" })
	if e := tx.findTransfer(tr.ID).Err; !strings.Contains(e, "Recibir") {
		t.Fatalf("mensaje inesperado: %q", e)
	}

	// ahora recibe, pero pide confirmación y la persona rechaza
	rx.setReceiving(true)
	tr, err = tx.startSend(rid)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "solicitud entrante", func() bool { rx.mu.Lock(); defer rx.mu.Unlock(); return len(rx.incoming) == 1 })
	rx.mu.Lock()
	in := rx.incoming[0]
	rx.mu.Unlock()
	if in.From != "TX" || in.Count != 1 || in.Total != 100 {
		t.Fatalf("solicitud mal descrita: %+v", in)
	}
	in.decision <- false
	waitFor(t, "rechazo", func() bool { return transferStatus(tx, tr.ID) == "rejected" })
	if entries, _ := os.ReadDir(rx.cfg.DestDir); len(entries) != 0 {
		t.Fatalf("no debía guardarse nada")
	}

	// y ahora acepta
	tr, err = tx.startSend(rid)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "solicitud entrante 2", func() bool { rx.mu.Lock(); defer rx.mu.Unlock(); return len(rx.incoming) == 1 })
	rx.mu.Lock()
	in = rx.incoming[0]
	rx.mu.Unlock()
	in.decision <- true
	waitFor(t, "aceptado", func() bool { return transferStatus(tx, tr.ID) == "done" })
	sameContent(t, filepath.Join(src, "x.txt"), filepath.Join(rx.cfg.DestDir, "x.txt"))
}

func TestPathTraversalIsContained(t *testing.T) {
	cases := map[string][]string{
		"../../etc/passwd":       {"etc", "passwd"},
		`..\..\windows\evil.exe`: {"windows", "evil.exe"},
		"/abs/olute.txt":         {"abs", "olute.txt"},
		"C:\\x\\y.txt":           {"C_", "x", "y.txt"},
		"CON":                    {"_CON"},
		"nul.txt":                {"_nul.txt"},
		"a<b>c?.txt":             {"a_b_c_.txt"},
		"fin. ":                  {"fin"},
		"":                       {"archivo"},
		"..":                     {"archivo"},
	}
	for in, want := range cases {
		got := sanitizeRel(in)
		if strings.Join(got, "/") != strings.Join(want, "/") {
			t.Errorf("sanitizeRel(%q) = %v, esperaba %v", in, got, want)
		}
	}
	s := &recvSession{dest: t.TempDir(), top: map[string]string{}}
	s.rels = [][]string{sanitizeRel("../../../x/evil.txt")}
	p, err := s.targetPath(0)
	if err != nil || !strings.HasPrefix(p, s.dest) {
		t.Fatalf("ruta fuera del destino: %q %v", p, err)
	}
}

func TestDiscoveryAndManual(t *testing.T) {
	rx, tx := newTestApp(t, "RX-DISC"), newTestApp(t, "TX-DISC")
	pr, pt := freeUDPPort(t), freeUDPPort(t)
	rx.startDiscovery(pr, fmt.Sprintf("127.0.0.1:%d", pt))
	tx.startDiscovery(pt, fmt.Sprintf("127.0.0.1:%d", pr))
	if !rx.disc.ok || !tx.disc.ok {
		t.Skip("no hay UDP local en este entorno")
	}
	tx.setScanning(true)
	time.Sleep(300 * time.Millisecond)
	if n := len(tx.snapshot().Devices); n != 0 {
		t.Fatalf("no debía ver equipos que no están recibiendo (vio %d)", n)
	}
	rx.setReceiving(true)
	waitFor(t, "ver al receptor", func() bool {
		ds := tx.snapshot().Devices
		return len(ds) == 1 && ds[0].Name == "RX-DISC" && ds[0].Port == rx.peerPort && ds[0].FP == rx.fp
	})
	if tx.snapshot().Devices[0].Addr != "127.0.0.1" {
		t.Fatalf("dirección inesperada")
	}
	rx.setReceiving(false)
	waitFor(t, "dejar de verlo", func() bool { return len(tx.snapshot().Devices) == 0 })

	// por IP escrita a mano
	if err := tx.addManual(fmt.Sprintf("127.0.0.1:%d", rx.peerPort)); err == nil || !strings.Contains(err.Error(), "Recibir") {
		t.Fatalf("esperaba aviso de que no está en modo Recibir, obtuve %v", err)
	}
	rx.setReceiving(true)
	if err := tx.addManual(fmt.Sprintf("127.0.0.1:%d", rx.peerPort)); err != nil {
		t.Fatal(err)
	}
	if ds := tx.snapshot().Devices; len(ds) != 1 || !ds[0].Manual {
		t.Fatalf("no apareció el equipo manual: %+v", ds)
	}
	if err := tx.addManual("127.0.0.1:1"); err == nil {
		t.Fatalf("esperaba error al conectar a un puerto cerrado")
	}
}

func TestCancelBySender(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	link(rx, tx)
	src := t.TempDir()
	write(t, filepath.Join(src, "grande.bin"), 600<<20, 1) // suficiente para alcanzar a cancelar
	tx.addPaths([]string{filepath.Join(src, "grande.bin")})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "empezar", func() bool { return tr.done.Load() > 1<<20 })
	tx.cancelTransfer(tr.ID)
	waitFor(t, "cancelado en el envío", func() bool { return transferStatus(tx, tr.ID) == "canceled" })
	waitFor(t, "cancelado en la recepción", func() bool {
		rx.mu.Lock()
		defer rx.mu.Unlock()
		return len(rx.transfers) == 1 && rx.transfers[0].Status == "canceled"
	})
	waitFor(t, "sin temporales", func() bool {
		entries, _ := os.ReadDir(rx.cfg.DestDir)
		return len(entries) == 0
	})
}

func TestCancelByReceiver(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	link(rx, tx)
	src := t.TempDir()
	write(t, filepath.Join(src, "grande.bin"), 600<<20, 1)
	tx.addPaths([]string{filepath.Join(src, "grande.bin")})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "empezar", func() bool {
		rx.mu.Lock()
		defer rx.mu.Unlock()
		return len(rx.transfers) == 1 && rx.transfers[0].done.Load() > 1<<20
	})
	rx.mu.Lock()
	rid := rx.transfers[0].ID
	rx.mu.Unlock()
	rx.cancelTransfer(rid)
	waitFor(t, "el envío se entera", func() bool { return transferStatus(tx, tr.ID) == "canceled" })
	if e := tx.findTransfer(tr.ID).Err; !strings.Contains(e, "otro equipo") {
		t.Fatalf("mensaje inesperado: %q", e)
	}
	waitFor(t, "sin temporales", func() bool {
		entries, _ := os.ReadDir(rx.cfg.DestDir)
		return len(entries) == 0
	})
}

func TestWrongFingerprintIsRejected(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	tx.seenDevice(&Device{ID: rx.cfg.DeviceID, Name: "RX", Addr: "127.0.0.1", Port: rx.peerPort, FP: strings.Repeat("ab", 32)})
	src := t.TempDir()
	write(t, filepath.Join(src, "x.txt"), 10, 1)
	tx.addPaths([]string{filepath.Join(src, "x.txt")})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "error de huella", func() bool { return transferStatus(tx, tr.ID) == "error" })
	if e := tx.findTransfer(tr.ID).Err; !strings.Contains(e, "identidad") {
		t.Fatalf("mensaje inesperado: %q", e)
	}
	if entries, _ := os.ReadDir(rx.cfg.DestDir); len(entries) != 0 {
		t.Fatalf("no debía llegar nada")
	}
}

func TestIPRankPrefersLanOverVirtual(t *testing.T) {
	lan := ipRank(net.ParseIP("192.168.1.20").To4(), "Wi-Fi")
	office := ipRank(net.ParseIP("10.0.0.5").To4(), "Ethernet")
	wsl := ipRank(net.ParseIP("172.28.0.1").To4(), "vEthernet (WSL)")
	other := ipRank(net.ParseIP("100.64.0.9").To4(), "Ethernet 2")
	if !(lan < office && office < other && other < wsl) {
		t.Fatalf("orden inesperado: lan=%d office=%d other=%d wsl=%d", lan, office, other, wsl)
	}
}

func TestSnapshotListsAreNeverNull(t *testing.T) {
	a := newTestApp(t, "X")
	b, err := json.Marshal(a.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"selection":null`, `"devices":null`, `"incoming":null`, `"transfers":null`, `"ips":null`, `"destOptions":null`} {
		if strings.Contains(string(b), field) {
			t.Fatalf("la interfaz espera listas vacías, no null: %s", field)
		}
	}
}

func TestDuplicateUploadIsRejected(t *testing.T) {
	rx := newTestApp(t, "RX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	client := rx.peerClient(rx.fp)
	defer client.CloseIdleConnections()
	base := fmt.Sprintf("https://127.0.0.1:%d", rx.peerPort)

	body, _ := json.Marshal(offerReq{
		From:  peerInfo{Name: "TX"},
		Files: []offerFile{{Name: "dup.txt", Size: 4}},
	})
	resp, err := client.Post(base+"/v1/offer", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var or offerResp
	_ = json.NewDecoder(resp.Body).Decode(&or)
	resp.Body.Close()

	put := func() int {
		req, _ := http.NewRequest("PUT", base+"/v1/upload/"+or.Session+"/0", bytes.NewReader([]byte("hola")))
		req.ContentLength = 4
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if code := put(); code != 200 {
		t.Fatalf("primera subida = %d, esperaba 200", code)
	}
	if code := put(); code != 409 {
		t.Fatalf("subida duplicada = %d, esperaba 409", code)
	}
}

func TestConcurrentFolderOffersDoNotCollide(t *testing.T) {
	rx := newTestApp(t, "RX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	client := rx.peerClient(rx.fp)
	defer client.CloseIdleConnections()
	base := fmt.Sprintf("https://127.0.0.1:%d", rx.peerPort)

	makeOffer := func() string {
		body, _ := json.Marshal(offerReq{
			From:  peerInfo{Name: "TX"},
			Files: []offerFile{{Name: "Fotos/a.txt", Size: 2}},
		})
		resp, err := client.Post(base+"/v1/offer", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		var or offerResp
		_ = json.NewDecoder(resp.Body).Decode(&or)
		resp.Body.Close()
		return or.Session
	}
	s1 := makeOffer()
	s2 := makeOffer()
	p1, _ := rx.session(s1).targetPath(0)
	p2, _ := rx.session(s2).targetPath(0)
	if p1 == p2 {
		t.Fatalf("dos sesiones simultáneas colisionaron en la misma carpeta: %s", p1)
	}
}

func TestConcurrentStartSendAllowsOnlyOne(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = true
	rx.setReceiving(true)
	link(rx, tx)
	src := t.TempDir()
	write(t, filepath.Join(src, "a.txt"), 10, 1)
	tx.addPaths([]string{filepath.Join(src, "a.txt")})

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := tx.startSend(rx.cfg.DeviceID)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	okCount := 0
	for err := range errs {
		if err == nil {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("esperaba exactamente 1 envío aceptado en concurrencia, hubo %d", okCount)
	}
	// cancelar el envío que quedó esperando confirmación y esperar a que termine limpiamente
	for _, tr := range tx.snapshot().Transfers {
		tx.cancelTransfer(tr.ID)
	}
	waitFor(t, "envío cancelado terminado", func() bool {
		return !tx.hasActiveSend()
	})
}

func netListenLoopback() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

func itoa(n int) string { return fmt.Sprint(n) }

func post(t *testing.T, url, body, origin string) int {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}
