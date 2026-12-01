package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWebShareQRDownloadZipUploadAndText(t *testing.T) {
	a := newTestApp(t, "PC-QR")
	defer a.webShare.stop()

	srcDir := t.TempDir()
	f1 := filepath.Join(srcDir, "documento.txt")
	sub := filepath.Join(srcDir, "fotos")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	f2 := filepath.Join(sub, "playa.txt")
	if err := os.WriteFile(f1, []byte("hola desde pc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("foto simulada"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.addPaths([]string{f1, sub})

	if err := a.webShare.start(); err != nil {
		t.Fatalf("webShare.start: %v", err)
	}
	infos := []localIPInfo{
		{IP: "127.0.0.1", Name: "Wi-Fi", Rank: 0},
		{IP: "192.168.56.1", Name: "VirtualBox", Rank: 4},
	}
	view := a.webShare.snapshot(infos, "")
	if !view.Active || view.URL == "" || !strings.HasPrefix(view.QRSvg, "<svg ") || len(view.Endpoints) != 2 {
		t.Fatalf("vista webShare inesperada: active=%v url=%q eps=%d svgLen=%d", view.Active, view.URL, len(view.Endpoints), len(view.QRSvg))
	}

	// Token inválido debe ser rechazado con 403
	badURL := fmt.Sprintf("http://127.0.0.1:%d/s/token-invalido/api/state", view.Port)
	resp, err := http.Get(badURL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("token inválido = %d, esperaba 403", resp.StatusCode)
	}

	// Página HTML del portal móvil (sin barra y con barra final "/")
	for _, u := range []string{view.URL, view.URL + "/"} {
		resp, err = http.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		pageBytes, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(pageBytes), "PC-QR") {
			t.Fatalf("página móvil (%s) = %d, no contiene nombre del equipo", u, resp.StatusCode)
		}
	}

	// Cambiar IP seleccionada actualiza URL y endpoint seleccionado
	a.webShare.selectIP("192.168.56.1")
	v2 := a.webShare.snapshot(infos, "")
	if !strings.Contains(v2.URL, "192.168.56.1") || !v2.Endpoints[1].Selected {
		t.Fatalf("selectIP no actualizó endpoint principal: %+v", v2.Endpoints)
	}
	a.webShare.selectIP("127.0.0.1")

	// ipRank debe relegar VirtualBox/macOS bridge/Tailscale detrás de Wi-Fi doméstico
	if ipRank(net.ParseIP("192.168.1.20").To4(), "Wi-Fi") >= ipRank(net.ParseIP("192.168.56.1").To4(), "Ethernet 2") {
		t.Fatalf("esperaba que Wi-Fi 192.168.1.20 tenga mejor prioridad que VirtualBox 192.168.56.1")
	}
	if ipRank(net.ParseIP("192.168.1.20").To4(), "en0") >= ipRank(net.ParseIP("192.168.64.1").To4(), "bridge100") {
		t.Fatalf("esperaba que en0 tenga mejor prioridad que bridge100")
	}
	if ipRank(net.ParseIP("192.168.1.20").To4(), "en0") >= ipRank(net.ParseIP("100.88.1.2").To4(), "utun4") {
		t.Fatalf("esperaba que en0 tenga mejor prioridad que CGNAT/Tailscale")
	}

	// Estado JSON con los 2 archivos expandidos
	resp, err = http.Get(view.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var stResp struct {
		Device string         `json:"device"`
		Files  []webShareFile `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&stResp); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || len(stResp.Files) != 2 {
		t.Fatalf("api/state = (%d, %+v), esperaba 2 archivos", resp.StatusCode, stResp)
	}

	// Descarga individual
	resp, err = http.Get(view.URL + "/api/download/0")
	if err != nil {
		t.Fatal(err)
	}
	dl0, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(dl0) != "hola desde pc" {
		t.Fatalf("download/0 = (%d, %q)", resp.StatusCode, string(dl0))
	}

	// Descarga combinada en .zip al vuelo
	resp, err = http.Get(view.URL + "/api/download-all")
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("download-all = %d", resp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("zip inválido: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("zip tiene %d archivos, esperaba 2", len(zr.File))
	}

	// Subida desde celular con path traversal neutralizado y preservación de mtime
	wantMTime := time.Date(2022, 8, 15, 14, 30, 0, 0, time.UTC)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("mtime", fmt.Sprintf("%d", wantMTime.UnixMilli()))
	fw, err := mw.CreateFormFile("file", "../../foto-celular.jpg")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("contenido foto celular"))
	mw.Close()

	resp, err = http.Post(view.URL+"/api/upload", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("upload móvil = %d, esperaba 200", resp.StatusCode)
	}
	dstFile := filepath.Join(a.cfg.DestDir, "foto-celular.jpg")
	gotData, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatalf("archivo subido no encontrado en destino seguro: %v", err)
	}
	if string(gotData) != "contenido foto celular" {
		t.Fatalf("contenido subido = %q", string(gotData))
	}
	if st, err := os.Stat(dstFile); err != nil || st.ModTime().Unix() != wantMTime.Unix() {
		t.Fatalf("mtime no preservado: got=%v want=%v", st.ModTime(), wantMTime)
	}

	// Texto rápido enviado desde el celular
	resp, err = http.Post(view.URL+"/api/text", "application/json", strings.NewReader(`{"text":"https://ejemplo.com/clave"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("api/text móvil = %d, esperaba 200", resp.StatusCode)
	}
	snap := a.snapshot()
	if len(snap.Notes) == 0 || snap.Notes[0].Text != "https://ejemplo.com/clave" {
		t.Fatalf("notes tras envío móvil = %+v", snap.Notes)
	}

	// Rotar token invalida la URL anterior
	oldURL := view.URL
	if err := a.webShare.rotate(); err != nil {
		t.Fatal(err)
	}
	resp, err = http.Get(oldURL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("URL antigua tras rotate = %d, esperaba 403", resp.StatusCode)
	}
}

func TestTrustedPeerAutoAcceptsWithMutualTLS(t *testing.T) {
	tx := newTestApp(t, "Mac-Emisor")
	rx := newTestApp(t, "Win-Receptor")
	rx.setAskConfirm(true)
	rx.setReceiving(true)

	src := filepath.Join(t.TempDir(), "uno.txt")
	if err := os.WriteFile(src, []byte("primer envio"), 0o644); err != nil {
		t.Fatal(err)
	}
	tx.addPaths([]string{src})
	if err := tx.addManual(fmt.Sprintf("127.0.0.1:%d", rx.peerPort)); err != nil {
		t.Fatal(err)
	}
	var devID string
	tx.mu.Lock()
	for id := range tx.devices {
		devID = id
	}
	tx.mu.Unlock()

	// Servir UI de rx para responder con trust=true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ui := newUIServer(rx, "tok-trust")
	ui.serve(ln)
	base := fmt.Sprintf("http://127.0.0.1:%d", ui.port)

	// 1er envío: debe pedir confirmación con CanTrust=true y FP == tx.fp
	tr1, err := tx.startSend(devID)
	if err != nil {
		t.Fatal(err)
	}
	var incID string
	waitFor(t, "solicitud entrante con CanTrust", func() bool {
		rx.mu.Lock()
		defer rx.mu.Unlock()
		if len(rx.incoming) == 0 {
			return false
		}
		if !rx.incoming[0].CanTrust || rx.incoming[0].FP != tx.fp {
			return false
		}
		incID = rx.incoming[0].ID
		return true
	})

	// Aceptar marcando trust=true
	req, _ := http.NewRequest("POST", base+"/api/incoming/respond",
		strings.NewReader(fmt.Sprintf(`{"id":%q,"accept":true,"trust":true}`, incID)))
	req.Header.Set("X-Pasalo-Token", "tok-trust")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("respond trust = %d", resp.StatusCode)
	}

	waitFor(t, "primer envío completado", func() bool {
		return transferStatus(tx, tr1.ID) == "done"
	})

	if !rx.isTrustedPeer(tx.fp) {
		t.Fatalf("esperaba que tx.fp estuviera en TrustedPeers")
	}
	// Persistido en config.json
	cfg := loadConfig(rx.dataDir)
	if len(cfg.TrustedPeers) != 1 || cfg.TrustedPeers[0].FP != tx.fp {
		t.Fatalf("TrustedPeers persistido = %+v", cfg.TrustedPeers)
	}

	// 2do envío: debe auto-aceptarse SIN solicitud entrante aunque AskConfirm siga true
	src2 := filepath.Join(t.TempDir(), "dos.txt")
	if err := os.WriteFile(src2, []byte("segundo envio automatico"), 0o644); err != nil {
		t.Fatal(err)
	}
	tx.clearSelection()
	tx.addPaths([]string{src2})
	tr2, err := tx.startSend(devID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "segundo envío auto-aceptado", func() bool {
		st := transferStatus(tx, tr2.ID)
		return st == "done" || st == "error" || st == "rejected"
	})
	if st := transferStatus(tx, tr2.ID); st != "done" {
		t.Fatalf("segundo envío = %s, esperaba done automático", st)
	}
	sameContent(t, src2, filepath.Join(rx.cfg.DestDir, "dos.txt"))

	// Quitar de confianza debe volver a requerir confirmación
	rx.removeTrustedPeer(tx.fp)
	if rx.isTrustedPeer(tx.fp) {
		t.Fatalf("tx.fp debía haberse quitado de TrustedPeers")
	}
}

func TestPersistentHistoryAndOriginalMTime(t *testing.T) {
	tx := newTestApp(t, "HistTx")
	rx := newTestApp(t, "HistRx")
	rx.setAskConfirm(false)
	rx.setReceiving(true)

	src := filepath.Join(t.TempDir(), "antiguo.txt")
	if err := os.WriteFile(src, []byte("contenido historico"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Date(2021, 5, 10, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(src, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	tx.addPaths([]string{src})
	if err := tx.addManual(fmt.Sprintf("127.0.0.1:%d", rx.peerPort)); err != nil {
		t.Fatal(err)
	}
	var devID string
	tx.mu.Lock()
	for id := range tx.devices {
		devID = id
	}
	tx.mu.Unlock()

	tr, err := tx.startSend(devID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "envío histórico terminado", func() bool {
		return transferStatus(tx, tr.ID) == "done"
	})

	dst := filepath.Join(rx.cfg.DestDir, "antiguo.txt")
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Unix() != oldTime.Unix() {
		t.Fatalf("mtime recibido = %v, esperaba %v", info.ModTime(), oldTime)
	}

	// Reabrir App sobre el mismo dataDir debe recuperar el historial guardado
	reloaded := newApp(rx.dataDir)
	defer reloaded.webShare.stop()
	snap := reloaded.snapshot()
	if len(snap.Transfers) == 0 || snap.Transfers[0].Status != "done" || snap.Transfers[0].Peer != "HistTx" {
		t.Fatalf("historial recargado inesperado: %+v", snap.Transfers)
	}
}

func TestQuickTextPeerTransfer(t *testing.T) {
	tx := newTestApp(t, "TextoTx")
	rx := newTestApp(t, "TextoRx")
	rx.setReceiving(true)

	if err := tx.addManual(fmt.Sprintf("127.0.0.1:%d", rx.peerPort)); err != nil {
		t.Fatal(err)
	}
	var devID string
	tx.mu.Lock()
	for id := range tx.devices {
		devID = id
	}
	tx.mu.Unlock()

	// Con rx en modo Recibir debe llegar el texto
	if err := tx.sendTextToDevice(devID, "Hola desde Mac -> Windows"); err != nil {
		t.Fatalf("sendTextToDevice: %v", err)
	}
	snap := rx.snapshot()
	if len(snap.Notes) != 1 || snap.Notes[0].Text != "Hola desde Mac -> Windows" || snap.Notes[0].From != "TextoTx" {
		t.Fatalf("notas en rx = %+v", snap.Notes)
	}

	// Con rx fuera de Recibir debe rechazarse
	rx.setReceiving(false)
	if err := tx.sendTextToDevice(devID, "no debe pasar"); err == nil {
		t.Fatalf("esperaba error cuando rx no está en modo Recibir")
	}
}
