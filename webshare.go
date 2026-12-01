package main

import (
	"archive/zip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const defaultWebSharePort = 47626

// WebShareEndpoint representa una dirección IP/red desde la que se puede abrir el portal QR.
type WebShareEndpoint struct {
	IP       string `json:"ip"`
	Label    string `json:"label"`
	URL      string `json:"url"`
	Selected bool   `json:"selected,omitempty"`
}

// WebShareView describe el estado del portal web/QR para celulares y navegadores.
type WebShareView struct {
	Active     bool               `json:"active"`
	URL        string             `json:"url,omitempty"`
	URLs       []string           `json:"urls,omitempty"`
	Endpoints  []WebShareEndpoint `json:"endpoints,omitempty"`
	Port       int                `json:"port,omitempty"`
	QRSvg      string             `json:"qrSvg,omitempty"`
	Hits       int                `json:"hits,omitempty"`
	LastClient string             `json:"lastClient,omitempty"`
	Error      string             `json:"error,omitempty"`
}

type webShareFile struct {
	Idx  int    `json:"idx"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type webShareManager struct {
	app *App

	mu         sync.Mutex
	srv        *http.Server
	ln         net.Listener
	port       int
	token      string
	selectedIP string
	hits       int
	lastClient string
	err        string
}

func newWebShareManager(a *App) *webShareManager {
	return &webShareManager{app: a}
}

// qrCodeSVG genera un código QR vectorial compacto (<svg> con un solo <path>).
func qrCodeSVG(content string) (string, error) {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return "", err
	}
	bitmap := q.Bitmap()
	size := len(bitmap)
	if size == 0 {
		return "", errors.New("qr vacío")
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="Código QR de Pásalo">`, size, size)
	b.WriteString(`<rect width="100%" height="100%" fill="#ffffff"/><path fill="#0f172a" d="`)
	for y, row := range bitmap {
		for x, dark := range row {
			if dark {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x, y)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

func (m *webShareManager) start() error {
	m.app.invalidateNetworkCache()
	m.mu.Lock()
	if m.srv != nil {
		m.mu.Unlock()
		return nil
	}
	var ln net.Listener
	var err error
	for i := 0; i < 10; i++ {
		ln, err = net.Listen("tcp4", "0.0.0.0:"+strconv.Itoa(defaultWebSharePort+i))
		if err == nil {
			break
		}
	}
	if err != nil {
		ln, err = net.Listen("tcp4", "0.0.0.0:0")
	}
	if err != nil {
		ln, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		m.err = "No pude abrir el puerto del portal QR: " + err.Error()
		m.mu.Unlock()
		m.app.touch()
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	tok := randomID(12)
	srv := &http.Server{
		Handler:           m.handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	m.ln = ln
	m.srv = srv
	m.port = port
	m.token = tok
	m.hits = 0
	m.lastClient = ""
	m.err = ""
	m.mu.Unlock()

	log.Printf("[portal QR] escuchando en 0.0.0.0:%d", port)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("portal QR: %v", err)
		}
	}()
	m.app.touch()
	return nil
}

func (m *webShareManager) stop() {
	m.mu.Lock()
	srv := m.srv
	m.srv = nil
	m.ln = nil
	m.port = 0
	m.token = ""
	m.hits = 0
	m.lastClient = ""
	m.err = ""
	m.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
		m.app.touch()
	}
}

func (m *webShareManager) rotate() error {
	m.app.invalidateNetworkCache()
	m.mu.Lock()
	if m.srv == nil {
		m.mu.Unlock()
		return m.start()
	}
	m.token = randomID(12)
	m.hits = 0
	m.lastClient = ""
	m.mu.Unlock()
	m.app.touch()
	return nil
}

func (m *webShareManager) selectIP(ip string) {
	m.mu.Lock()
	m.selectedIP = strings.TrimSpace(ip)
	m.mu.Unlock()
	m.app.touch()
}

func (m *webShareManager) recordHit(remoteAddr string) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if host == "127.0.0.1" || host == "::1" {
		return
	}
	m.mu.Lock()
	m.hits++
	m.lastClient = host
	m.mu.Unlock()
	m.app.touch()
}

func (m *webShareManager) snapshot(ipInfos []localIPInfo, remoteIP string) WebShareView {
	m.mu.Lock()
	active := m.srv != nil
	port := m.port
	tok := m.token
	selIP := m.selectedIP
	hits := m.hits
	lastClient := m.lastClient
	errMsg := m.err
	m.mu.Unlock()

	if !active {
		return WebShareView{Error: errMsg}
	}
	seen := make(map[string]bool, len(ipInfos)+2)
	endpoints := make([]WebShareEndpoint, 0, len(ipInfos)+1)
	urls := make([]string, 0, len(ipInfos)+1)
	addEP := func(ip, label string) {
		if ip == "" || seen[ip] {
			return
		}
		seen[ip] = true
		u := fmt.Sprintf("http://%s:%d/s/%s", ip, port, tok)
		urls = append(urls, u)
		endpoints = append(endpoints, WebShareEndpoint{IP: ip, Label: label, URL: u})
	}
	for _, info := range ipInfos {
		lbl := info.Name
		if lbl == "" {
			lbl = "Red local"
		}
		addEP(info.IP, lbl)
	}
	if remoteIP != "" {
		addEP(remoteIP, "Tailscale")
	}
	if len(endpoints) == 0 {
		addEP("127.0.0.1", "Este equipo")
	}

	selIdx := 0
	if selIP != "" {
		for i, ep := range endpoints {
			if ep.IP == selIP {
				selIdx = i
				break
			}
		}
	}
	endpoints[selIdx].Selected = true
	primary := endpoints[selIdx].URL
	svg, _ := qrCodeSVG(primary)
	return WebShareView{
		Active:     true,
		URL:        primary,
		URLs:       urls,
		Endpoints:  endpoints,
		Port:       port,
		QRSvg:      svg,
		Hits:       hits,
		LastClient: lastClient,
	}
}

func (m *webShareManager) validToken(got string) bool {
	m.mu.Lock()
	want := m.token
	m.mu.Unlock()
	if want == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (m *webShareManager) expandedSelection() []sendFile {
	m.app.mu.Lock()
	items := make([]*FileItem, len(m.app.selection))
	for i, it := range m.app.selection {
		items[i] = it.clone()
	}
	m.app.mu.Unlock()
	if len(items) == 0 {
		return nil
	}
	files, _, _ := expandSelection(items)
	return files
}

func (m *webShareManager) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "Pásalo está activo aquí. Escanea el código QR en la pantalla del computador para entrar con tu enlace privado.")
	})
	mux.HandleFunc("GET /s/{tok}", m.handlePage)
	mux.HandleFunc("GET /s/{tok}/", m.handlePage)
	mux.HandleFunc("GET /s/{tok}/api/state", m.handleState)
	mux.HandleFunc("GET /s/{tok}/api/download/{idx}", m.handleDownload)
	mux.HandleFunc("GET /s/{tok}/api/download-all", m.handleDownloadAll)
	mux.HandleFunc("POST /s/{tok}/api/upload", m.handleUpload)
	mux.HandleFunc("POST /s/{tok}/api/text", m.handleText)
	return mux
}

func (m *webShareManager) handlePage(w http.ResponseWriter, r *http.Request) {
	tok := r.PathValue("tok")
	if !m.validToken(tok) {
		http.Error(w, "Enlace de Pásalo vencido o no válido.", http.StatusForbidden)
		return
	}
	m.recordHit(r.RemoteAddr)
	raw, err := fs.ReadFile(webFS, "web/mobile.html")
	if err != nil {
		http.Error(w, "Portal no disponible", http.StatusInternalServerError)
		return
	}
	m.app.mu.Lock()
	devName := m.app.cfg.DeviceName
	m.app.mu.Unlock()
	page := strings.NewReplacer(
		"__TOKEN__", tok,
		"__DEVICE__", html.EscapeString(devName),
		"__VERSION__", version,
	).Replace(string(raw))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, page)
}

func (m *webShareManager) handleState(w http.ResponseWriter, r *http.Request) {
	if !m.validToken(r.PathValue("tok")) {
		writeJSON(w, 403, errResp{"enlace no válido"})
		return
	}
	files := m.expandedSelection()
	out := make([]webShareFile, 0, len(files))
	for i, f := range files {
		out = append(out, webShareFile{Idx: i, Name: f.rel, Size: f.size})
	}
	m.app.mu.Lock()
	devName := m.app.cfg.DeviceName
	destName := filepath.Base(m.app.cfg.DestDir)
	notes := append([]QuickNote(nil), m.app.notes...)
	m.app.mu.Unlock()
	if notes == nil {
		notes = []QuickNote{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{
		"device":   devName,
		"destName": destName,
		"files":    out,
		"notes":    notes,
	})
}

func setAttachmentHeader(w http.ResponseWriter, filename string) {
	base := filepath.Base(strings.ReplaceAll(filename, "\\", "/"))
	ascii := strings.Map(func(r rune) rune {
		if r >= 32 && r < 127 && r != '"' && r != '\\' {
			return r
		}
		return '_'
	}, base)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, url.PathEscape(base)))
}

func (m *webShareManager) handleDownload(w http.ResponseWriter, r *http.Request) {
	if !m.validToken(r.PathValue("tok")) {
		http.Error(w, "Enlace no válido", http.StatusForbidden)
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	files := m.expandedSelection()
	if err != nil || idx < 0 || idx >= len(files) {
		http.Error(w, "Archivo no encontrado", http.StatusNotFound)
		return
	}
	sf := files[idx]
	fh, err := os.Open(sf.abs)
	if err != nil {
		http.Error(w, "No pude leer el archivo", http.StatusNotFound)
		return
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil || st.IsDir() {
		http.Error(w, "Archivo no disponible", http.StatusNotFound)
		return
	}
	setAttachmentHeader(w, sf.rel)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filepath.Base(sf.rel), st.ModTime(), fh)
}

func (m *webShareManager) handleDownloadAll(w http.ResponseWriter, r *http.Request) {
	if !m.validToken(r.PathValue("tok")) {
		http.Error(w, "Enlace no válido", http.StatusForbidden)
		return
	}
	files := m.expandedSelection()
	if len(files) == 0 {
		http.Error(w, "No hay archivos seleccionados", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	setAttachmentHeader(w, "pasalo-archivos.zip")
	w.Header().Set("Cache-Control", "no-store")

	zw := zip.NewWriter(w)
	defer zw.Close()
	for _, sf := range files {
		fh, err := os.Open(sf.abs)
		if err != nil {
			continue
		}
		st, err := fh.Stat()
		if err != nil || st.IsDir() {
			_ = fh.Close()
			continue
		}
		hdr, err := zip.FileInfoHeader(st)
		if err != nil {
			_ = fh.Close()
			continue
		}
		hdr.Name = strings.TrimLeft(sf.rel, "/")
		hdr.Method = zip.Store // streaming rápido sin comprimir en CPU
		entry, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = fh.Close()
			return
		}
		if _, err := io.Copy(entry, fh); err != nil {
			_ = fh.Close()
			return
		}
		_ = fh.Close()
	}
}

func (m *webShareManager) handleUpload(w http.ResponseWriter, r *http.Request) {
	if !m.validToken(r.PathValue("tok")) {
		writeJSON(w, 403, errResp{"enlace no válido"})
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, 400, errResp{"subida inválida"})
		return
	}
	m.app.mu.Lock()
	dest := m.app.cfg.DestDir
	m.app.mu.Unlock()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		writeJSON(w, 500, errResp{"No pude abrir la carpeta de destino"})
		return
	}
	if free, err := freeDiskSpace(dest); err == nil && free < diskReserveMargin {
		writeJSON(w, 507, errResp{"No hay suficiente espacio libre en el disco destino."})
		return
	}

	t := &Transfer{
		ID:      randomID(6),
		Dir:     "recv",
		Peer:    "Celular / Navegador",
		Status:  "active",
		Dest:    dest,
		Started: time.Now(),
	}
	if r.ContentLength > 0 {
		t.Total = r.ContentLength
	}
	m.app.addTransfer(t)

	var mtimeMs int64
	var saved []string
	var totalWritten int64

	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			m.app.setStatus(t, "error", "La subida se interrumpió")
			writeJSON(w, 400, errResp{"La subida se interrumpió"})
			return
		}
		if part.FormName() == "mtime" {
			b, _ := io.ReadAll(io.LimitReader(part, 32))
			_ = part.Close()
			if v, perr := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); perr == nil && v > 0 {
				mtimeMs = v
			}
			continue
		}
		rawName := part.FileName()
		if rawName == "" {
			_ = part.Close()
			continue
		}
		fname := sanitizeSegment(filepath.Base(strings.ReplaceAll(rawName, "\\", "/")))
		if fname == "" {
			fname = "archivo-" + randomID(3)
		}
		m.app.mu.Lock()
		t.Current = fname
		t.Files++
		m.app.mu.Unlock()
		m.app.touch()

		tmpPath := filepath.Join(dest, fmt.Sprintf(".pasalo-qr-%s.part", randomID(6)))
		fh, ferr := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
		if ferr != nil {
			_ = part.Close()
			m.app.setStatus(t, "error", "No pude crear el archivo en destino")
			writeJSON(w, 500, errResp{"No pude crear el archivo en destino"})
			return
		}
		n, cerr := copyWithProgress(fh, part, t, m.app)
		_ = fh.Close()
		_ = part.Close()
		if cerr != nil {
			_ = os.Remove(tmpPath)
			m.app.setStatus(t, "error", "No pude guardar el archivo: "+cerr.Error())
			writeJSON(w, 500, errResp{"No pude guardar el archivo"})
			return
		}
		finalPath, rerr := moveUnique(tmpPath, filepath.Join(dest, fname))
		if rerr != nil {
			_ = os.Remove(tmpPath)
			m.app.setStatus(t, "error", "No pude finalizar el archivo")
			writeJSON(w, 500, errResp{"No pude finalizar el archivo"})
			return
		}
		if mtimeMs > 0 {
			tm := time.UnixMilli(mtimeMs)
			_ = os.Chtimes(finalPath, tm, tm)
		}
		totalWritten += n
		saved = append(saved, finalPath)
		t.filesDone.Add(1)
	}

	if len(saved) == 0 {
		m.app.setStatus(t, "error", "No se recibió ningún archivo")
		writeJSON(w, 400, errResp{"No se recibió ningún archivo"})
		return
	}
	m.app.mu.Lock()
	t.Total = totalWritten
	t.done.Store(totalWritten)
	if len(saved) == 1 {
		t.Reveal = saved[0]
	} else {
		t.Reveal = dest
	}
	m.app.mu.Unlock()
	m.app.setStatus(t, "done", "")
	writeJSON(w, 200, map[string]any{"ok": true, "saved": len(saved)})
}

func copyWithProgress(dst io.Writer, src io.Reader, t *Transfer, a *App) (int64, error) {
	buf := make([]byte, 256<<10)
	var written int64
	lastTouch := time.Now()
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			wn, werr := dst.Write(buf[:n])
			written += int64(wn)
			t.done.Add(int64(wn))
			if time.Since(lastTouch) >= 120*time.Millisecond {
				lastTouch = time.Now()
				a.touch()
			}
			if werr != nil {
				return written, werr
			}
			if wn != n {
				return written, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return written, nil
			}
			return written, rerr
		}
	}
}

func (m *webShareManager) handleText(w http.ResponseWriter, r *http.Request) {
	if !m.validToken(r.PathValue("tok")) {
		writeJSON(w, 403, errResp{"enlace no válido"})
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxNoteBytes+1024)).Decode(&in); err != nil {
		writeJSON(w, 400, errResp{"texto inválido"})
		return
	}
	if _, err := m.app.addNote("Celular / Navegador", in.Text, "recv"); err != nil {
		writeJSON(w, 400, errResp{err.Error()})
		return
	}
	m.app.window().Attention()
	writeJSON(w, 200, map[string]bool{"ok": true})
}
