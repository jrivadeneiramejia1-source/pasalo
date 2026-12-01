package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// memSignal implementa signalTransport en memoria para pruebas 100% offline con WebRTC real.
type memSignal struct {
	mu     sync.Mutex
	topics map[string][]string
	subs   map[string][]chan string
}

func newMemSignal() *memSignal {
	return &memSignal{
		topics: map[string][]string{},
		subs:   map[string][]chan string{},
	}
}

func (m *memSignal) publish(ctx context.Context, topic, payload string) error {
	m.mu.Lock()
	m.topics[topic] = append(m.topics[topic], payload)
	chs := append([]chan string(nil), m.subs[topic]...)
	m.mu.Unlock()
	for _, ch := range chs {
		select {
		case ch <- payload:
		default:
		}
	}
	return nil
}

func (m *memSignal) subscribe(ctx context.Context, topic string, since time.Duration, onMsg func(payload string)) error {
	ch := make(chan string, 16)
	m.mu.Lock()
	past := append([]string(nil), m.topics[topic]...)
	m.subs[topic] = append(m.subs[topic], ch)
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		list := m.subs[topic]
		for i, c := range list {
			if c == ch {
				m.subs[topic] = append(list[:i], list[i+1:]...)
				break
			}
		}
		m.mu.Unlock()
	}()

	for _, p := range past {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		onMsg(p)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case p := <-ch:
			onMsg(p)
		}
	}
}

func TestShareCodeNormalizationAndCrypto(t *testing.T) {
	code := generateShareCode()
	if !looksLikeShareCode(code) {
		t.Fatalf("código generado inválido: %q", code)
	}
	if got := normalizeShareCode("Código: 482 Sól Mar"); got != "482-sol-mar" {
		t.Fatalf("normalizeShareCode = %q, esperaba 482-sol-mar", got)
	}
	if !looksLikeShareCode("482 sol mar") {
		t.Fatalf("esperaba looksLikeShareCode true para '482 sol mar'")
	}

	room1, key1 := deriveCodeKeys("482-sol-mar")
	room2, key2 := deriveCodeKeys("482 SOL MAR")
	if room1 != room2 || key1 != key2 {
		t.Fatalf("claves derivadas deberían coincidir tras normalización")
	}
	sealed, err := sealSignal(key1, []byte(`{"hola":"mundo"}`))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := openSignal(key1, sealed)
	if err != nil || string(plain) != `{"hola":"mundo"}` {
		t.Fatalf("openSignal = (%q, %v)", string(plain), err)
	}
	_, wrongKey := deriveCodeKeys("999-mar-sol")
	if _, err := openSignal(wrongKey, sealed); err == nil {
		t.Fatalf("openSignal debería rechazar clave incorrecta")
	}
}

func TestP2PCodeEndToEndTransferZeroAccount(t *testing.T) {
	oldChunk := transferChunkSize
	transferChunkSize = 512 << 10 // 512 KiB -> varios bloques en paralelo sobre WebRTC+yamux
	defer func() { transferChunkSize = oldChunk }()

	sig := newMemSignal()
	tx := newTestApp(t, "EmisorBogota")
	rx := newTestApp(t, "ReceptorRiohacha")
	tx.p2p.sig = sig
	rx.p2p.sig = sig
	tx.p2p.iceServers = nil
	rx.p2p.iceServers = nil

	rx.setAskConfirm(false)
	rx.setReceiving(true)

	code := rx.p2p.snapshot().Code
	if code == "" {
		t.Fatalf("esperaba código P2P generado automáticamente al entrar en Recibir")
	}

	// Emisor conecta usando SOLO el código corto (sin cuentas, sin IP, sin LAN)
	dev, err := tx.connectByCode(code)
	if err != nil {
		t.Fatalf("connectByCode(%q): %v", code, err)
	}
	if dev.P2PCode != code || dev.Name != "ReceptorRiohacha" {
		t.Fatalf("device inesperado: %+v", dev)
	}

	// Enviar un archivo multi-bloque de 2.5 MiB sobre el túnel WebRTC P2P real
	srcDir := t.TempDir()
	fPath := filepath.Join(srcDir, "video-prueba.bin")
	payload := make([]byte, (2<<20)+(512<<10))
	for i := range payload {
		payload[i] = byte((i*73 + 19) & 0xff)
	}
	if err := os.WriteFile(fPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	tx.addPaths([]string{fPath})

	tr, err := tx.startSend(dev.ID)
	if err != nil {
		t.Fatalf("startSend por P2P: %v", err)
	}
	waitFor(t, "envío P2P por código completado", func() bool {
		st := transferStatus(tx, tr.ID)
		return st == "done" || st == "error" || st == "canceled"
	})
	if st := transferStatus(tx, tr.ID); st != "done" {
		t.Fatalf("estado P2P = %s (%s)", st, tx.findTransfer(tr.ID).Err)
	}
	sameContent(t, fPath, filepath.Join(rx.cfg.DestDir, "video-prueba.bin"))
}
