package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// flakyProxy se pone entre dos equipos y, una sola vez, corta o congela la
// conexión que más datos esté enviando. Simula un Wi-Fi que se va un momento.
type flakyProxy struct {
	ln       net.Listener
	target   string
	mode     string // "cut" (cierra) | "stall" (se queda muda sin cerrar)
	cutAfter int64
	fired    atomic.Bool
	up       atomic.Int64 // total de bytes enviados hacia el receptor por todas las conexiones
	quit     chan struct{}
	conns    sync.Map
}

func startFlakyProxy(t *testing.T, target, mode string, cutAfter int64) *flakyProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("sin red local")
	}
	p := &flakyProxy{ln: ln, target: target, mode: mode, cutAfter: cutAfter, quit: make(chan struct{})}
	t.Cleanup(func() {
		close(p.quit)
		ln.Close()
		p.conns.Range(func(k, _ any) bool { k.(net.Conn).Close(); return true })
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *flakyProxy) port() int { return p.ln.Addr().(*net.TCPAddr).Port }

func (p *flakyProxy) serve(c net.Conn) {
	s, err := net.Dial("tcp", p.target)
	if err != nil {
		c.Close()
		return
	}
	p.conns.Store(c, true)
	p.conns.Store(s, true)
	go func() { _, _ = io.Copy(c, s); c.Close() }()
	var connUp int64
	buf := make([]byte, 32<<10)
	for {
		n, err := c.Read(buf)
		if n > 0 {
			connUp += int64(n)
			if p.mode != "" && connUp >= p.cutAfter && p.fired.CompareAndSwap(false, true) {
				if p.mode == "cut" {
					c.Close()
					s.Close()
					return
				}
				<-p.quit // congelado: ni pasa datos ni cierra
				return
			}
			p.up.Add(int64(n))
			if _, werr := s.Write(buf[:n]); werr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	s.Close()
	c.Close()
}

func sendThrough(t *testing.T, rx, tx *App, port int) *Transfer {
	t.Helper()
	tx.seenDevice(&Device{ID: rx.cfg.DeviceID, Name: rx.cfg.DeviceName, Addr: "127.0.0.1", Port: port, FP: rx.fp})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestResumeAfterConnectionCut(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	const size = 12 << 20
	src := t.TempDir()
	write(t, filepath.Join(src, "grande.bin"), size, 5)
	tx.addPaths([]string{filepath.Join(src, "grande.bin")})
	px := startFlakyProxy(t, fmt.Sprintf("127.0.0.1:%d", rx.peerPort), "cut", 6<<20)

	tr := sendThrough(t, rx, tx, px.port())
	waitFor(t, "envío terminado", func() bool { s := transferStatus(tx, tr.ID); return s == "done" || s == "error" })
	if s := transferStatus(tx, tr.ID); s != "done" {
		t.Fatalf("estado = %s (%s)", s, tx.findTransfer(tr.ID).Err)
	}
	if !px.fired.Load() {
		t.Fatalf("la prueba no cortó la conexión")
	}
	sameContent(t, filepath.Join(src, "grande.bin"), filepath.Join(rx.cfg.DestDir, "grande.bin"))
	if got := tr.done.Load(); got != size {
		t.Fatalf("progreso del envío = %d, esperaba %d", got, size)
	}
	// si hubiera reiniciado desde cero, habría mandado más de 18 MB (6 + 12); continuando, poco más de 12
	if up := px.up.Load(); up > size+4<<20 {
		t.Fatalf("se reenvió demasiado (%d bytes): no continuó desde donde quedó", up)
	}
	waitFor(t, "recepción lista", func() bool {
		rx.mu.Lock()
		defer rx.mu.Unlock()
		return len(rx.transfers) == 1 && rx.transfers[0].Status == "done"
	})
	rx.mu.Lock()
	rdone, note := rx.transfers[0].done.Load(), rx.transfers[0].Note
	rx.mu.Unlock()
	if rdone != size || note != "" {
		t.Fatalf("recepción: progreso %d, aviso %q", rdone, note)
	}
	entries, _ := os.ReadDir(rx.cfg.DestDir)
	if len(entries) != 1 {
		t.Fatalf("debía quedar un solo archivo y quedaron %d", len(entries))
	}
}

func TestStalledConnectionReconnects(t *testing.T) {
	oldStall, oldRetry := stallLimit, retryWindow
	stallLimit, retryWindow = 2*time.Second, 30*time.Second
	t.Cleanup(func() { stallLimit, retryWindow = oldStall, oldRetry })

	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	const size = 6 << 20
	src := t.TempDir()
	write(t, filepath.Join(src, "colgado.bin"), size, 7)
	tx.addPaths([]string{filepath.Join(src, "colgado.bin")})
	px := startFlakyProxy(t, fmt.Sprintf("127.0.0.1:%d", rx.peerPort), "stall", 2<<20)

	tr := sendThrough(t, rx, tx, px.port())
	waitFor(t, "envío terminado", func() bool { s := transferStatus(tx, tr.ID); return s == "done" || s == "error" })
	if s := transferStatus(tx, tr.ID); s != "done" {
		t.Fatalf("estado = %s (%s)", s, tx.findTransfer(tr.ID).Err)
	}
	sameContent(t, filepath.Join(src, "colgado.bin"), filepath.Join(rx.cfg.DestDir, "colgado.bin"))
	entries, _ := os.ReadDir(rx.cfg.DestDir)
	if len(entries) != 1 {
		t.Fatalf("debía quedar un solo archivo y quedaron %d", len(entries))
	}
}

func TestGivesUpWhenPeerNeverReturns(t *testing.T) {
	oldStall, oldRetry := stallLimit, retryWindow
	stallLimit, retryWindow = time.Second, 3*time.Second
	t.Cleanup(func() { stallLimit, retryWindow = oldStall, oldRetry })

	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	src := t.TempDir()
	write(t, filepath.Join(src, "x.bin"), 4<<20, 1)
	tx.addPaths([]string{filepath.Join(src, "x.bin")})
	px := startFlakyProxy(t, fmt.Sprintf("127.0.0.1:%d", rx.peerPort), "cut", 1<<20)
	// el receptor desaparece del todo después del corte
	go func() {
		for !px.fired.Load() {
			time.Sleep(5 * time.Millisecond)
		}
		px.ln.Close()
	}()
	tr := sendThrough(t, rx, tx, px.port())
	waitFor(t, "rendirse", func() bool { s := transferStatus(tx, tr.ID); return s == "done" || s == "error" })
	if s := transferStatus(tx, tr.ID); s != "error" {
		t.Fatalf("estado = %s, esperaba error", s)
	}
}

func TestOffsetMismatchIsReported(t *testing.T) {
	rx := newTestApp(t, "RX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	tx := newTestApp(t, "TX")
	c := tx.peerClient(rx.fp)
	base := fmt.Sprintf("https://127.0.0.1:%d", rx.peerPort)
	body := `{"from":{"id":"x","name":"TX"},"files":[{"name":"a.bin","size":1048576,"mtime":0}]}`
	resp, err := c.Post(base+"/v1/offer", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var or offerResp
	if err := json.Unmarshal(raw, &or); err != nil || or.Session == "" || !or.Resume {
		t.Fatalf("oferta: %s %v", raw, err)
	}
	// dice que continúa desde el byte 500, pero el receptor no tiene nada guardado
	req, _ := http.NewRequest("PUT", base+"/v1/upload/"+or.Session+"/0", strings.NewReader(strings.Repeat("x", 1048576-500)))
	req.Header.Set(offsetHeader, "500")
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 409 || !strings.Contains(string(raw), `"error":"offset"`) {
		t.Fatalf("esperaba 409 por desfase, obtuve %d %s", resp.StatusCode, raw)
	}
	// y con un desfase imposible (más allá del final) se rechaza
	req, _ = http.NewRequest("PUT", base+"/v1/upload/"+or.Session+"/0", strings.NewReader(""))
	req.Header.Set(offsetHeader, "99999999")
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("desfase imposible = %d, esperaba 400", resp.StatusCode)
	}
}

func TestParallelSmallFiles(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	link(rx, tx)
	src := t.TempDir()
	var total int64
	for i := 0; i < 240; i++ {
		sz := 1000 + (i*7919)%60000
		total += int64(sz)
		write(t, filepath.Join(src, "lote", fmt.Sprintf("d%d", i%9), fmt.Sprintf("f%03d.dat", i)), sz, byte(i))
	}
	tx.addPaths([]string{filepath.Join(src, "lote")})
	waitFor(t, "carpeta calculada", func() bool { return tx.snapshot().Selection[0].Ready })
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "envío terminado", func() bool { s := transferStatus(tx, tr.ID); return s == "done" || s == "error" })
	if s := transferStatus(tx, tr.ID); s != "done" {
		t.Fatalf("estado = %s (%s)", s, tx.findTransfer(tr.ID).Err)
	}
	if tr.done.Load() != total || int(tr.filesDone.Load()) != 240 {
		t.Fatalf("progreso %d/%d, archivos %d/240", tr.done.Load(), total, tr.filesDone.Load())
	}
	got := 0
	_ = filepath.WalkDir(filepath.Join(rx.cfg.DestDir, "lote"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			got++
			rel, _ := filepath.Rel(filepath.Join(rx.cfg.DestDir, "lote"), p)
			sameContent(t, filepath.Join(src, "lote", rel), p)
		}
		return nil
	})
	if got != 240 {
		t.Fatalf("llegaron %d de 240 archivos", got)
	}
}

func TestSameSanitizedNamesDoNotOverwriteEachOther(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	link(rx, tx)
	src := t.TempDir()
	// en Windows "a<b.txt" y "a>b.txt" quedan ambos como "a_b.txt"
	write(t, filepath.Join(src, "a<b.txt"), 300<<10, 1)
	write(t, filepath.Join(src, "a>b.txt"), 300<<10, 2)
	write(t, filepath.Join(src, "a?b.txt"), 300<<10, 3)
	tx.addPaths([]string{filepath.Join(src, "a<b.txt"), filepath.Join(src, "a>b.txt"), filepath.Join(src, "a?b.txt")})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "envío terminado", func() bool { s := transferStatus(tx, tr.ID); return s == "done" || s == "error" })
	if s := transferStatus(tx, tr.ID); s != "done" {
		t.Fatalf("estado = %s (%s)", s, tx.findTransfer(tr.ID).Err)
	}
	entries, _ := os.ReadDir(rx.cfg.DestDir)
	if len(entries) != 3 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("debían llegar 3 archivos distintos y llegaron %v", names)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatalf("quedó un temporal: %s", e.Name())
		}
	}
}

func TestNoSpaceIsRefusedEarly(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	rx.freeFn = func(string) (int64, error) { return 10 << 20, nil } // 10 MB libres
	link(rx, tx)
	src := t.TempDir()
	write(t, filepath.Join(src, "enorme.bin"), 20<<20, 1)
	tx.addPaths([]string{filepath.Join(src, "enorme.bin")})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "rechazo por espacio", func() bool { return transferStatus(tx, tr.ID) == "error" })
	if e := tx.findTransfer(tr.ID).Err; !strings.Contains(e, "No alcanza el espacio") || !strings.Contains(e, "20.0 MB") {
		t.Fatalf("mensaje inesperado: %q", e)
	}
	if entries, _ := os.ReadDir(rx.cfg.DestDir); len(entries) != 0 {
		t.Fatalf("no debía guardarse nada")
	}
	rx.mu.Lock()
	defer rx.mu.Unlock()
	if len(rx.transfers) != 1 || rx.transfers[0].Status != "error" || !strings.Contains(rx.transfers[0].Err, "No hay espacio") {
		t.Fatalf("el receptor debía anotar el fallo: %+v", rx.transfers)
	}
}

func TestFileChangedWhileSendingIsExplained(t *testing.T) {
	old := slowKBps
	slowKBps = 400 // unos 2,5 s para 1 MB: da tiempo a modificar el archivo
	t.Cleanup(func() { slowKBps = old })
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	link(rx, tx)
	src := t.TempDir()
	p := filepath.Join(src, "cambia.bin")
	write(t, p, 1<<20, 1)
	tx.addPaths([]string{p})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "empezar", func() bool { return tr.done.Load() > 20<<10 })
	if err := os.Truncate(p, 100<<10); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "fin", func() bool { s := transferStatus(tx, tr.ID); return s == "done" || s == "error" })
	if s := transferStatus(tx, tr.ID); s != "error" {
		t.Fatalf("estado = %s, esperaba error", s)
	}
	if e := tx.findTransfer(tr.ID).Err; !strings.Contains(e, "cambió mientras se enviaba") {
		t.Fatalf("mensaje inesperado: %q", e)
	}
	waitFor(t, "sin temporales", func() bool {
		entries, _ := os.ReadDir(rx.cfg.DestDir)
		return len(entries) == 0
	})
}
