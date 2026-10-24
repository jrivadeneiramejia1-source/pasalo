package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Teléfono con teléfono. Un navegador no puede "esperar visitas" como lo hace el
// programa del computador, así que dos teléfonos se encuentran a través del
// computador de Pásalo, que hace de "sala":
//
//   - Conexión directa: la sala solo pasa los mensajes para que los dos teléfonos
//     se conecten entre sí (WebRTC); los archivos NO pasan por el computador.
//   - Buzón: si la conexión directa no se puede (algunas redes no dejan que dos
//     teléfonos se hablen), el archivo pasa por el computador, que lo guarda
//     aparte (nunca en la carpeta de recibidos) hasta que el otro teléfono lo baja.

const (
	peerTTL = 45 * time.Second // un teléfono sin dar señales por este tiempo sale de la sala

	maxSignal    = 64 << 10
	maxInbox     = 200
	relayTTL     = 6 * time.Hour
	relayDirName = "relay"
)

// pollWait es cuánto espera un teléfono mensajes nuevos antes de volver a preguntar.
var pollWait = 20 * time.Second

type roomPeer struct {
	id, name string
	seen     time.Time
	msgs     []roomMsg
	wake     chan struct{}
}

type roomMsg struct {
	Seq      int             `json:"seq"`
	Kind     string          `json:"kind"`
	From     string          `json:"from"`
	FromName string          `json:"fromName"`
	Data     json.RawMessage `json:"data,omitempty"`
}

// relayInfo marca una sesión de recepción que es de paso entre dos teléfonos.
type relayInfo struct {
	from, to, fromName string
}

// relay es un envío de paso ya guardado, esperando a que el otro teléfono lo baje.
type relay struct {
	id       string
	from, to string
	fromName string
	dir      string
	files    []offerFile
	paths    []string
	ready    time.Time
}

type room struct {
	mu     sync.Mutex
	peers  map[string]*roomPeer
	relays map[string]*relay
	doomed []string // carpetas del buzón por borrar (su destinatario ya no está)
	seq    int
}

func newRoom() room {
	return room{peers: map[string]*roomPeer{}, relays: map[string]*relay{}}
}

func (r *room) pruneLocked() (changed bool) {
	for id, p := range r.peers {
		if time.Since(p.seen) > peerTTL {
			r.dropPeerLocked(id)
			changed = true
		}
	}
	return changed
}

// dropPeerLocked saca a un teléfono de la sala y marca para borrar lo que se le estaba guardando en el buzón.
func (r *room) dropPeerLocked(id string) {
	delete(r.peers, id)
	for rid, rl := range r.relays {
		if rl.to == id {
			r.doomed = append(r.doomed, rl.dir)
			delete(r.relays, rid)
		}
	}
}

// sweepDoomed borra del disco lo que quedó marcado.
func (a *App) sweepDoomed() {
	a.room.mu.Lock()
	dirs := a.room.doomed
	a.room.doomed = nil
	a.room.mu.Unlock()
	for _, d := range dirs {
		_ = os.RemoveAll(d)
	}
}

// names devuelve los nombres de los teléfonos que están en la sala ahora.
func (r *room) names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked()
	out := make([]string, 0, len(r.peers))
	for _, p := range r.peers {
		out = append(out, p.name)
	}
	return out
}

func (a *App) spoolDir() string { return filepath.Join(a.dataDir, relayDirName) }

// cleanRelays borra lo que haya quedado en el buzón (al abrir el programa y cada tanto).
func (a *App) cleanRelays(all bool) {
	a.sweepDoomed()
	if all {
		_ = os.RemoveAll(a.spoolDir())
		return
	}
	var drop []*relay
	a.room.mu.Lock()
	for id, rl := range a.room.relays {
		if time.Since(rl.ready) > relayTTL {
			drop = append(drop, rl)
			delete(a.room.relays, id)
		}
	}
	a.room.mu.Unlock()
	for _, rl := range drop {
		_ = os.RemoveAll(rl.dir)
	}
}

func cleanPeerName(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 30 {
		s = string(r[:30])
	}
	if s == "" {
		s = "Teléfono"
	}
	return s
}

func readJSONLimited(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSignal)).Decode(v); err != nil {
		writeJSON(w, 400, errResp{Error: "petición inválida"})
		return false
	}
	return true
}

func (a *App) roomRoutes(mux *http.ServeMux, g func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("POST /m/{token}/api/room/join", g(a.roomJoin))
	mux.HandleFunc("POST /m/{token}/api/room/leave", g(a.roomLeave))
	mux.HandleFunc("GET /m/{token}/api/room/peers", g(a.roomPeers))
	mux.HandleFunc("POST /m/{token}/api/room/send", g(a.roomSend))
	mux.HandleFunc("GET /m/{token}/api/room/poll", g(a.roomPoll))
	mux.HandleFunc("POST /m/{token}/api/room/relay/offer", g(a.relayOffer))
	mux.HandleFunc("POST /m/{token}/api/room/relay/end", g(a.relayEnd))
	mux.HandleFunc("GET /m/{token}/relay/{sid}/{idx}", g(a.relayGet))
}

func (a *App) roomJoin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if !readJSONLimited(w, r, &in) {
		return
	}
	p := &roomPeer{id: randomID(6), name: cleanPeerName(in.Name), seen: time.Now(), wake: make(chan struct{}, 1)}
	a.room.mu.Lock()
	a.room.pruneLocked()
	for dup := 2; ; dup++ { // dos teléfonos con el mismo nombre: se distingue con un número
		clash := false
		for _, o := range a.room.peers {
			if o.name == p.name {
				clash = true
			}
		}
		if !clash {
			break
		}
		base := strings.TrimSuffix(p.name, " ("+strconv.Itoa(dup-1)+")")
		p.name = fmt.Sprintf("%s (%d)", base, dup)
	}
	a.room.peers[p.id] = p
	a.room.mu.Unlock()
	a.touch()
	// la dirección con la que este teléfono llegó: es la real en la red local y le sirve
	// a la conexión directa (en vez del nombre «.local» que esconden los navegadores)
	ip := ""
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if v4 := net.ParseIP(host).To4(); v4 != nil && lanAddr(v4) {
			ip = v4.String()
		}
	}
	writeJSON(w, 200, map[string]string{"id": p.id, "name": p.name, "ip": ip})
}

func (a *App) roomLeave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !readJSONLimited(w, r, &in) {
		return
	}
	a.room.mu.Lock()
	_, existed := a.room.peers[in.ID]
	a.room.dropPeerLocked(in.ID)
	a.room.mu.Unlock()
	a.sweepDoomed()
	if existed {
		a.touch()
	}
	ok(w)
}

func (a *App) roomPeers(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	a.room.mu.Lock()
	me := a.room.peers[id]
	if me == nil {
		a.room.mu.Unlock()
		writeJSON(w, 404, errResp{Error: "no estás en la sala"})
		return
	}
	me.seen = time.Now()
	changed := a.room.pruneLocked()
	type pv struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	list := []pv{}
	for _, p := range a.room.peers {
		if p.id != id {
			list = append(list, pv{p.id, p.name})
		}
	}
	a.room.mu.Unlock()
	if changed {
		a.touch()
	}
	writeJSON(w, 200, map[string]any{"peers": list})
}

// deliver deja un mensaje en el buzón de mensajes de otro teléfono y lo despierta.
func (a *App) deliver(to string, m roomMsg) bool {
	a.room.mu.Lock()
	defer a.room.mu.Unlock()
	p := a.room.peers[to]
	if p == nil {
		return false
	}
	a.room.seq++
	m.Seq = a.room.seq
	if len(p.msgs) >= maxInbox {
		p.msgs = p.msgs[1:]
	}
	p.msgs = append(p.msgs, m)
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return true
}

func (a *App) peerName(id string) string {
	a.room.mu.Lock()
	defer a.room.mu.Unlock()
	if p := a.room.peers[id]; p != nil {
		return p.name
	}
	return ""
}

// Mensajes que los teléfonos se pueden mandar entre sí a través de la sala.
var roomKinds = map[string]bool{"p2p-offer": true, "p2p-answer": true, "p2p-reject": true, "p2p-cancel": true}

func (a *App) roomSend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		From string          `json:"from"`
		To   string          `json:"to"`
		Kind string          `json:"kind"`
		Data json.RawMessage `json:"data"`
	}
	if !readJSONLimited(w, r, &in) {
		return
	}
	from := a.peerName(in.From)
	if from == "" {
		writeJSON(w, 404, errResp{Error: "no estás en la sala"})
		return
	}
	if !roomKinds[in.Kind] || in.From == in.To {
		writeJSON(w, 400, errResp{Error: "mensaje inválido"})
		return
	}
	if !a.deliver(in.To, roomMsg{Kind: in.Kind, From: in.From, FromName: from, Data: in.Data}) {
		writeJSON(w, 404, errResp{Error: "gone"})
		return
	}
	ok(w)
}

// roomPoll espera (hasta 20 s) mensajes nuevos para un teléfono. Sirve también de señal de que sigue ahí.
func (a *App) roomPoll(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	deadline := time.NewTimer(pollWait)
	defer deadline.Stop()
	for {
		a.room.mu.Lock()
		p := a.room.peers[id]
		if p == nil {
			a.room.mu.Unlock()
			writeJSON(w, 404, errResp{Error: "no estás en la sala"})
			return
		}
		p.seen = time.Now()
		var out []roomMsg
		keep := p.msgs[:0]
		for _, m := range p.msgs {
			if m.Seq > after {
				out = append(out, m)
				keep = append(keep, m)
			}
			// los ya entregados (seq <= after) se descartan
		}
		p.msgs = keep
		wake := p.wake
		a.room.mu.Unlock()
		if len(out) > 0 {
			next := after
			for _, m := range out {
				if m.Seq > next {
					next = m.Seq
				}
			}
			writeJSON(w, 200, map[string]any{"msgs": out, "next": next})
			return
		}
		select {
		case <-wake:
		case <-deadline.C:
			writeJSON(w, 200, map[string]any{"msgs": []roomMsg{}, "next": after})
			return
		case <-r.Context().Done():
			return
		}
	}
}

// ---------------------------------------------------------------- buzón (de paso por el computador)

// relayOffer abre una recepción de paso: lo que sube el teléfono emisor se guarda
// en el buzón del programa (no en la carpeta de recibidos) hasta que el receptor lo baje.
func (a *App) relayOffer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID    string      `json:"id"`
		To    string      `json:"to"`
		Files []offerFile `json:"files"`
	}
	if !readJSONLimited(w, r, &in) {
		return
	}
	from, to := a.peerName(in.ID), a.peerName(in.To)
	if from == "" {
		writeJSON(w, 404, errResp{Error: "no estás en la sala"})
		return
	}
	if to == "" || in.To == in.ID {
		writeJSON(w, 404, errResp{Error: "gone"})
		return
	}
	if len(in.Files) == 0 || len(in.Files) > 5000 {
		writeJSON(w, 400, errResp{Error: "oferta inválida"})
		return
	}
	var total int64
	for _, f := range in.Files {
		if f.Size < 0 {
			writeJSON(w, 400, errResp{Error: "oferta inválida"})
			return
		}
		total += f.Size
	}
	a.mu.Lock()
	receiving := a.receiving
	a.mu.Unlock()
	if !receiving {
		writeJSON(w, 409, errResp{Error: "not_receiving"})
		return
	}
	spool := a.spoolDir()
	_ = os.MkdirAll(spool, 0o755)
	if free, err := a.freeSpace(spool); err == nil && total+spaceMargin > free {
		writeJSON(w, 507, errResp{Error: "no_space", Need: total, Free: free})
		return
	}
	id := randomID(16)
	dir := filepath.Join(spool, id[:12])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeJSON(w, 500, errResp{Error: "No pude preparar el buzón: " + err.Error()})
		return
	}
	req := offerReq{From: peerInfo{Name: from}, Files: in.Files}
	s := a.newRecvSession(req, dir, from+" (para "+to+")", total)
	s.relay = &relayInfo{from: in.ID, to: in.To, fromName: from}
	writeJSON(w, 200, offerResp{Session: s.id, Resume: true})
}

// finishRelay termina la subida de un envío de paso: lo deja en el buzón y avisa al receptor.
func (a *App) finishRelay(s *recvSession) bool {
	rl := &relay{id: s.id, from: s.relay.from, to: s.relay.to, fromName: s.relay.fromName, dir: s.dest, files: s.files, ready: time.Now()}
	s.mu.Lock()
	for i := range s.files {
		rl.paths = append(rl.paths, s.saved[i])
	}
	s.mu.Unlock()
	a.mu.Lock()
	s.t.Current, s.t.Reveal, s.t.Dest = "", "", ""
	a.mu.Unlock()
	a.setStatus(s.t, "done", "")
	a.dropSession(s)

	type fileView struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	files := make([]fileView, len(s.files))
	var total int64
	for i, f := range s.files {
		files[i] = fileView{path.Base(strings.ReplaceAll(f.Name, "\\", "/")), f.Size}
		total += f.Size
	}
	data, _ := json.Marshal(map[string]any{"sid": rl.id, "files": files, "total": total})
	a.room.mu.Lock()
	a.room.relays[rl.id] = rl
	a.room.mu.Unlock()
	if !a.deliver(rl.to, roomMsg{Kind: "relay-ready", From: rl.from, FromName: rl.fromName, Data: data}) {
		a.room.mu.Lock()
		delete(a.room.relays, rl.id)
		a.room.mu.Unlock()
		_ = os.RemoveAll(rl.dir)
		return false
	}
	return true
}

func (a *App) relayFor(sid, peer string) *relay {
	a.room.mu.Lock()
	defer a.room.mu.Unlock()
	rl := a.room.relays[sid]
	if rl == nil || rl.to != peer {
		return nil
	}
	return rl
}

// relayGet entrega al teléfono receptor un archivo del buzón, o todos juntos en un .zip (idx = "zip").
func (a *App) relayGet(w http.ResponseWriter, r *http.Request) {
	rl := a.relayFor(r.PathValue("sid"), r.URL.Query().Get("id"))
	if rl == nil {
		http.NotFound(w, r)
		return
	}
	disp := func(name string) string {
		return mime.FormatMediaType("attachment", map[string]string{"filename": name})
	}
	base := func(i int) string { return path.Base(strings.ReplaceAll(rl.files[i].Name, "\\", "/")) }
	if r.PathValue("idx") == "zip" {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", disp("Pasalo.zip"))
		zw := zip.NewWriter(w)
		used := map[string]int{}
		for i := range rl.files {
			if r.Context().Err() != nil {
				return
			}
			name := base(i)
			if n := used[name]; n > 0 { // dos archivos con el mismo nombre dentro del .zip
				ext := path.Ext(name)
				name = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext)
			}
			used[base(i)]++
			ew, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: time.Unix(rl.files[i].MTime, 0)})
			if err != nil {
				return
			}
			src, err := os.Open(rl.paths[i])
			if err != nil {
				continue
			}
			_, err = io.Copy(ew, src)
			src.Close()
			if err != nil {
				return
			}
		}
		_ = zw.Close()
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx < 0 || idx >= len(rl.files) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(rl.paths[idx])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", disp(base(idx)))
	http.ServeContent(w, r, base(idx), st.ModTime(), f)
}

// relayEnd lo llama el teléfono receptor al terminar de bajar (o al rechazar):
// se borra el buzón y se avisa al emisor.
func (a *App) relayEnd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string `json:"id"`
		SID      string `json:"sid"`
		Accepted bool   `json:"accepted"`
	}
	if !readJSONLimited(w, r, &in) {
		return
	}
	rl := a.relayFor(in.SID, in.ID)
	if rl == nil {
		ok(w)
		return
	}
	a.room.mu.Lock()
	delete(a.room.relays, rl.id)
	a.room.mu.Unlock()
	_ = os.RemoveAll(rl.dir)
	data, _ := json.Marshal(map[string]any{"sid": rl.id, "accepted": in.Accepted})
	a.deliver(rl.from, roomMsg{Kind: "relay-end", From: rl.to, FromName: a.peerName(rl.to), Data: data})
	ok(w)
}
