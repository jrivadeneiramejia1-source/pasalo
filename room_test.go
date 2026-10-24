package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type phoneT struct {
	t    *testing.T
	a    *App
	c    *http.Client
	base string
	id   string
	name string
	next int
}

func newPhoneT(t *testing.T, a *App, name string) *phoneT {
	p := &phoneT{t: t, a: a, c: phoneClient(), base: phoneBase(a)}
	var out struct{ ID, Name, IP string }
	p.postJSON("api/room/join", map[string]string{"name": name}, &out)
	if out.IP != "" { // desde 127.0.0.1 no hay dirección de red local que ofrecer
		t.Fatalf("la sala no debía ofrecer una IP que no es de la red local: %q", out.IP)
	}
	p.id, p.name = out.ID, out.Name
	return p
}

func (p *phoneT) postJSON(path string, body, out any) int {
	p.t.Helper()
	b, _ := json.Marshal(body)
	resp, err := p.c.Post(p.base+path, "application/json", bytes.NewReader(b))
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil {
		_ = json.Unmarshal(raw, out)
	}
	return resp.StatusCode
}

func (p *phoneT) get(path string) (int, []byte) {
	p.t.Helper()
	resp, err := p.c.Get(p.base + path)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

type polled struct {
	Msgs []roomMsg `json:"msgs"`
	Next int       `json:"next"`
}

func (p *phoneT) poll() polled {
	p.t.Helper()
	code, raw := p.get(fmt.Sprintf("api/room/poll?id=%s&after=%d", p.id, p.next))
	if code != 200 {
		p.t.Fatalf("poll = %d %s", code, raw)
	}
	var out polled
	_ = json.Unmarshal(raw, &out)
	p.next = out.Next
	return out
}

func TestRoomJoinListAndSignaling(t *testing.T) {
	old := pollWait
	pollWait = 600 * time.Millisecond
	t.Cleanup(func() { pollWait = old })
	a := newTestApp(t, "PC")
	ana := newPhoneT(t, a, "iPhone de Ana")
	luis := newPhoneT(t, a, "iPhone de Ana") // mismo nombre
	if luis.name != "iPhone de Ana (2)" {
		t.Fatalf("nombre repetido sin distinguir: %q", luis.name)
	}
	code, raw := ana.get("api/room/peers?id=" + ana.id)
	var pl struct {
		Peers []struct{ ID, Name string } `json:"peers"`
	}
	_ = json.Unmarshal(raw, &pl)
	if code != 200 || len(pl.Peers) != 1 || pl.Peers[0].ID != luis.id {
		t.Fatalf("lista de la sala: %d %s", code, raw)
	}
	if names := a.snapshot().Phone.Peers; len(names) != 2 {
		t.Fatalf("el computador debía ver 2 teléfonos: %v", names)
	}
	if code, _ := ana.get("api/room/peers?id=nadie"); code != 404 {
		t.Fatalf("un desconocido debía recibir 404, recibió %d", code)
	}

	// sin mensajes, el sondeo espera y vuelve vacío
	start := time.Now()
	if m := luis.poll(); len(m.Msgs) != 0 || time.Since(start) < 500*time.Millisecond {
		t.Fatalf("sondeo vacío inesperado: %+v (%v)", m, time.Since(start))
	}
	// un mensaje que llega mientras espera lo despierta enseguida
	done := make(chan polled, 1)
	go func() { done <- luis.poll() }()
	time.Sleep(150 * time.Millisecond)
	sdp := json.RawMessage(`{"sdp":"v=0 ..."}`)
	if code := ana.postJSON("api/room/send", map[string]any{"from": ana.id, "to": luis.id, "kind": "p2p-offer", "data": sdp}, nil); code != 200 {
		t.Fatalf("send = %d", code)
	}
	select {
	case m := <-done:
		if len(m.Msgs) != 1 || m.Msgs[0].Kind != "p2p-offer" || m.Msgs[0].From != ana.id || m.Msgs[0].FromName != "iPhone de Ana" || string(m.Msgs[0].Data) != string(sdp) {
			t.Fatalf("mensaje inesperado: %+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("el mensaje no despertó el sondeo")
	}
	// ya entregado: no se repite
	if m := luis.poll(); len(m.Msgs) != 0 {
		t.Fatalf("mensaje repetido: %+v", m)
	}
	// tipos de mensaje no permitidos, destinos que no existen
	if code := ana.postJSON("api/room/send", map[string]any{"from": ana.id, "to": luis.id, "kind": "relay-ready", "data": 1}, nil); code != 400 {
		t.Fatalf("tipo falso = %d", code)
	}
	if code := ana.postJSON("api/room/send", map[string]any{"from": ana.id, "to": "fantasma", "kind": "p2p-offer", "data": 1}, nil); code != 404 {
		t.Fatalf("destino inexistente = %d", code)
	}
	if code := ana.postJSON("api/room/send", map[string]any{"from": "falso", "to": luis.id, "kind": "p2p-offer", "data": 1}, nil); code != 404 {
		t.Fatalf("remitente falso = %d", code)
	}
	// un teléfono que deja de dar señales sale de la sala
	a.room.mu.Lock()
	a.room.peers[luis.id].seen = time.Now().Add(-2 * peerTTL)
	a.room.mu.Unlock()
	code, raw = ana.get("api/room/peers?id=" + ana.id)
	_ = json.Unmarshal(raw, &pl)
	if len(pl.Peers) != 0 {
		t.Fatalf("debía haber salido de la sala: %s", raw)
	}
	ana.postJSON("api/room/leave", map[string]string{"id": ana.id}, nil)
	if names := a.snapshot().Phone.Peers; len(names) != 0 {
		t.Fatalf("la sala debía quedar vacía: %v", names)
	}
}

func relayUpload(t *testing.T, p *phoneT, sid string, idx int, data []byte, offset int) int {
	t.Helper()
	req, _ := http.NewRequest("PUT", fmt.Sprintf("%sapi/upload/%s/%d", p.base, sid, idx), bytes.NewReader(data[offset:]))
	if offset > 0 {
		req.Header.Set(offsetHeader, fmt.Sprint(offset))
	}
	resp, err := p.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestRelayBetweenPhonesThroughTheComputer(t *testing.T) {
	a := newTestApp(t, "PC")
	a.setReceiving(true)
	ana, luis := newPhoneT(t, a, "Ana"), newPhoneT(t, a, "Luis")
	data1 := bytes.Repeat([]byte("abcdefghij"), 120000) // 1,2 MB
	data2 := []byte("hola mundo")
	offer := map[string]any{"id": ana.id, "to": luis.id, "files": []map[string]any{
		{"name": "video.mp4", "size": len(data1), "mtime": 1700000000},
		{"name": "nota.txt", "size": len(data2), "mtime": 1700000001},
	}}
	var or offerResp
	if code := ana.postJSON("api/room/relay/offer", offer, &or); code != 200 || or.Session == "" || !or.Resume {
		t.Fatalf("oferta de paso = %d %+v", code, or)
	}
	if code := relayUpload(t, ana, or.Session, 0, data1, 0); code != 200 {
		t.Fatalf("subida 0 = %d", code)
	}
	// al computador no se le pide confirmar nada, y nada cae en su carpeta de recibidos
	if code := relayUpload(t, ana, or.Session, 1, data2, 0); code != 200 {
		t.Fatalf("subida 1 = %d", code)
	}
	if code := ana.postJSON("api/finish/"+or.Session, nil, nil); code != 200 {
		t.Fatalf("finish = %d", code)
	}
	if entries, _ := os.ReadDir(a.cfg.DestDir); len(entries) != 0 {
		t.Fatalf("el envío de paso no debía tocar la carpeta de recibidos: %d entradas", len(entries))
	}
	m := luis.poll()
	if len(m.Msgs) != 1 || m.Msgs[0].Kind != "relay-ready" || m.Msgs[0].FromName != "Ana" {
		t.Fatalf("el receptor debía enterarse: %+v", m)
	}
	var ready struct {
		SID   string `json:"sid"`
		Total int64  `json:"total"`
		Files []struct {
			Name string
			Size int64
		}
	}
	_ = json.Unmarshal(m.Msgs[0].Data, &ready)
	if ready.SID != or.Session || len(ready.Files) != 2 || ready.Files[0].Name != "video.mp4" || ready.Total != int64(len(data1)+len(data2)) {
		t.Fatalf("datos del aviso: %s", m.Msgs[0].Data)
	}

	// solo el receptor puede bajarlo
	if code, _ := luis.get("relay/" + ready.SID + "/0?id=" + ana.id); code != 404 {
		t.Fatalf("otro teléfono bajó el archivo: %d", code)
	}
	if code, _ := luis.get("relay/" + ready.SID + "/0"); code != 404 {
		t.Fatalf("sin identificarse bajó el archivo: %d", code)
	}
	code, got := luis.get("relay/" + ready.SID + "/0?id=" + luis.id)
	if code != 200 || !bytes.Equal(got, data1) {
		t.Fatalf("descarga 0 = %d (%d bytes)", code, len(got))
	}
	// reanudar una descarga cortada
	req, _ := http.NewRequest("GET", luis.base+"relay/"+ready.SID+"/0?id="+luis.id, nil)
	req.Header.Set("Range", "bytes=1000-")
	resp, err := luis.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !bytes.Equal(part, data1[1000:]) {
		t.Fatalf("rango = %d", resp.StatusCode)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "video.mp4") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	code, zipped := luis.get("relay/" + ready.SID + "/zip?id=" + luis.id)
	if code != 200 || len(zipped) < len(data1) {
		t.Fatalf("zip = %d (%d bytes)", code, len(zipped))
	}

	// al terminar, se borra el buzón y el emisor se entera
	spool := a.spoolDir()
	if entries, _ := os.ReadDir(spool); len(entries) != 1 {
		t.Fatalf("el buzón debía tener 1 envío: %d", len(entries))
	}
	luis.postJSON("api/room/relay/end", map[string]any{"id": luis.id, "sid": ready.SID, "accepted": true}, nil)
	if entries, _ := os.ReadDir(spool); len(entries) != 0 {
		t.Fatalf("el buzón debía quedar vacío: %d", len(entries))
	}
	end := ana.poll()
	if len(end.Msgs) != 1 || end.Msgs[0].Kind != "relay-end" || !strings.Contains(string(end.Msgs[0].Data), `"accepted":true`) {
		t.Fatalf("el emisor debía enterarse: %+v", end)
	}
	if code, _ := luis.get("relay/" + ready.SID + "/0?id=" + luis.id); code != 404 {
		t.Fatalf("después de terminar ya no debía poder bajarse: %d", code)
	}
	// y quedó anotado en el computador, sin botón de abrir carpeta
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.transfers) != 1 || a.transfers[0].Status != "done" || !strings.Contains(a.transfers[0].Peer, "Ana") || !strings.Contains(a.transfers[0].Peer, "Luis") || a.transfers[0].Reveal != "" {
		t.Fatalf("transferencia anotada: %+v", a.transfers)
	}
}

func TestRelayResumesAndCleansUp(t *testing.T) {
	a := newTestApp(t, "PC")
	a.setReceiving(true)
	ana, luis := newPhoneT(t, a, "Ana"), newPhoneT(t, a, "Luis")
	data := bytes.Repeat([]byte("0123456789"), 100000)
	var or offerResp
	ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": luis.id, "files": []map[string]any{{"name": "a.bin", "size": len(data)}}}, &or)
	// se corta a la mitad: lo recibido se conserva y se continúa desde ahí
	req, _ := http.NewRequest("PUT", fmt.Sprintf("%sapi/upload/%s/0", ana.base, or.Session), bytes.NewReader(data[:300000]))
	req.ContentLength = int64(len(data))
	if resp, err := ana.c.Do(req); err == nil {
		resp.Body.Close()
	}
	code, raw := ana.get("api/status/" + or.Session + "/0")
	var st statusResp
	_ = json.Unmarshal(raw, &st)
	if code != 200 || st.State != "partial" || st.Bytes == 0 {
		t.Fatalf("estado: %d %s", code, raw)
	}
	if code := relayUpload(t, ana, or.Session, 0, data, int(st.Bytes)); code != 200 {
		t.Fatalf("continuar = %d", code)
	}
	// el emisor cancela antes de terminar otro envío: no queda nada en el buzón
	var or2 offerResp
	ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": luis.id, "files": []map[string]any{{"name": "b.bin", "size": 5000000}}}, &or2)
	relayUpload(t, ana, or2.Session, 0, make([]byte, 100), 0) // tamaño equivocado: se rechaza
	ana.postJSON("api/cancel/"+or2.Session, nil, nil)
	entries, _ := os.ReadDir(a.spoolDir())
	if len(entries) != 1 {
		t.Fatalf("solo debía quedar el primer envío en el buzón, hay %d", len(entries))
	}
	// el destinatario se va antes de que termine: al terminar se avisa y se borra todo
	if code := ana.postJSON("api/finish/"+or.Session, nil, nil); code != 200 {
		t.Fatalf("finish = %d", code)
	}
	var or3 offerResp
	luis2 := newPhoneT(t, a, "Luis2")
	ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": luis2.id, "files": []map[string]any{{"name": "c.txt", "size": 3}}}, &or3)
	relayUpload(t, ana, or3.Session, 0, []byte("abc"), 0)
	luis2.postJSON("api/room/leave", map[string]string{"id": luis2.id}, nil)
	if code := ana.postJSON("api/finish/"+or3.Session, nil, nil); code != 409 {
		t.Fatalf("finish con el destinatario ausente = %d, esperaba 409", code)
	}
	waitFor(t, "buzón limpio del envío sin destinatario", func() bool {
		entries, _ := os.ReadDir(a.spoolDir())
		return len(entries) == 1
	})
	// los envíos viejos se limpian solos
	a.room.mu.Lock()
	for _, rl := range a.room.relays {
		rl.ready = time.Now().Add(-2 * relayTTL)
	}
	a.room.mu.Unlock()
	a.cleanRelays(false)
	if entries, _ := os.ReadDir(a.spoolDir()); len(entries) != 0 {
		t.Fatalf("el envío vencido debía borrarse: %d", len(entries))
	}
}

func TestRelayRefusals(t *testing.T) {
	a := newTestApp(t, "PC")
	ana, luis := newPhoneT(t, a, "Ana"), newPhoneT(t, a, "Luis")
	files := []map[string]any{{"name": "x.bin", "size": 100}}
	if code := ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": luis.id, "files": files}, nil); code != 409 {
		t.Fatalf("con el computador sin Recibir = %d, esperaba 409", code)
	}
	a.setReceiving(true)
	if code := ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": "fantasma", "files": files}, nil); code != 404 {
		t.Fatalf("destinatario inexistente = %d", code)
	}
	if code := ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": ana.id, "files": files}, nil); code != 404 {
		t.Fatalf("a sí mismo = %d", code)
	}
	if code := ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": luis.id, "files": []any{}}, nil); code != 400 {
		t.Fatalf("sin archivos = %d", code)
	}
	a.freeFn = func(string) (int64, error) { return 1 << 20, nil }
	var er errResp
	if code := ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": luis.id, "files": []map[string]any{{"name": "x", "size": 50 << 20}}}, &er); code != 507 || er.Error != "no_space" {
		t.Fatalf("sin espacio = %d %+v", code, er)
	}
	_ = filepath.Join
}

func TestRelayIsDeletedWhenTheRecipientLeavesOrExpires(t *testing.T) {
	a := newTestApp(t, "PC")
	a.setReceiving(true)
	ana, luis, eva := newPhoneT(t, a, "Ana"), newPhoneT(t, a, "Luis"), newPhoneT(t, a, "Eva")
	send := func(to *phoneT) {
		var or offerResp
		ana.postJSON("api/room/relay/offer", map[string]any{"id": ana.id, "to": to.id, "files": []map[string]any{{"name": "a.txt", "size": 3}}}, &or)
		relayUpload(t, ana, or.Session, 0, []byte("abc"), 0)
		if code := ana.postJSON("api/finish/"+or.Session, nil, nil); code != 200 {
			t.Fatalf("finish = %d", code)
		}
	}
	send(luis)
	send(eva)
	if entries, _ := os.ReadDir(a.spoolDir()); len(entries) != 2 {
		t.Fatalf("debía haber 2 envíos esperando: %d", len(entries))
	}
	// Luis cierra la página: lo suyo se borra al instante
	luis.postJSON("api/room/leave", map[string]string{"id": luis.id}, nil)
	if entries, _ := os.ReadDir(a.spoolDir()); len(entries) != 1 {
		t.Fatalf("lo de Luis debía borrarse: %d", len(entries))
	}
	// Eva deja de dar señales (se le fue la Wi-Fi): se borra cuando la sala se limpia
	a.room.mu.Lock()
	a.room.peers[eva.id].seen = time.Now().Add(-2 * peerTTL)
	a.room.mu.Unlock()
	a.cleanRelays(false)
	ana.get("api/room/peers?id=" + ana.id) // cualquier consulta limpia la sala
	a.sweepDoomed()
	if entries, _ := os.ReadDir(a.spoolDir()); len(entries) != 0 {
		t.Fatalf("lo de Eva debía borrarse: %d", len(entries))
	}
}
