package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPauseAndResumeSend(t *testing.T) {
	oldChunk := transferChunkSize
	transferChunkSize = 512 << 10 // 512 KiB
	defer func() { transferChunkSize = oldChunk }()

	tx := newTestApp(t, "EmisorPausa")
	rx := newTestApp(t, "ReceptorPausa")
	rx.setAskConfirm(false)
	rx.setReceiving(true)

	// Limitar velocidad a 2 MB/s para poder pausar con seguridad a mitad del envío
	tx.setMaxSpeed(2)

	srcDir := t.TempDir()
	big := filepath.Join(srcDir, "pausable.bin")
	data := make([]byte, 3<<20) // 3 MiB -> 6 bloques
	for i := range data {
		data[i] = byte((i*37 + 11) & 0xff)
	}
	if err := os.WriteFile(big, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if n := tx.addPaths([]string{big}); n != 1 {
		t.Fatalf("addPaths = %d, esperaba 1", n)
	}
	if err := tx.addManual(fmt.Sprintf("127.0.0.1:%d", rx.peerPort)); err != nil {
		t.Fatal(err)
	}
	tx.mu.Lock()
	var devID string
	for id := range tx.devices {
		devID = id
	}
	tx.mu.Unlock()

	tr, err := tx.startSend(devID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "envío en curso con progreso", func() bool {
		return transferStatus(tx, tr.ID) == "active" && tr.done.Load() >= 256<<10
	})

	if err := tx.pauseTransfer(tr.ID); err != nil {
		t.Fatalf("pauseTransfer: %v", err)
	}
	waitFor(t, "estado paused", func() bool {
		return transferStatus(tx, tr.ID) == "paused"
	})

	// Verificar que snapshot reporta CanResume = true
	snap := tx.snapshot()
	found := false
	for _, tv := range snap.Transfers {
		if tv.ID == tr.ID {
			found = true
			if !tv.CanResume {
				t.Fatalf("esperaba CanResume = true cuando está pausado")
			}
		}
	}
	if !found {
		t.Fatalf("no encontré la transferencia %s en snapshot", tr.ID)
	}

	// Quitar límite y reanudar
	tx.setMaxSpeed(0)
	if err := tx.resumeTransfer(tr.ID); err != nil {
		t.Fatalf("resumeTransfer: %v", err)
	}
	waitFor(t, "envío completado tras reanudar", func() bool {
		st := transferStatus(tx, tr.ID)
		return st == "done" || st == "error" || st == "canceled"
	})
	if st := transferStatus(tx, tr.ID); st != "done" {
		t.Fatalf("estado final = %s (%s)", st, tx.findTransfer(tr.ID).Err)
	}
	sameContent(t, big, filepath.Join(rx.cfg.DestDir, "pausable.bin"))
}

func TestSpeedLimitSettingAndThrottle(t *testing.T) {
	a := newTestApp(t, "LimiteVel")
	a.setMaxSpeed(5)
	snap := a.snapshot()
	if snap.MaxSpeedMBps != 5 {
		t.Fatalf("MaxSpeedMBps = %d, esperaba 5", snap.MaxSpeedMBps)
	}
	// Persistido en config.json
	cfg := loadConfig(a.dataDir)
	if cfg.MaxSpeedMBps != 5 {
		t.Fatalf("config.MaxSpeedMBps = %d, esperaba 5", cfg.MaxSpeedMBps)
	}

	// Throttle con contexto cancelable debe respetar cancelación inmediata
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	a.throttle(ctx, 10<<20)
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("throttle no respetó ctx.Done() rápido: %v", time.Since(start))
	}

	// Throttle real de ~1 MiB a 5 MiB/s debería tardar >= 150ms en la segunda llamada
	a.rateMu.Lock()
	a.rateNext = time.Time{}
	a.rateMu.Unlock()
	t0 := time.Now()
	a.throttle(context.Background(), 1<<20) // reserva 200ms hacia adelante
	a.throttle(context.Background(), 1<<20) // espera esos ~200ms
	if d := time.Since(t0); d < 120*time.Millisecond {
		t.Fatalf("esperaba throttling >= 120ms, tardó %v", d)
	}
}

func TestUISettingsAndDropFilesEndpoint(t *testing.T) {
	a := newTestApp(t, "UIServ")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tok := "test-token-123"
	ui := newUIServer(a, tok)
	ui.serve(ln)
	base := fmt.Sprintf("http://127.0.0.1:%d", ui.port)

	// 1. POST /api/settings con maxSpeedMBps y muteSound
	req, _ := http.NewRequest("POST", base+"/api/settings", strings.NewReader(`{"maxSpeedMBps":25,"muteSound":true}`))
	req.Header.Set("X-Pasalo-Token", tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("POST /api/settings = %d", resp.StatusCode)
	}

	// 2. GET /api/state refleja los ajustes
	req, _ = http.NewRequest("GET", base+"/api/state", nil)
	req.Header.Set("X-Pasalo-Token", tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var st State
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if st.MaxSpeedMBps != 25 || !st.MuteSound {
		t.Fatalf("state settings = (%d, %v), esperaba (25, true)", st.MaxSpeedMBps, st.MuteSound)
	}

	// 3. POST /api/files/drop sube archivo y lo agrega a selection
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "nota-prueba.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("contenido arrastrado de prueba"))
	mw.Close()

	req, _ = http.NewRequest("POST", base+"/api/files/drop", &body)
	req.Header.Set("X-Pasalo-Token", tok)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var dropResp struct {
		OK    bool `json:"ok"`
		Added int  `json:"added"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&dropResp); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || !dropResp.OK || dropResp.Added != 1 {
		t.Fatalf("dropResp = (%d, %+v)", resp.StatusCode, dropResp)
	}

	snap := a.snapshot()
	if len(snap.Selection) != 1 || snap.Selection[0].Name != "nota-prueba.txt" {
		t.Fatalf("selection tras drop = %+v", snap.Selection)
	}
	// Limpiar carpeta temporal creada por el test
	_ = os.RemoveAll(filepath.Dir(snap.Selection[0].Path))
}

func TestCancelPausedTransfer(t *testing.T) {
	oldChunk := transferChunkSize
	transferChunkSize = 512 << 10
	defer func() { transferChunkSize = oldChunk }()

	tx := newTestApp(t, "EmisorCancelaPausa")
	rx := newTestApp(t, "ReceptorCancelaPausa")
	rx.setAskConfirm(false)
	rx.setReceiving(true)
	tx.setMaxSpeed(2)

	srcDir := t.TempDir()
	big := filepath.Join(srcDir, "cancelar-pausa.bin")
	data := make([]byte, 3<<20)
	if err := os.WriteFile(big, data, 0o644); err != nil {
		t.Fatal(err)
	}
	tx.addPaths([]string{big})
	if err := tx.addManual(fmt.Sprintf("127.0.0.1:%d", rx.peerPort)); err != nil {
		t.Fatal(err)
	}
	tx.mu.Lock()
	var devID string
	for id := range tx.devices {
		devID = id
	}
	tx.mu.Unlock()

	tr, err := tx.startSend(devID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "envío activo", func() bool {
		return transferStatus(tx, tr.ID) == "active" && tr.done.Load() >= 256<<10
	})
	if err := tx.pauseTransfer(tr.ID); err != nil {
		t.Fatalf("pauseTransfer: %v", err)
	}
	waitFor(t, "pausado", func() bool {
		return transferStatus(tx, tr.ID) == "paused"
	})

	// Cancelar mientras está pausado debe pasar inmediatamente a "canceled"
	tx.cancelTransfer(tr.ID)
	waitFor(t, "cancelado tras pausa", func() bool {
		return transferStatus(tx, tr.ID) == "canceled"
	})
}

func TestCrossNetworkDiscoveryLogic(t *testing.T) {
	if h, p := parseHostPort("Por Internet: 100.88.1.2:47625"); h != "100.88.1.2" || p != 47625 {
		t.Fatalf("parseHostPort remoto = (%q, %d)", h, p)
	}
	if h, p := parseHostPort("Solo mismo Wi-Fi: 192.168.1.50"); h != "192.168.1.50" || p != 0 {
		t.Fatalf("parseHostPort lan = (%q, %d)", h, p)
	}
	if !isPrivateLANIP("192.168.1.25") || !isPrivateLANIP("10.0.0.5") || isPrivateLANIP("100.88.1.2") {
		t.Fatalf("isPrivateLANIP dio resultado incorrecto")
	}
	if !isTailscaleHost("100.88.1.2") || !isTailscaleHost("fd7a:115c:a1e0::1") || !isTailscaleHost("pasalo-bogota") {
		t.Fatalf("isTailscaleHost dio resultado incorrecto")
	}

	// Diagnóstico claro al escribir IP de otro Wi-Fi (192.168.x.x) o 100.x.y.z con Por Internet apagado
	a := newTestApp(t, "DiagRed")
	if err := a.addManual("100.64.254.254:47699"); err == nil || !strings.Contains(err.Error(), "Activar por Internet") {
		t.Fatalf("esperaba guía de Activar por Internet para 100.x.y.z, obtuve: %v", err)
	}
	if err := a.addManual("192.168.254.254:47699"); err == nil || !strings.Contains(err.Error(), "Wi-Fi local") {
		t.Fatalf("esperaba aviso de Wi-Fi local para 192.168.x.x, obtuve: %v", err)
	}
}
