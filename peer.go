package main

import (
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
	"time"
)

const (
	copyBufSize   = 1 << 20
	offerWait     = 90 * time.Second
	idleReadLimit = 60 * time.Second
)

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
	Proto     int    `json:"proto,omitempty"`
	Receiving bool   `json:"receiving"`
}

type offerFile struct {
	Name  string `json:"name"` // ruta relativa con "/"
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

type offerReq struct {
	From        peerInfo    `json:"from"`
	Files       []offerFile `json:"files"`
	TransferKey string      `json:"transferKey,omitempty"`
	ChunkSize   int64       `json:"chunkSize,omitempty"`
}

type offerResp struct {
	Session   string         `json:"session"`
	Proto     int            `json:"proto,omitempty"`
	ChunkSize int64          `json:"chunkSize,omitempty"`
	Completed []int          `json:"completed,omitempty"`
	ChunkBits map[int]string `json:"chunkBits,omitempty"`
}

type errResp struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// ---------------------------------------------------------------- servidor (recibe)

type recvSession struct {
	id          string
	t           *Transfer
	dest        string
	files       []offerFile
	rels        [][]string // segmentos ya saneados
	top         map[string]string
	reserved    []string
	saved       map[int]string
	inFlight    map[int]bool
	transferKey string
	senderID    string
	chunkSize   int64
	bits        map[int]*chunkBitset
	parts       map[int]*partHandle
	lastPersist time.Time
	mu          sync.Mutex
	last        atomic.Int64 // unix nano de la última actividad
	finished    bool
}

func (s *recvSession) bump() { s.last.Store(time.Now().UnixNano()) }

func (a *App) peerTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{a.cert},
		ClientAuth:   tls.RequestClientCert,
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"http/1.1"},
	}
}

func peerCertFingerprint(r *http.Request) string {
	if r == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return ""
	}
	sum := sha256.Sum256(r.TLS.PeerCertificates[0].Raw)
	return hex.EncodeToString(sum[:])
}

func (a *App) peerHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", a.handleInfo)
	mux.HandleFunc("POST /v1/offer", a.handleOffer)
	mux.HandleFunc("POST /v1/text", a.handleText)
	mux.HandleFunc("PUT /v1/upload/{sid}/{idx}", a.handleUpload)
	mux.HandleFunc("PUT /v1/chunk/{sid}/{idx}/{cidx}", a.handleChunk)
	mux.HandleFunc("POST /v1/file-done/{sid}/{idx}", a.handleFileDone)
	mux.HandleFunc("GET /v1/status/{sid}", a.handleStatus)
	mux.HandleFunc("POST /v1/finish/{sid}", a.handleFinish)
	mux.HandleFunc("POST /v1/cancel/{sid}", a.handleCancel)
	return mux
}

func (a *App) startPeerServer(preferred int) error {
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

	srv := &http.Server{
		Handler:           a.peerHandler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	go func() { _ = srv.Serve(tls.NewListener(ln, a.peerTLSConfig())) }()
	go a.sessionJanitor()
	return nil
}

func (a *App) selfInfo() peerInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return peerInfo{
		ID: a.cfg.DeviceID, Name: a.cfg.DeviceName, OS: runtime.GOOS,
		Version: version, Proto: protocolVersion, Receiving: a.receiving,
	}
}

func (a *App) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.selfInfo())
}

func (a *App) handleOffer(w http.ResponseWriter, r *http.Request) {
	var req offerReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(&req); err != nil || len(req.Files) == 0 {
		writeJSON(w, 400, errResp{"oferta inválida"})
		return
	}
	a.mu.Lock()
	receiving, ask, dest := a.receiving, a.cfg.AskConfirm, a.cfg.DestDir
	a.mu.Unlock()
	if !receiving {
		writeJSON(w, 409, errResp{"not_receiving"})
		return
	}

	var total int64
	names := make([]string, 0, 4)
	for i, f := range req.Files {
		if f.Size < 0 {
			writeJSON(w, 400, errResp{"oferta inválida"})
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
	if host == "" && r.RemoteAddr == "p2p-send" {
		host = "Por código P2P"
	}

	// Negociar protocolo v2 por bloques si el emisor envía TransferKey y ChunkSize.
	chunkSize := req.ChunkSize
	if req.TransferKey != "" && chunkSize > 0 {
		if chunkSize < minChunkSize {
			chunkSize = minChunkSize
		}
		if chunkSize > maxChunkSize {
			chunkSize = maxChunkSize
		}
	} else {
		chunkSize = 0
	}

	// Verificar si existe una transferencia previa reanudable ya aprobada por este receptor.
	var prev *resumeRecord
	if req.TransferKey != "" && chunkSize > 0 {
		if rec := a.loadResume(req.TransferKey); rec != nil && rec.SenderID == req.From.ID && rec.ChunkSize == chunkSize && rec.Dest == dest {
			prev = rec
		}
	}

	peerFP := peerCertFingerprint(r)
	trusted := peerFP != "" && a.isTrustedPeer(peerFP)
	needConfirm := ask && !trusted && !(prev != nil && prev.Approved && req.From.ID != "")
	if needConfirm {
		a.mu.Lock()
		crowded := len(a.incoming) >= 5
		a.mu.Unlock()
		if crowded {
			writeJSON(w, 429, errResp{"demasiadas solicitudes"})
			return
		}
		in := &Incoming{
			ID: randomID(6), From: peerName, Addr: host,
			Count: len(req.Files), Total: total, Names: names,
			FP: peerFP, CanTrust: peerFP != "",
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
			writeJSON(w, 403, errResp{"rejected"})
			return
		}
	}

	// El destino pudo cambiar mientras esperaba la confirmación.
	a.mu.Lock()
	dest = a.cfg.DestDir
	a.mu.Unlock()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		writeJSON(w, 500, errResp{"No pude abrir la carpeta de destino: " + err.Error()})
		return
	}
	if prev != nil && prev.Dest != dest {
		prev = nil
	}

	s := &recvSession{
		id: randomID(16), dest: dest, files: req.Files,
		top: map[string]string{}, saved: map[int]string{}, inFlight: map[int]bool{},
		transferKey: req.TransferKey, senderID: req.From.ID, chunkSize: chunkSize,
		bits: map[int]*chunkBitset{}, parts: map[int]*partHandle{},
	}
	s.bump()
	for _, f := range req.Files {
		s.rels = append(s.rels, sanitizeRel(f.Name))
	}

	var alreadyBytes int64
	if prev != nil {
		for k, v := range prev.Top {
			s.top[k] = v
		}
		for idx, fs := range prev.Files {
			if idx < 0 || idx >= len(req.Files) {
				continue
			}
			if fs.Done {
				s.saved[idx] = fs.FinalPath
				alreadyBytes += req.Files[idx].Size
			} else if fs.Bits != "" && chunkSize > 0 {
				bs := decodeChunkBitset(fs.Bits, numChunks(req.Files[idx].Size, chunkSize))
				if bs.count() > 0 {
					s.bits[idx] = bs
					alreadyBytes += bs.receivedBytes(req.Files[idx].Size, chunkSize)
				}
			}
		}
	}

	// Comprobar espacio libre en el disco destino antes de empezar.
	needed := total - alreadyBytes
	if needed > 0 {
		if free, err := freeDiskSpace(dest); err == nil && free < uint64(needed)+diskReserveMargin {
			writeJSON(w, 507, errResp{fmt.Sprintf(
				"No hay suficiente espacio libre en el disco destino: necesitas %s y solo hay %s disponibles.",
				formatBytesShort(uint64(needed)), formatBytesShort(free),
			)})
			return
		}
	}

	// Si había una sesión anterior colgada con la misma TransferKey, cerrarla limpiamente
	// para liberar descriptores de archivos .part antes de continuar.
	var superseded []*recvSession
	recvRoute := "Wi-Fi / LAN local"
	recvWarn := false
	if r.ProtoMajor == 3 {
		recvRoute = "P2P QUIC directo"
	} else if host == "Por código P2P" {
		recvRoute = "P2P WebRTC"
	} else if isTailscaleHost(host) {
		recvRoute = "Tailscale"
		if a.remote != nil {
			if rt, warn := a.remote.peerRouteInfo(host); rt != "" {
				recvRoute = rt
				recvWarn = warn
			}
		}
	}
	t := &Transfer{
		ID: randomID(6), Dir: "recv", Peer: peerName, Status: "active", Route: recvRoute, RouteWarn: recvWarn,
		Total: total, Files: len(req.Files), Dest: dest, Started: time.Now(),
	}
	t.done.Store(alreadyBytes)
	t.filesDone.Store(int32(len(s.saved)))
	s.t = t

	a.mu.Lock()
	if req.TransferKey != "" {
		for _, old := range a.sessions {
			if old.transferKey == req.TransferKey && old.dest == dest {
				superseded = append(superseded, old)
			}
		}
	}
	a.reserveTopFoldersLocked(s)
	a.sessions[s.id] = s
	a.mu.Unlock()

	for _, old := range superseded {
		old.mu.Lock()
		old.finished = true
		old.mu.Unlock()
		old.closeAllParts(false)
		a.dropSession(old)
		a.setStatus(old.t, "canceled", "Reanudada en nueva conexión")
	}

	if chunkSize > 0 {
		s.mu.Lock()
		rec := s.buildResumeRecordLocked()
		s.lastPersist = time.Now()
		s.mu.Unlock()
		a.saveResume(rec)
	}

	a.addTransfer(t)
	completed, chunkBits := s.statusSnapshot()
	writeJSON(w, 200, offerResp{
		Session:   s.id,
		Proto:     protocolVersion,
		ChunkSize: chunkSize,
		Completed: completed,
		ChunkBits: chunkBits,
	})
}

func (a *App) session(id string) *recvSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

type activityReader struct {
	r            io.Reader
	s            *recvSession
	rc           *http.ResponseController
	t            *Transfer
	a            *App
	written      int64
	lastDeadline time.Time
}

func (ar *activityReader) Read(p []byte) (int, error) {
	if ar.t.canceled.Load() {
		return 0, errCanceled
	}
	now := time.Now()
	if ar.lastDeadline.IsZero() || now.Sub(ar.lastDeadline) >= time.Second {
		_ = ar.rc.SetReadDeadline(now.Add(idleReadLimit))
		ar.lastDeadline = now
	}
	n, err := ar.r.Read(p)
	if n > 0 {
		ar.written += int64(n)
		ar.t.done.Add(int64(n))
		ar.s.bump()
		ar.a.touchProgress()
	}
	return n, err
}

var errCanceled = errors.New("cancelado")

func (a *App) handleUpload(w http.ResponseWriter, r *http.Request) {
	s := a.session(r.PathValue("sid"))
	if s == nil {
		writeJSON(w, 404, errResp{"sesión desconocida"})
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx < 0 || idx >= len(s.files) {
		writeJSON(w, 400, errResp{"archivo inválido"})
		return
	}
	if r.ContentLength != s.files[idx].Size {
		writeJSON(w, 400, errResp{"tamaño inesperado"})
		return
	}
	s.mu.Lock()
	if s.finished || s.t.canceled.Load() {
		s.mu.Unlock()
		writeJSON(w, 410, errResp{"transferencia terminada"})
		return
	}
	if _, already := s.saved[idx]; already || s.inFlight[idx] {
		s.mu.Unlock()
		writeJSON(w, 409, errResp{"archivo duplicado"})
		return
	}
	s.inFlight[idx] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inFlight, idx)
		s.mu.Unlock()
	}()
	s.bump()

	final, err := s.targetPath(idx)
	if err != nil {
		writeJSON(w, 400, errResp{err.Error()})
		return
	}
	a.mu.Lock()
	s.t.Current = s.files[idx].Name
	a.mu.Unlock()
	a.touch()

	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		a.failRecv(s, "No pude crear la carpeta: "+err.Error())
		writeJSON(w, 500, errResp{err.Error()})
		return
	}
	part := final + ".pasalo-" + s.id[:6] + ".part"
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		a.failRecv(s, "No pude guardar el archivo: "+err.Error())
		writeJSON(w, 500, errResp{err.Error()})
		return
	}
	rc := http.NewResponseController(w)
	ar := &activityReader{r: r.Body, s: s, rc: rc, t: s.t, a: a}
	n, cerr := io.CopyBuffer(struct{ io.Writer }{f}, ar, make([]byte, copyBufSize)) // el envoltorio fuerza el búfer de 1 MB
	if cerr == nil && n != s.files[idx].Size {
		cerr = io.ErrUnexpectedEOF
	}
	if e := f.Close(); cerr == nil {
		cerr = e
	}
	if cerr == nil && s.t.canceled.Load() {
		cerr = errCanceled
	}
	if cerr != nil {
		_ = os.Remove(part)
		s.t.done.Add(-ar.written)
		if s.t.canceled.Load() {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		a.failRecv(s, describeRecvError(cerr))
		writeJSON(w, 500, errResp{cerr.Error()})
		return
	}
	final, err = moveUnique(part, final)
	if err != nil {
		_ = os.Remove(part)
		a.failRecv(s, "No pude terminar de guardar el archivo: "+err.Error())
		writeJSON(w, 500, errResp{err.Error()})
		return
	}
	if mt := s.files[idx].MTime; mt > 0 {
		tm := time.Unix(mt, 0)
		_ = os.Chtimes(final, tm, tm)
	}
	s.mu.Lock()
	s.saved[idx] = final
	s.mu.Unlock()
	s.t.filesDone.Add(1)
	a.mu.Lock()
	if s.t.Reveal == "" {
		s.t.Reveal = final
	}
	a.mu.Unlock()
	a.touch()
	writeJSON(w, 200, map[string]bool{"ok": true})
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
	rec := s.buildResumeRecordLocked()
	s.mu.Unlock()
	s.closeAllParts(false)
	if rec != nil {
		a.saveResume(rec)
	}
	a.setStatus(s.t, "error", msg)
	a.dropSession(s)
}

func (a *App) dropSession(s *recvSession) {
	a.mu.Lock()
	delete(a.sessions, s.id)
	for _, k := range s.reserved {
		delete(a.reservedDirs, k)
	}
	s.reserved = nil
	a.mu.Unlock()
}

func (a *App) handleFinish(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("sid")
	s := a.session(sid)
	if s == nil {
		if a.isCanceledSession(sid) {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		writeJSON(w, 404, errResp{"sesión desconocida"})
		return
	}
	s.mu.Lock()
	complete := len(s.saved) == len(s.files)
	s.finished = true
	s.mu.Unlock()
	s.closeAllParts(false)
	if !complete {
		a.setStatus(s.t, "error", "Faltaron archivos por recibir")
		a.dropSession(s)
		writeJSON(w, 409, errResp{"incompleto"})
		return
	}
	if s.transferKey != "" {
		a.deleteResume(s.transferKey)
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
	a.mu.Lock()
	a.canceledSessions[s.id] = time.Now()
	a.mu.Unlock()
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
	s.closeAllParts(true)
	if s.transferKey != "" {
		a.deleteResume(s.transferKey)
	}
	a.setStatus(s.t, "canceled", msg)
	a.dropSession(s)
}

func (a *App) isCanceledSession(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.canceledSessions[id]
	return ok
}

func (a *App) sessionJanitor() {
	for {
		time.Sleep(10 * time.Second)
		now := time.Now()
		a.mu.Lock()
		var stale []*recvSession
		for _, s := range a.sessions {
			limit := 3 * time.Minute
			if s.chunkSize > 0 {
				limit = 10 * time.Minute // dar margen a reconexiones por Internet
			}
			s.mu.Lock()
			if !s.finished && now.Sub(time.Unix(0, s.last.Load())) > limit {
				stale = append(stale, s)
			}
			s.mu.Unlock()
		}
		for id, ts := range a.canceledSessions {
			if now.Sub(ts) > 10*time.Minute {
				delete(a.canceledSessions, id)
			}
		}
		a.mu.Unlock()
		for _, s := range stale {
			a.failRecv(s, "Se perdió la conexión (el progreso parcial quedó guardado)")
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
	t.paused.Store(false)
	a.mu.Lock()
	hook, cancel := t.cancelHook, t.cancel
	wasPaused := t.Status == "paused"
	t.cancelHook = nil
	a.mu.Unlock()
	if hook != nil {
		hook() // avisa al otro equipo antes de cortar la conexión
	}
	if cancel != nil {
		cancel()
	}
	if wasPaused {
		a.setStatus(t, "canceled", "Cancelaste el envío")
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

// reserveTopFoldersLocked decide y reserva un nombre libre para cada carpeta
// de primer nivel (así dos envíos simultáneos con "Fotos" tampoco se mezclan).
func (a *App) reserveTopFoldersLocked(s *recvSession) {
	for _, segs := range s.rels {
		if len(segs) < 2 {
			continue
		}
		top := segs[0]
		if _, ok := s.top[top]; ok {
			continue
		}
		name := top
		var key string
		for i := 1; ; i++ {
			full := filepath.Join(s.dest, name)
			key = strings.ToLower(filepath.Clean(full))
			if !a.reservedDirs[key] {
				if _, err := os.Lstat(full); os.IsNotExist(err) {
					break
				}
			}
			name = fmt.Sprintf("%s (%d)", top, i)
		}
		a.reservedDirs[key] = true
		s.reserved = append(s.reserved, key)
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

// newPeerClientWithDialer crea un cliente HTTPS que acepta certificados propios,
// valida la huella y opcionalmente usa un dialer personalizado (p. ej. tsnet).
func newPeerClientWithDialer(verify func(fp string) error, dialFn func(ctx context.Context, network, addr string) (net.Conn, error)) *http.Client {
	if dialFn == nil {
		dialFn = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext
	}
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
		DialContext:         dialFn,
		TLSHandshakeTimeout: 20 * time.Second,
		WriteBufferSize:     256 << 10,
		ReadBufferSize:      256 << 10,
		MaxIdleConnsPerHost: 16,
		MaxConnsPerHost:     16,
		IdleConnTimeout:     60 * time.Second,
		DisableCompression:  true,
	}
	return &http.Client{Transport: tr}
}

func newPeerClient(verify func(fp string) error) *http.Client {
	return newPeerClientWithDialer(verify, nil)
}

func withClientCert(cl *http.Client, cert tls.Certificate) *http.Client {
	if len(cert.Certificate) > 0 {
		if tr, ok := cl.Transport.(*http.Transport); ok && tr.TLSClientConfig != nil {
			tr.TLSClientConfig.Certificates = []tls.Certificate{cert}
		}
	}
	return cl
}

func (a *App) peerClient(expectedFP string) *http.Client {
	return withClientCert(newPeerClient(func(fp string) error {
		if expectedFP != "" && fp != expectedFP {
			return errors.New("la huella del equipo no coincide")
		}
		return nil
	}), a.cert)
}

func (a *App) peerClientFor(dev Device) *http.Client {
	verify := func(fp string) error {
		if dev.FP != "" && fp != dev.FP {
			return errors.New("la huella del equipo no coincide")
		}
		return nil
	}
	if dev.P2PCode != "" && a.p2p != nil {
		return a.p2p.httpClientFor(dev.P2PCode, verify, a.cert)
	}
	if a.remote != nil && a.remote.connected() && (dev.Remote || isTailscaleHost(dev.Addr)) {
		return withClientCert(newPeerClientWithDialer(verify, a.remote.dialContext), a.cert)
	}
	return withClientCert(newPeerClientWithDialer(verify, nil), a.cert)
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

type progressReader struct {
	ctx context.Context
	r   io.Reader
	t   *Transfer
	a   *App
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
		p.a.touchProgress()
		if p.ctx != nil {
			p.a.throttle(p.ctx, n)
		}
	}
	return n, err
}

func (a *App) startSend(deviceID string) (*Transfer, error) {
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	dev := a.devices[deviceID]
	if dev == nil {
		a.mu.Unlock()
		cancel()
		return nil, errors.New("ese equipo ya no aparece; pulsa Recibir en él y vuelve a intentar")
	}
	if len(a.selection) == 0 {
		a.mu.Unlock()
		cancel()
		return nil, errEmptySelection
	}
	if a.hasActiveSendLocked() {
		a.mu.Unlock()
		cancel()
		return nil, errors.New("ya hay un envío en curso")
	}
	devCopy := *dev
	items := make([]*FileItem, len(a.selection))
	for i, it := range a.selection {
		items[i] = it.clone()
	}
	t := &Transfer{
		ID: randomID(6), Dir: "send", Peer: devCopy.Name, DeviceID: devCopy.ID,
		Status: "preparing", Route: devCopy.Route, RouteWarn: devCopy.RouteWarn,
		Started: time.Now(), cancel: cancel, items: items, peerDev: devCopy,
	}
	a.addTransferLocked(t)
	a.mu.Unlock()
	a.touch()
	go func() {
		defer cancel()
		a.runSend(ctx, t, devCopy, items)
	}()
	return t, nil
}

// pauseTransfer detiene un envío sin borrar el progreso parcial en el receptor.
func (a *App) pauseTransfer(id string) error {
	t := a.findTransfer(id)
	if t == nil {
		return errors.New("no encontré esa transferencia")
	}
	if t.Dir != "send" {
		return errors.New("solo se pueden pausar envíos")
	}
	a.mu.Lock()
	if !isRunningStatus(t.Status) {
		a.mu.Unlock()
		return nil
	}
	cancel := t.cancel
	a.mu.Unlock()
	t.paused.Store(true)
	if cancel != nil {
		cancel()
	}
	return nil
}

// resumeTransfer retoma un envío pausado o fallido exactamente donde quedó.
func (a *App) resumeTransfer(id string) error {
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	var t *Transfer
	for _, x := range a.transfers {
		if x.ID == id {
			t = x
			break
		}
	}
	if t == nil || t.Dir != "send" || len(t.items) == 0 || (t.DeviceID == "" && t.peerDev.Addr == "") {
		a.mu.Unlock()
		cancel()
		return errors.New("esa transferencia no se puede reanudar")
	}
	if t.Status != "paused" && t.Status != "error" {
		a.mu.Unlock()
		cancel()
		return errors.New("esa transferencia ya está en curso o terminada")
	}
	if a.hasActiveSendLocked() {
		a.mu.Unlock()
		cancel()
		return errors.New("ya hay un envío en curso")
	}
	var devCopy Device
	if dev := a.devices[t.DeviceID]; dev != nil {
		devCopy = *dev
	} else if t.peerDev.Addr != "" {
		devCopy = t.peerDev
	} else {
		a.mu.Unlock()
		cancel()
		return errors.New("ese equipo no aparece ahora; asegúrate de que esté en modo Recibir")
	}
	items := make([]*FileItem, len(t.items))
	for i, it := range t.items {
		items[i] = it.clone()
	}
	t.paused.Store(false)
	t.canceled.Store(false)
	t.Status = "preparing"
	t.Err = ""
	t.Ended = time.Time{}
	t.cancel = cancel
	t.cancelHook = nil
	a.updateSleepLocked()
	a.mu.Unlock()
	a.touch()

	go func() {
		defer cancel()
		a.runSend(ctx, t, devCopy, items)
	}()
	return nil
}

func (a *App) resolveTransferRoute(dev Device) (string, bool) {
	if dev.P2PCode != "" && a.p2p != nil {
		if rt := a.p2p.routeFor(dev.P2PCode); rt != "" {
			return rt, false
		}
		return "Por código P2P", false
	}
	if dev.Remote || isTailscaleHost(dev.Addr) {
		if a.remote != nil {
			if rt, warn := a.remote.peerRouteInfo(dev.Addr); rt != "" {
				return rt, warn
			}
		}
		return "Tailscale", false
	}
	return "Wi-Fi / LAN local", false
}

func (a *App) runSend(ctx context.Context, t *Transfer, dev Device, items []*FileItem) {
	files, _, err := expandSelection(items)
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
	route, routeWarn := a.resolveTransferRoute(dev)
	a.mu.Lock()
	t.Total, t.Files = total, len(files)
	t.Status = "waiting"
	t.Route, t.RouteWarn = route, routeWarn
	a.mu.Unlock()
	a.touch()

	client := a.peerClientFor(dev)
	defer client.CloseIdleConnections()
	base := "https://" + net.JoinHostPort(dev.Addr, strconv.Itoa(dev.Port))
	session := ""
	fail := func(err error, sendCancel bool) {
		switch {
		case t.paused.Load():
			a.setStatus(t, "paused", "En pausa · el progreso quedó guardado")
		case errors.Is(err, errPeerCanceled):
			a.setStatus(t, "canceled", "El otro equipo canceló la recepción")
		case t.canceled.Load() || errors.Is(err, context.Canceled):
			a.setStatus(t, "canceled", "Cancelaste el envío")
		case errors.Is(err, errFatalSend):
			if err.Error() == "rejected" {
				a.setStatus(t, "rejected", "Rechazaron la transferencia")
			} else if err.Error() == "not_receiving" {
				a.setStatus(t, "error", dev.Name+" ya no está en modo Recibir")
			} else {
				a.setStatus(t, "error", err.Error())
			}
		default:
			a.setStatus(t, "error", describeSendError(err))
			if sendCancel && session != "" {
				postCancel(client, base, session)
			}
		}
	}

	isWAN := dev.Remote || dev.P2PCode != ""
	chunkSize := transferChunkSize
	if isWAN && transferChunkSize == defaultChunkSize {
		chunkSize = wanChunkSize
	}

	self := a.selfInfo()
	offer := offerReq{From: self, ChunkSize: chunkSize}
	for _, f := range files {
		offer.Files = append(offer.Files, offerFile{Name: f.rel, Size: f.size, MTime: f.mtime})
	}
	offer.TransferKey = computeTransferKey(self.ID, offer.Files)

	or, err := a.sendOfferRequest(ctx, client, base, offer)
	if err != nil {
		fail(err, false)
		return
	}
	session = or.Session
	route, routeWarn = a.resolveTransferRoute(dev)
	a.mu.Lock()
	t.Status = "active"
	t.Route, t.RouteWarn = route, routeWarn
	t.cancelHook = func() { postCancel(client, base, session) }
	a.mu.Unlock()
	a.touch()

	// Actualizar ruta/latencia/FEC en vivo durante envíos WAN/P2P.
	routeDone := make(chan struct{})
	if isWAN {
		go func() {
			tk := time.NewTicker(2 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-routeDone:
					return
				case <-ctx.Done():
					return
				case <-tk.C:
					rt, warn := a.resolveTransferRoute(dev)
					a.mu.Lock()
					changed := t.Route != rt || t.RouteWarn != warn
					t.Route, t.RouteWarn = rt, warn
					a.mu.Unlock()
					if changed {
						a.touchProgress()
					}
				}
			}
		}()
	}
	defer close(routeDone)

	if or.ChunkSize > 0 {
		if err := a.runSendV2(ctx, client, base, offer, or, files, isWAN, t); err != nil {
			// En v2/v3 no enviamos /cancel en fallos de red para conservar el progreso parcial.
			fail(err, false)
			return
		}
		a.mu.Lock()
		t.Current = ""
		a.mu.Unlock()
		a.setStatus(t, "done", "")
		return
	}

	// Compatibilidad con receptores Pásalo v1 (sin bloques).
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			fail(err, true)
			return
		}
		a.mu.Lock()
		t.Current = f.rel
		a.mu.Unlock()
		a.touch()
		if err := a.uploadOne(ctx, client, base, session, i, f, t); err != nil {
			fail(err, true)
			return
		}
		t.filesDone.Add(1)
		a.touch()
	}
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/v1/finish/"+session, nil)
	resp, err := client.Do(req)
	if err != nil {
		fail(err, true)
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

func (a *App) uploadOne(ctx context.Context, c *http.Client, base, sid string, idx int, f sendFile, t *Transfer) error {
	fh, err := os.Open(f.abs)
	if err != nil {
		return fmt.Errorf("no pude leer «%s»: %w", filepath.Base(f.abs), err)
	}
	defer fh.Close()
	var rd io.Reader = &progressReader{ctx: ctx, r: fh, t: t, a: a}
	if f.size == 0 {
		rd = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, "PUT", fmt.Sprintf("%s/v1/upload/%s/%d", base, sid, idx), rd)
	if err != nil {
		return err
	}
	req.ContentLength = f.size
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	switch resp.StatusCode {
	case 200:
		return nil
	case 410:
		return errPeerCanceled
	}
	return fmt.Errorf("el otro equipo no pudo guardar «%s» (%d)", filepath.Base(f.abs), resp.StatusCode)
}

func describeSendError(err error) string {
	var ne net.Error
	msg := err.Error()
	switch {
	case strings.Contains(msg, "huella"):
		return "El equipo cambió de identidad. Vuelve a buscarlo en la lista."
	case errors.As(err, &ne) && ne.Timeout():
		return "No pude conectar con el otro equipo (se acabó el tiempo). Revisa que ambos tengan buena conexión y «Por Internet» activo si están en distintos Wi-Fi."
	case strings.Contains(msg, "connection refused"), strings.Contains(msg, "actively refused"):
		return "El otro equipo rechazó la conexión. ¿Sigue abierto Pásalo en modo Recibir?"
	case strings.Contains(msg, "no pude leer"), strings.Contains(msg, "no pudo guardar"):
		return msg
	}
	return "Se interrumpió la conexión: " + msg
}
