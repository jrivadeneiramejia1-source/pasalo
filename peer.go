package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	copyBufSize   = 1 << 20
	offerWait     = 90 * time.Second
	idleReadLimit = 60 * time.Second

	spaceMargin  = 64 << 20          // se deja este margen libre en el disco de destino
	offsetHeader = "X-Pasalo-Offset" // desde qué byte continúa un archivo que se cortó
)

// Variables (y no constantes) para poder acortarlas en las pruebas.
var (
	uploadWorkers = 4                // archivos que se suben a la vez
	stallLimit    = 30 * time.Second // sin avanzar nada este tiempo, se corta ese intento y se reintenta
	retryWindow   = 2 * time.Minute  // cuánto se insiste en reconectar antes de rendirse
)

// moveMu evita que dos archivos que terminan a la vez se pisen al tomar el mismo nombre libre.
var moveMu sync.Mutex

// ---------------------------------------------------------------- certificado propio

// loadOrCreateCert crea (una sola vez) un certificado autofirmado. Sirve para
// que lo que viaja por la red vaya cifrado.
func loadOrCreateCert(dir string) (tls.Certificate, string, error) {
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if c, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && len(c.Certificate) > 0 {
		sum := sha256.Sum256(c.Certificate[0])
		return c, hex.EncodeToString(sum[:]), nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 100))
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "Pasalo"},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().AddDate(20, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, "", err
	}
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	sum := sha256.Sum256(der)
	return c, hex.EncodeToString(sum[:]), nil
}

// ---------------------------------------------------------------- mensajes

type peerInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OS        string `json:"os"`
	Version   string `json:"version"`
	Receiving bool   `json:"receiving"`
}

type offerFile struct {
	Name  string `json:"name"` // ruta relativa con "/"
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

type offerReq struct {
	From  peerInfo    `json:"from"`
	Files []offerFile `json:"files"`
}

type offerResp struct {
	Session string `json:"session"`
	Resume  bool   `json:"resume,omitempty"` // este equipo sabe continuar archivos cortados
}

type errResp struct {
	Error string `json:"error"`
	Need  int64  `json:"need,omitempty"` // para "no_space": lo que hace falta
	Free  int64  `json:"free,omitempty"` // para "no_space": lo que hay libre
	Have  int64  `json:"have,omitempty"` // para "offset": lo que ya está guardado
}

type statusResp struct {
	State string `json:"state"` // none | partial | done
	Bytes int64  `json:"bytes"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// ---------------------------------------------------------------- servidor (recibe)

type recvSession struct {
	id       string
	t        *Transfer
	dest     string
	files    []offerFile
	rels     [][]string // segmentos ya saneados
	top      map[string]string
	saved    map[int]string
	parts    map[int]string  // archivo temporal de cada archivo que está llegando
	ups      map[int]*upload // conexión que está trayendo cada archivo ahora
	counted  map[int]int64   // bytes de cada archivo que ya están sumados al progreso
	relay    *relayInfo      // si es de paso entre dos teléfonos (ver room.go)
	mu       sync.Mutex
	last     atomic.Int64 // unix nano de la última actividad
	finished bool
}

// upload es la conexión que está trayendo un archivo. Si el otro equipo reconecta
// mientras esta sigue "colgada" (pasa con el Wi-Fi), se le quita el turno.
type upload struct {
	rc         *http.ResponseController
	done       chan struct{}
	superseded atomic.Bool
}

func (s *recvSession) bump() { s.last.Store(time.Now().UnixNano()) }

func (s *recvSession) isFinished() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finished
}

// stopUpload corta la conexión anterior de un archivo (si la hay) y espera a que suelte el archivo.
func (s *recvSession) stopUpload(idx int) bool {
	s.mu.Lock()
	prev := s.ups[idx]
	s.mu.Unlock()
	if prev == nil {
		return true
	}
	prev.superseded.Store(true)
	_ = prev.rc.SetReadDeadline(time.Now())
	select {
	case <-prev.done:
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

// removeParts borra los temporales de lo que no se alcanzó a terminar.
func (s *recvSession) removeParts() {
	s.mu.Lock()
	parts := make([]string, 0, len(s.parts))
	for _, p := range s.parts {
		parts = append(parts, p)
	}
	s.mu.Unlock()
	for _, p := range parts {
		_ = os.Remove(p)
	}
	if s.relay != nil { // de paso: lo que no llegó completo no se queda guardado
		_ = os.RemoveAll(s.dest)
	}
}

func (a *App) startPeerServer(preferred int) error {
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{a.cert},
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"http/1.1"},
	}
	var ln net.Listener
	var err error
	port := preferred
	for i := 0; i < 10; i++ {
		ln, err = net.Listen("tcp", ":"+strconv.Itoa(port+i))
		if err == nil {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("no pude abrir un puerto para recibir: %w", err)
	}
	a.peerPort = ln.Addr().(*net.TCPAddr).Port

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", a.handleInfo)
	mux.HandleFunc("POST /v1/offer", a.handleOffer)
	mux.HandleFunc("PUT /v1/upload/{sid}/{idx}", a.handleUpload)
	mux.HandleFunc("GET /v1/status/{sid}/{idx}", a.handleStatus)
	mux.HandleFunc("POST /v1/finish/{sid}", a.handleFinish)
	mux.HandleFunc("POST /v1/cancel/{sid}", a.handleCancel)
	a.phoneRoutes(mux)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	a.startPhoneHTTP(preferred)
	a.cleanRelays(true) // el buzón de paso entre teléfonos no sobrevive a un reinicio
	go func() { _ = srv.Serve(tls.NewListener(ln, tlsCfg)) }()
	go a.sessionJanitor()
	return nil
}

func (a *App) selfInfo() peerInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return peerInfo{ID: a.cfg.DeviceID, Name: a.cfg.DeviceName, OS: runtime.GOOS, Version: version, Receiving: a.receiving}
}

func (a *App) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.selfInfo())
}

func (a *App) handleOffer(w http.ResponseWriter, r *http.Request) {
	var req offerReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&req); err != nil || len(req.Files) == 0 {
		writeJSON(w, 400, errResp{Error: "oferta inválida"})
		return
	}
	a.mu.Lock()
	receiving, ask, dest := a.receiving, a.cfg.AskConfirm, a.cfg.DestDir
	a.mu.Unlock()
	if !receiving {
		writeJSON(w, 409, errResp{Error: "not_receiving"})
		return
	}

	var total int64
	names := make([]string, 0, 4)
	for i, f := range req.Files {
		if f.Size < 0 {
			writeJSON(w, 400, errResp{Error: "oferta inválida"})
			return
		}
		total += f.Size
		if i < 4 {
			names = append(names, f.Name)
		}
	}
	peerName := strings.TrimSpace(req.From.Name)
	if peerName == "" {
		peerName = r.RemoteAddr
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)

	// Si no cabe, se avisa ya (a quien envía y a quien recibe) en vez de fallar a la mitad.
	if free, err := a.freeSpace(dest); err == nil && total+spaceMargin > free {
		msg := fmt.Sprintf("No hay espacio en el disco: %s quiere enviar %s y quedan %s libres", peerName, fmtBytes(total), fmtBytes(free))
		t := &Transfer{ID: randomID(6), Dir: "recv", Peer: peerName, Status: "error", Err: msg,
			Total: total, Files: len(req.Files), Dest: dest, Started: time.Now(), Ended: time.Now()}
		a.addTransfer(t)
		a.window().Attention()
		writeJSON(w, 507, errResp{Error: "no_space", Need: total, Free: free})
		return
	}

	if ask {
		a.mu.Lock()
		crowded := len(a.incoming) >= 5
		a.mu.Unlock()
		if crowded {
			writeJSON(w, 429, errResp{Error: "demasiadas solicitudes"})
			return
		}
		in := &Incoming{
			ID: randomID(6), From: peerName, Addr: host,
			Count: len(req.Files), Total: total, Names: names,
			Created: time.Now(), decision: make(chan bool, 1),
		}
		a.mu.Lock()
		a.incoming = append(a.incoming, in)
		a.mu.Unlock()
		a.touch()
		a.window().Attention()

		accepted := false
		select {
		case accepted = <-in.decision:
		case <-r.Context().Done():
		case <-time.After(offerWait):
		}
		a.mu.Lock()
		out := a.incoming[:0]
		for _, x := range a.incoming {
			if x != in {
				out = append(out, x)
			}
		}
		a.incoming = out
		a.mu.Unlock()
		a.touch()
		if !accepted {
			writeJSON(w, 403, errResp{Error: "rejected"})
			return
		}
	}

	// el destino pudo cambiar mientras esperaba la confirmación
	a.mu.Lock()
	dest = a.cfg.DestDir
	a.mu.Unlock()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		writeJSON(w, 500, errResp{Error: "No pude abrir la carpeta de destino: " + err.Error()})
		return
	}

	s := a.newRecvSession(req, dest, peerName, total)
	writeJSON(w, 200, offerResp{Session: s.id, Resume: true})
}

// newRecvSession crea la sesión que va a recibir los archivos de una oferta y
// la anota en la lista de transferencias.
func (a *App) newRecvSession(req offerReq, dest, peerName string, total int64) *recvSession {
	s := &recvSession{
		id: randomID(16), dest: dest, files: req.Files,
		top: map[string]string{}, saved: map[int]string{},
		parts: map[int]string{}, ups: map[int]*upload{}, counted: map[int]int64{},
	}
	s.bump()
	for _, f := range req.Files {
		s.rels = append(s.rels, sanitizeRel(f.Name))
	}
	s.assignTopFolders()

	t := &Transfer{
		ID: randomID(6), Dir: "recv", Peer: peerName, Status: "active",
		Total: total, Files: len(req.Files), Dest: dest, Started: time.Now(),
	}
	s.t = t
	a.mu.Lock()
	a.sessions[s.id] = s
	a.mu.Unlock()
	a.addTransfer(t)
	return s
}

func (a *App) session(id string) *recvSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

// activityReader lee lo que llega por la red: marca actividad, respeta la
// cancelación y le pone un plazo a cada lectura para no esperar para siempre.
type activityReader struct {
	r  io.Reader
	s  *recvSession
	rc *http.ResponseController
	t  *Transfer
}

func (ar *activityReader) Read(p []byte) (int, error) {
	if ar.t.canceled.Load() {
		return 0, errCanceled
	}
	_ = ar.rc.SetReadDeadline(time.Now().Add(idleReadLimit))
	n, err := ar.r.Read(p)
	if n > 0 {
		ar.s.bump()
	}
	return n, err
}

// diskWriter escribe en el archivo y suma al progreso solo lo que de verdad quedó
// guardado. Si falla, el error es del disco (y no de la red) y se anota aparte.
type diskWriter struct {
	f       *os.File
	t       *Transfer
	a       *App
	written int64
	err     error
}

func (d *diskWriter) Write(p []byte) (int, error) {
	n, err := d.f.Write(p)
	if n > 0 {
		d.written += int64(n)
		d.t.done.Add(int64(n))
		d.a.touch()
	}
	if err != nil {
		d.err = err
	}
	return n, err
}

var errCanceled = errors.New("cancelado")

func (a *App) setNote(t *Transfer, note string) {
	a.mu.Lock()
	changed := t.Note != note
	t.Note = note
	a.mu.Unlock()
	if changed {
		a.touch()
	}
}

func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	s := a.session(r.PathValue("sid"))
	if s == nil {
		writeJSON(w, 404, errResp{Error: "sesión desconocida"})
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx < 0 || idx >= len(s.files) {
		writeJSON(w, 400, errResp{Error: "archivo inválido"})
		return
	}
	size := s.files[idx].Size
	var off int64
	if h := r.Header.Get(offsetHeader); h != "" {
		if off, err = strconv.ParseInt(h, 10, 64); err != nil || off < 0 || off > size {
			writeJSON(w, 400, errResp{Error: "desde dónde continuar es inválido"})
			return
		}
	}
	if r.ContentLength != size-off {
		writeJSON(w, 400, errResp{Error: "tamaño inesperado"})
		return
	}
	s.mu.Lock()
	_, already := s.saved[idx]
	ended := s.finished || s.t.canceled.Load()
	s.mu.Unlock()
	if ended {
		writeJSON(w, 410, errResp{Error: "transferencia terminada"})
		return
	}
	if already { // ya estaba guardado (la respuesta anterior se perdió)
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	s.bump()

	// si una conexión anterior de este mismo archivo sigue colgada, se le quita el turno
	if !s.stopUpload(idx) {
		writeJSON(w, 409, errResp{Error: "ocupado"})
		return
	}
	up := &upload{rc: http.NewResponseController(w), done: make(chan struct{})}
	s.mu.Lock()
	if s.ups[idx] != nil {
		s.mu.Unlock()
		writeJSON(w, 409, errResp{Error: "ocupado"})
		return
	}
	s.ups[idx] = up
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.ups[idx] == up {
			delete(s.ups, idx)
		}
		s.mu.Unlock()
		close(up.done)
	}()

	final, err := s.targetPath(idx)
	if err != nil {
		writeJSON(w, 400, errResp{Error: err.Error()})
		return
	}
	a.mu.Lock()
	s.t.Current = s.files[idx].Name
	a.mu.Unlock()
	a.setNote(s.t, "")

	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		a.failRecv(s, "No pude crear la carpeta: "+err.Error())
		writeJSON(w, 500, errResp{Error: err.Error()})
		return
	}
	s.mu.Lock()
	part := s.parts[idx]
	if part == "" {
		part = final + ".pasalo-" + s.id[:6] + "-" + strconv.Itoa(idx) + ".part"
		s.parts[idx] = part
	}
	s.mu.Unlock()

	flags := os.O_WRONLY | os.O_CREATE
	if off > 0 {
		st, serr := os.Stat(part)
		if serr != nil || st.Size() != off {
			var have int64
			if serr == nil {
				have = st.Size()
			}
			writeJSON(w, 409, errResp{Error: "offset", Have: have})
			return
		}
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		a.failRecv(s, "No pude guardar el archivo: "+describeDiskError(err))
		writeJSON(w, 500, errResp{Error: err.Error()})
		return
	}
	if off > 0 {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			f.Close()
			a.failRecv(s, "No pude guardar el archivo: "+describeDiskError(err))
			writeJSON(w, 500, errResp{Error: err.Error()})
			return
		}
	}
	// el progreso refleja lo que ya hay guardado de este archivo
	s.mu.Lock()
	s.t.done.Add(off - s.counted[idx])
	s.counted[idx] = off
	s.mu.Unlock()
	a.touch()

	dw := &diskWriter{f: f, t: s.t, a: a}
	ar := &activityReader{r: r.Body, s: s, rc: up.rc, t: s.t}
	n, cerr := io.CopyBuffer(dw, ar, make([]byte, copyBufSize))
	if cerr == nil && off+n != size {
		cerr = io.ErrUnexpectedEOF
	}
	closeErr := f.Close()
	s.mu.Lock()
	s.counted[idx] = off + dw.written
	s.mu.Unlock()

	switch {
	case cerr == nil && closeErr == nil:
		// todo el archivo llegó
	case dw.err != nil || (cerr == nil && closeErr != nil):
		// el problema es del disco (lleno, sin permiso...): no tiene sentido reintentar
		_ = os.Remove(part)
		if closeErr != nil && dw.err == nil {
			dw.err = closeErr
		}
		a.failRecv(s, "No pude guardar el archivo: "+describeDiskError(dw.err))
		writeJSON(w, 500, errResp{Error: dw.err.Error()})
		return
	case s.t.canceled.Load() || s.isFinished():
		_ = os.Remove(part)
		writeJSON(w, 410, errResp{Error: "cancelado"})
		return
	case up.superseded.Load():
		return // el otro equipo reconectó: sigue la conexión nueva, con lo ya guardado
	default:
		// se cortó la conexión: lo recibido se conserva para continuar desde ahí
		a.setNote(s.t, "Se cortó la conexión. Esperando que el otro equipo reconecte…")
		writeJSON(w, 500, errResp{Error: cerr.Error()})
		return
	}

	moveMu.Lock()
	final, err = moveUnique(part, final)
	moveMu.Unlock()
	if err != nil {
		a.failRecv(s, "No pude terminar de guardar el archivo: "+describeDiskError(err))
		writeJSON(w, 500, errResp{Error: err.Error()})
		return
	}
	if mt := s.files[idx].MTime; mt > 0 {
		tm := time.Unix(mt, 0)
		_ = os.Chtimes(final, tm, tm)
	}
	s.mu.Lock()
	s.saved[idx] = final
	delete(s.parts, idx)
	s.mu.Unlock()
	s.t.filesDone.Add(1)
	a.mu.Lock()
	if s.t.Reveal == "" && s.relay == nil { // los de paso quedan en el buzón: no se ofrece abrir esa carpeta
		s.t.Reveal = final
	}
	a.mu.Unlock()
	a.touch()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// handleStatus le dice al que envía cuánto de un archivo ya está guardado, para
// continuar desde ahí si se cortó la conexión.
func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	s := a.session(r.PathValue("sid"))
	if s == nil {
		writeJSON(w, 404, errResp{Error: "sesión desconocida"})
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx < 0 || idx >= len(s.files) {
		writeJSON(w, 400, errResp{Error: "archivo inválido"})
		return
	}
	s.bump()
	s.stopUpload(idx) // si aún hay una conexión anterior colgada, se suelta para ver el tamaño real
	s.mu.Lock()
	_, done := s.saved[idx]
	part := s.parts[idx]
	s.mu.Unlock()
	switch {
	case done:
		writeJSON(w, 200, statusResp{State: "done", Bytes: s.files[idx].Size})
	case part == "":
		writeJSON(w, 200, statusResp{State: "none"})
	default:
		st, err := os.Stat(part)
		if err != nil {
			writeJSON(w, 200, statusResp{State: "none"})
			return
		}
		writeJSON(w, 200, statusResp{State: "partial", Bytes: st.Size()})
	}
}

// describeDiskError traduce los errores de disco más comunes.
func describeDiskError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch uintptr(errno) {
		case 112, uintptr(syscall.ENOSPC): // ERROR_DISK_FULL en Windows
			return "el disco está lleno"
		case 5, uintptr(syscall.EACCES): // acceso denegado
			return "no hay permiso para escribir en esa carpeta"
		}
	}
	if strings.Contains(msg, "no space") || strings.Contains(msg, "disk full") {
		return "el disco está lleno"
	}
	return err.Error()
}

func describeRecvError(err error) string {
	if errors.Is(err, errCanceled) {
		return "Cancelado"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "La conexión se quedó sin datos"
	}
	return "Se interrumpió la conexión"
}

func (a *App) failRecv(s *recvSession, msg string) {
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
	a.setStatus(s.t, "error", msg)
	a.dropSession(s)
	s.removeParts()
}

func (a *App) dropSession(s *recvSession) {
	a.mu.Lock()
	delete(a.sessions, s.id)
	a.mu.Unlock()
}

func (a *App) handleFinish(w http.ResponseWriter, r *http.Request) {
	s := a.session(r.PathValue("sid"))
	if s == nil {
		writeJSON(w, 404, errResp{Error: "sesión desconocida"})
		return
	}
	s.mu.Lock()
	complete := len(s.saved) == len(s.files)
	s.finished = true
	s.mu.Unlock()
	if !complete {
		a.setStatus(s.t, "error", "Faltaron archivos por recibir")
		a.dropSession(s)
		s.removeParts()
		writeJSON(w, 409, errResp{Error: "incompleto"})
		return
	}
	if s.relay != nil {
		if !a.finishRelay(s) {
			writeJSON(w, 409, errResp{Error: "recipient_gone"})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	a.mu.Lock()
	s.t.Current = ""
	if len(s.files) > 1 || len(s.rels[0]) > 1 {
		// carpeta o varios archivos: abrir la carpeta de destino
		if tf := s.topFolderPath(); tf != "" {
			s.t.Reveal = tf
		} else {
			s.t.Reveal = s.dest
		}
	}
	a.mu.Unlock()
	a.setStatus(s.t, "done", "")
	a.dropSession(s)
	a.window().Attention()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) handleCancel(w http.ResponseWriter, r *http.Request) {
	s := a.session(r.PathValue("sid"))
	if s == nil {
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	a.cancelRecv(s, "El otro equipo canceló")
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) cancelRecv(s *recvSession, msg string) {
	s.t.canceled.Store(true)
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
	a.setStatus(s.t, "canceled", msg)
	a.dropSession(s)
	s.removeParts()
}

func (a *App) sessionJanitor() {
	for {
		time.Sleep(10 * time.Second)
		a.cleanRelays(false)
		a.mu.Lock()
		var stale []*recvSession
		for _, s := range a.sessions {
			s.mu.Lock()
			if !s.finished && time.Since(time.Unix(0, s.last.Load())) > 3*time.Minute {
				stale = append(stale, s)
			}
			s.mu.Unlock()
		}
		a.mu.Unlock()
		for _, s := range stale {
			a.failRecv(s, "Se perdió la conexión")
		}
	}
}

// cancelar una recepción desde la interfaz
func (a *App) cancelTransfer(id string) {
	t := a.findTransfer(id)
	if t == nil {
		return
	}
	if t.Dir == "recv" {
		a.mu.Lock()
		var found *recvSession
		for _, s := range a.sessions {
			if s.t == t {
				found = s
			}
		}
		a.mu.Unlock()
		if found != nil {
			a.cancelRecv(found, "Cancelaste la recepción")
		}
		return
	}
	t.canceled.Store(true)
	a.mu.Lock()
	hook, cancel := t.cancelHook, t.cancel
	a.mu.Unlock()
	if hook != nil {
		hook() // avisa al otro equipo antes de cortar la conexión
	}
	if cancel != nil {
		cancel()
	}
}

// ---------------------------------------------------------------- nombres seguros

var reservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func sanitizeSegment(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 32, r == 127:
			b.WriteRune('_')
		case strings.ContainsRune(`<>:"|?*\/`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimRight(b.String(), ". ")
	out = strings.TrimLeft(out, " ")
	if out == "" {
		return ""
	}
	base := strings.ToUpper(strings.SplitN(out, ".", 2)[0])
	if reservedNames[base] {
		out = "_" + out
	}
	if r := []rune(out); len(r) > 150 {
		ext := filepath.Ext(out)
		if len([]rune(ext)) > 20 {
			ext = ""
		}
		out = string(r[:150-len([]rune(ext))]) + ext
	}
	return out
}

// sanitizeRel convierte "Fotos/../a.jpg" en segmentos seguros ["Fotos","a.jpg"].
func sanitizeRel(name string) []string {
	name = strings.ReplaceAll(name, "\\", "/")
	var segs []string
	for _, p := range strings.Split(name, "/") {
		if p == "" || p == "." || p == ".." {
			continue
		}
		if s := sanitizeSegment(p); s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		segs = []string{"archivo"}
	}
	return segs
}

// assignTopFolders decide un nombre libre para cada carpeta de primer nivel
// (así "Fotos" no se mezcla con una carpeta "Fotos" que ya existía).
func (s *recvSession) assignTopFolders() {
	for _, segs := range s.rels {
		if len(segs) < 2 {
			continue
		}
		top := segs[0]
		if _, ok := s.top[top]; ok {
			continue
		}
		name := top
		for i := 1; ; i++ {
			if _, err := os.Lstat(filepath.Join(s.dest, name)); os.IsNotExist(err) {
				break
			}
			name = fmt.Sprintf("%s (%d)", top, i)
		}
		s.top[top] = name
	}
}

func (s *recvSession) topFolderPath() string {
	if len(s.top) == 1 {
		for _, v := range s.top {
			return filepath.Join(s.dest, v)
		}
	}
	return ""
}

func (s *recvSession) targetPath(idx int) (string, error) {
	segs := append([]string(nil), s.rels[idx]...)
	if len(segs) >= 2 {
		if mapped, ok := s.top[segs[0]]; ok {
			segs[0] = mapped
		}
	}
	p := filepath.Join(append([]string{s.dest}, segs...)...)
	rel, err := filepath.Rel(s.dest, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("ruta no permitida")
	}
	return p, nil
}

// moveUnique mueve src a dst; si dst existe, usa "nombre (1).ext".
func moveUnique(src, dst string) (string, error) {
	ext := filepath.Ext(dst)
	base := strings.TrimSuffix(dst, ext)
	cand := dst
	for i := 1; i < 10000; i++ {
		if _, err := os.Lstat(cand); os.IsNotExist(err) {
			var rerr error
			for try := 0; try < 5; try++ { // el antivirus a veces retiene el archivo un instante
				if rerr = os.Rename(src, cand); rerr == nil {
					return cand, nil
				}
				time.Sleep(150 * time.Millisecond)
			}
			return "", rerr
		}
		cand = fmt.Sprintf("%s (%d)%s", base, i, ext)
	}
	return "", errors.New("demasiados archivos con el mismo nombre")
}

// ---------------------------------------------------------------- cliente (envía)

// newPeerClient crea un cliente HTTPS que acepta certificados propios, pero
// deja pasar la huella al verificador para que la compare o la guarde.
func newPeerClient(verify func(fp string) error) *http.Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, // certificado propio; la huella se valida abajo
			MinVersion:         tls.VersionTLS12,
			NextProtos:         []string{"http/1.1"},
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 {
					return errors.New("sin certificado")
				}
				sum := sha256.Sum256(raw[0])
				return verify(hex.EncodeToString(sum[:]))
			},
		},
		TLSNextProto:        map[string]func(string, *tls.Conn) http.RoundTripper{},
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 8 * time.Second,
		MaxIdleConnsPerHost: uploadWorkers + 1,
		IdleConnTimeout:     30 * time.Second,
		DisableCompression:  true,
	}
	return &http.Client{Transport: tr}
}

func (a *App) peerClient(expectedFP string) *http.Client {
	return newPeerClient(func(fp string) error {
		if expectedFP != "" && fp != expectedFP {
			return errors.New("la huella del equipo no coincide")
		}
		return nil
	})
}

type sendFile struct {
	abs   string
	rel   string
	size  int64
	mtime int64
}

func expandSelection(items []*FileItem) ([]sendFile, int, error) {
	var out []sendFile
	skipped := 0
	for _, it := range items {
		st, err := os.Stat(it.Path)
		if err != nil {
			return nil, 0, fmt.Errorf("no encuentro «%s»; quizá lo movieron o lo borraron", it.Name)
		}
		if !st.IsDir() {
			out = append(out, sendFile{abs: it.Path, rel: it.Name, size: st.Size(), mtime: st.ModTime().Unix()})
			continue
		}
		root := it.Path
		parent := filepath.Dir(root)
		err = filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
			if werr != nil {
				skipped++
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				skipped++
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				skipped++
				return nil
			}
			rel, rerr := filepath.Rel(parent, p)
			if rerr != nil {
				skipped++
				return nil
			}
			out = append(out, sendFile{abs: p, rel: filepath.ToSlash(rel), size: info.Size(), mtime: info.ModTime().Unix()})
			return nil
		})
		if err != nil {
			return nil, 0, err
		}
	}
	return out, skipped, nil
}

// progressReader lee el archivo y suma lo enviado al progreso. Anota el último
// momento en que avanzó para poder detectar una conexión que se quedó muda.
type progressReader struct {
	r       io.Reader
	t       *Transfer
	a       *App
	counted *int64 // bytes de este archivo ya sumados al progreso
	last    atomic.Int64
	readErr error // error al leer el archivo local (no es de la red)
}

// slowKBps limita la velocidad de envío; solo se usa para pruebas y capturas
// de pantalla (variable de entorno PASALO_SLOW_KBPS).
var slowKBps, _ = strconv.Atoi(os.Getenv("PASALO_SLOW_KBPS"))

func (p *progressReader) Read(b []byte) (int, error) {
	if slowKBps > 0 {
		if max := slowKBps * 1024 / 20; len(b) > max {
			b = b[:max]
		}
		time.Sleep(50 * time.Millisecond)
	}
	n, err := p.r.Read(b)
	if n > 0 {
		p.t.done.Add(int64(n))
		*p.counted += int64(n)
		p.last.Store(time.Now().UnixNano())
		p.a.touch()
	}
	if err != nil && err != io.EOF {
		p.readErr = err
	}
	return n, err
}

func (a *App) startSend(deviceID string) (*Transfer, error) {
	a.mu.Lock()
	dev := a.devices[deviceID]
	var devCopy Device
	if dev != nil {
		devCopy = *dev
	}
	items := make([]*FileItem, len(a.selection))
	for i, it := range a.selection {
		cp := *it
		items[i] = &cp
	}
	a.mu.Unlock()
	if dev == nil {
		return nil, errors.New("ese equipo ya no aparece; pulsa Recibir en él y vuelve a intentar")
	}
	if len(items) == 0 {
		return nil, errEmptySelection
	}
	if a.hasActiveSend() {
		return nil, errors.New("ya hay un envío en curso")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &Transfer{
		ID: randomID(6), Dir: "send", Peer: devCopy.Name, Status: "preparing",
		Started: time.Now(), cancel: cancel,
	}
	a.addTransfer(t)
	go func() {
		defer cancel()
		a.runSend(ctx, t, devCopy, items)
	}()
	return t, nil
}

// fatalError es un fallo que no se arregla reintentando (el archivo cambió, el
// otro equipo canceló, no hay espacio...).
type fatalError struct{ msg string }

func (e *fatalError) Error() string { return e.msg }

func fatal(format string, args ...any) error { return &fatalError{fmt.Sprintf(format, args...)} }

func isFatal(err error) bool {
	var fe *fatalError
	return errors.As(err, &fe) || errors.Is(err, errPeerCanceled)
}

// errOffset: el otro equipo tiene guardado un tramo distinto al que se esperaba.
type errOffset struct{ have int64 }

func (e *errOffset) Error() string { return "el otro equipo tiene guardado otro tramo del archivo" }

func (a *App) runSend(ctx context.Context, t *Transfer, dev Device, items []*FileItem) {
	files, skipped, err := expandSelection(items)
	if err != nil {
		a.setStatus(t, "error", err.Error())
		return
	}
	if len(files) == 0 {
		a.setStatus(t, "error", "No hay archivos para enviar (las carpetas vacías no se envían)")
		return
	}
	var total int64
	for _, f := range files {
		total += f.size
	}
	a.mu.Lock()
	t.Total, t.Files, t.Skipped = total, len(files), skipped
	t.Status = "waiting"
	a.mu.Unlock()
	a.touch()

	// Se comprueba el camino justo ahora: si no se puede entrar al otro equipo, se
	// explica por qué en vez de dejar el envío esperando.
	pr, err := a.resolveDevice(ctx, dev)
	if err != nil {
		if ctx.Err() != nil {
			a.setStatus(t, "canceled", "Cancelaste el envío")
			return
		}
		a.setStatus(t, "error", whyUnreachable(netErrKind(err), dev.Name))
		return
	}
	if pr.info.ID != dev.ID {
		a.setStatus(t, "error", "En esa dirección ahora hay otro equipo. Vuelve a buscar en la lista.")
		return
	}
	dev.Addr = pr.host

	client := a.peerClient(dev.FP)
	base := "https://" + net.JoinHostPort(dev.Addr, strconv.Itoa(dev.Port))
	session := ""
	fail := func(err error) {
		switch {
		case errors.Is(err, errPeerCanceled):
			a.setStatus(t, "canceled", "El otro equipo canceló la recepción")
		case t.canceled.Load() || errors.Is(err, context.Canceled):
			a.setStatus(t, "canceled", "Cancelaste el envío")
		default:
			a.setStatus(t, "error", describeSendError(err, dev.Name))
			if session != "" {
				postCancel(client, base, session)
			}
		}
	}

	offer := offerReq{From: a.selfInfo()}
	for _, f := range files {
		offer.Files = append(offer.Files, offerFile{Name: f.rel, Size: f.size, MTime: f.mtime})
	}
	body, _ := json.Marshal(offer)
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/v1/offer", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		fail(err)
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	canResume := false
	switch resp.StatusCode {
	case 200:
		var or offerResp
		_ = json.Unmarshal(raw, &or)
		session, canResume = or.Session, or.Resume
	case 403:
		a.setStatus(t, "rejected", "Rechazaron la transferencia")
		return
	case 409:
		a.setStatus(t, "error", dev.Name+" ya no está en modo Recibir")
		return
	case 507:
		var er errResp
		_ = json.Unmarshal(raw, &er)
		a.setStatus(t, "error", fmt.Sprintf("No alcanza el espacio en «%s»: hacen falta %s y tiene %s libres.", dev.Name, fmtBytes(er.Need), fmtBytes(er.Free)))
		return
	default:
		var er errResp
		_ = json.Unmarshal(raw, &er)
		msg := er.Error
		if msg == "" {
			msg = resp.Status
		}
		a.setStatus(t, "error", "El otro equipo respondió: "+msg)
		return
	}
	if session == "" {
		a.setStatus(t, "error", "Respuesta inesperada del otro equipo")
		return
	}
	a.mu.Lock()
	t.Status = "active"
	t.cancelHook = func() { postCancel(client, base, session) }
	a.mu.Unlock()
	a.touch()

	// Varios archivos a la vez: con muchos archivos chicos la espera de cada uno
	// pesa más que los datos, y así el Wi-Fi no se queda ocioso.
	wctx, wcancel := context.WithCancel(ctx)
	defer wcancel()
	var firstErr error
	var once sync.Once
	var wg sync.WaitGroup
	jobs := make(chan int)
	workers := uploadWorkers
	if len(files) < workers {
		workers = len(files)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if wctx.Err() != nil {
					continue
				}
				a.mu.Lock()
				t.Current = files[i].rel
				a.mu.Unlock()
				a.touch()
				if err := a.uploadFile(wctx, client, base, session, i, files[i], t, canResume); err != nil {
					once.Do(func() { firstErr = err; wcancel() })
					continue
				}
				t.filesDone.Add(1)
				a.touch()
			}
		}()
	}
feed:
	for i := range files {
		select {
		case jobs <- i:
		case <-wctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr == nil && ctx.Err() != nil {
		firstErr = ctx.Err()
	}
	if firstErr != nil {
		fail(firstErr)
		return
	}

	req, _ = http.NewRequestWithContext(ctx, "POST", base+"/v1/finish/"+session, nil)
	resp, err = client.Do(req)
	if err != nil {
		fail(err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		a.setStatus(t, "error", "El otro equipo no pudo terminar de guardar los archivos")
		return
	}
	a.mu.Lock()
	t.Current = ""
	a.mu.Unlock()
	a.setStatus(t, "done", "")
}

var errPeerCanceled = errors.New("el otro equipo canceló")

func postCancel(c *http.Client, base, sid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/v1/cancel/"+sid, nil)
	if resp, err := c.Do(req); err == nil {
		resp.Body.Close()
	}
}

// uploadFile sube un archivo. Si la conexión se corta (Wi-Fi que se va un
// momento, cable flojo), pregunta hasta dónde llegó y continúa desde ahí, en
// vez de empezar de cero; se rinde si en un par de minutos no hay avance.
func (a *App) uploadFile(ctx context.Context, c *http.Client, base, sid string, idx int, f sendFile, t *Transfer, canResume bool) error {
	var counted int64 // bytes de este archivo ya sumados al progreso
	var offset int64
	var firstFail time.Time
	pause := time.Second
	for {
		t.done.Add(offset - counted)
		counted = offset
		before := counted
		err := a.uploadAttempt(ctx, c, base, sid, idx, f, t, offset, &counted)
		if err == nil {
			a.setNote(t, "")
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var eo *errOffset
		if errors.As(err, &eo) { // el otro equipo dice cuánto tiene: se continúa desde ahí
			offset = eo.have
			continue
		}
		if isFatal(err) || !canResume {
			return err
		}
		if counted > before {
			firstFail = time.Time{} // avanzó algo: el plazo empieza de nuevo
			pause = time.Second
		}
		if firstFail.IsZero() {
			firstFail = time.Now()
		}
		if time.Since(firstFail) > retryWindow {
			return err
		}
		a.setNote(t, "Se cortó la conexión. Reconectando…")
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return ctx.Err()
		}
		if pause < 5*time.Second {
			pause += time.Second
		}
		st, serr := a.fetchStatus(ctx, c, base, sid, idx)
		switch {
		case serr != nil && isFatal(serr):
			return serr
		case serr != nil:
			// no se pudo preguntar (sigue sin red): se vuelve a intentar con lo mismo
		case st.State == "done":
			t.done.Add(f.size - counted)
			counted = f.size
			a.setNote(t, "")
			return nil
		case st.State == "partial":
			offset = st.Bytes
		default:
			offset = 0
		}
	}
}

func (a *App) fetchStatus(ctx context.Context, c *http.Client, base, sid string, idx int) (statusResp, error) {
	var st statusResp
	cx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cx, "GET", fmt.Sprintf("%s/v1/status/%s/%d", base, sid, idx), nil)
	if err != nil {
		return st, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return st, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&st)
		return st, err
	case 404, 410:
		return st, fatal("El otro equipo cerró la transferencia")
	}
	return st, fmt.Errorf("el otro equipo respondió %d", resp.StatusCode)
}

// uploadAttempt hace un intento de subir el archivo desde offset hasta el final.
func (a *App) uploadAttempt(ctx context.Context, c *http.Client, base, sid string, idx int, f sendFile, t *Transfer, offset int64, counted *int64) error {
	fh, err := os.Open(f.abs)
	if err != nil {
		return fatal("no pude leer «%s»: %v", filepath.Base(f.abs), err)
	}
	defer fh.Close()
	if st, e := fh.Stat(); e == nil && st.Size() != f.size {
		return fatal("«%s» cambió mientras se enviaba. Vuelve a enviarlo.", filepath.Base(f.abs))
	}
	if offset > 0 {
		if _, err := fh.Seek(offset, io.SeekStart); err != nil {
			return fatal("no pude leer «%s»: %v", filepath.Base(f.abs), err)
		}
	}
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr := &progressReader{r: fh, t: t, a: a, counted: counted}
	pr.last.Store(time.Now().UnixNano())
	// vigila que los datos sigan avanzando; si se quedan quietos, se corta el intento
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		tk := time.NewTicker(time.Second)
		defer tk.Stop()
		for {
			select {
			case <-stopWatch:
				return
			case <-tk.C:
				if time.Since(time.Unix(0, pr.last.Load())) > stallLimit {
					cancel()
					return
				}
			}
		}
	}()

	remain := f.size - offset
	var rd io.Reader = pr
	if remain == 0 {
		rd = http.NoBody
	}
	req, err := http.NewRequestWithContext(actx, "PUT", fmt.Sprintf("%s/v1/upload/%s/%d", base, sid, idx), rd)
	if err != nil {
		return err
	}
	req.ContentLength = remain
	req.Header.Set("Content-Type", "application/octet-stream")
	if offset > 0 {
		req.Header.Set(offsetHeader, strconv.FormatInt(offset, 10))
	}
	resp, err := c.Do(req)
	if err != nil {
		switch {
		case pr.readErr != nil:
			return fatal("no pude leer «%s»: %v", filepath.Base(f.abs), pr.readErr)
		case strings.Contains(err.Error(), "ContentLength="):
			return fatal("«%s» cambió mientras se enviaba. Vuelve a enviarlo.", filepath.Base(f.abs))
		}
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	switch resp.StatusCode {
	case 200:
		return nil
	case 409:
		var er errResp
		if json.Unmarshal(raw, &er) == nil && er.Error == "offset" {
			return &errOffset{have: er.Have}
		}
		return fmt.Errorf("el otro equipo está ocupado con ese archivo")
	case 410:
		return errPeerCanceled
	case 404:
		return fatal("El otro equipo cerró la transferencia")
	case 400, 403:
		return fatal("el otro equipo no aceptó «%s» (%d)", filepath.Base(f.abs), resp.StatusCode)
	}
	var er errResp
	_ = json.Unmarshal(raw, &er)
	return fmt.Errorf("el otro equipo no pudo guardar «%s» (%d) %s", filepath.Base(f.abs), resp.StatusCode, er.Error)
}

func describeSendError(err error, peer string) string {
	var fe *fatalError
	if errors.As(err, &fe) {
		return fe.msg
	}
	switch k := netErrKind(err); k {
	case "identity", "refused", "unreachable":
		return whyUnreachable(k, peer)
	case "timeout":
		return "Se perdió la conexión con «" + peer + "» y no volvió. Revisa que sigan en la misma red y que Pásalo siga abierto allá."
	}
	return "Se interrumpió la conexión: " + err.Error()
}
