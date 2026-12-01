package main

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

type UIServer struct {
	app   *App
	token string
	port  int
	quit  chan struct{}
}

func init() {
	// En Windows Go lee los tipos MIME del registro; si están mal, la interfaz no carga.
	_ = mime.AddExtensionType(".js", "text/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".mjs", "text/javascript; charset=utf-8")
	_ = mime.AddExtensionType(".css", "text/css; charset=utf-8")
	_ = mime.AddExtensionType(".svg", "image/svg+xml")
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".html", "text/html; charset=utf-8")
}

func newUIServer(a *App, token string) *UIServer {
	return &UIServer{app: a, token: token, quit: make(chan struct{})}
}

func (u *UIServer) serve(ln net.Listener) {
	u.port = ln.Addr().(*net.TCPAddr).Port
	mux := http.NewServeMux()

	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	index, _ := fs.ReadFile(sub, "index.html")
	page := strings.NewReplacer("__TOKEN__", u.token, "__VERSION__", version).Replace(string(index))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, page)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	})

	api := func(path string, h http.HandlerFunc) {
		mux.HandleFunc(path, u.guard(h))
	}
	// ping y open no piden token: los usan el clic derecho y el botón Compartir de
	// Windows (otro programa) para entregarle archivos a esta ventana. Siguen
	// limitados a 127.0.0.1 y sin Origin de navegador.
	local := func(path string, h http.HandlerFunc) {
		mux.HandleFunc(path, u.guardLocal(h))
	}
	local("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"app": "pasalo", "pid": os.Getpid(), "version": version})
	})
	local("POST /api/open", u.openFromOutside)
	local("POST /api/replace", func(w http.ResponseWriter, r *http.Request) {
		ok(w)
		u.requestQuit()
	})
	api("GET /api/state", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, u.app.snapshot()) })
	api("GET /api/events", u.events)
	api("POST /api/files/pick", u.pickFiles)
	api("POST /api/files/add", u.addFiles)
	api("POST /api/files/paste", u.pasteFiles)
	api("POST /api/files/drop", u.dropFiles)
	api("POST /api/files/remove", u.removeFile)
	api("POST /api/files/clear", func(w http.ResponseWriter, r *http.Request) { u.app.clearSelection(); ok(w) })
	api("POST /api/receive", u.receive)
	api("POST /api/dest", u.setDest)
	api("POST /api/dest/pick", u.pickDest)
	api("POST /api/scan", u.scan)
	api("POST /api/scan/now", func(w http.ResponseWriter, r *http.Request) { u.app.scanNow(); ok(w) })
	api("POST /api/manual", u.manual)
	api("POST /api/send", u.send)
	api("POST /api/incoming/respond", u.respond)
	api("POST /api/transfer/pause", u.pauseTransfer)
	api("POST /api/transfer/resume", u.resumeTransfer)
	api("POST /api/transfer/cancel", u.cancelTransfer)
	api("POST /api/transfer/remove", u.removeTransfer)
	api("POST /api/transfer/clear", func(w http.ResponseWriter, r *http.Request) { u.app.clearFinishedTransfers(); ok(w) })
	api("POST /api/reveal", u.reveal)
	api("POST /api/open-data", func(w http.ResponseWriter, r *http.Request) { openFolder(u.app.dataDir); ok(w) })
	api("POST /api/settings", u.settings)
	api("POST /api/trusted/remove", u.removeTrusted)
	api("POST /api/integration", u.integration)
	api("POST /api/remote", u.remoteAction)
	api("POST /api/code/connect", u.codeConnect)
	api("POST /api/code/rotate", u.codeRotate)
	api("POST /api/webshare", u.webShareAction)
	api("POST /api/text/send", u.sendText)
	api("POST /api/text/share", u.shareText)
	api("POST /api/text/remove", u.removeText)
	api("POST /api/text/clear", func(w http.ResponseWriter, r *http.Request) { u.app.clearNotes(); ok(w) })
	api("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		ok(w)
		u.requestQuit()
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("servidor de interfaz: %v", err)
		}
	}()
}

func (u *UIServer) requestQuit() {
	select {
	case <-u.quit:
	default:
		close(u.quit)
	}
}

func ok(w http.ResponseWriter) { writeJSON(w, 200, map[string]bool{"ok": true}) }

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, errResp{Error: msg})
}

func (u *UIServer) guardLocal(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !u.hostOK(r) {
			fail(w, 403, "host no permitido")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	}
}

func (u *UIServer) hostOK(r *http.Request) bool {
	host := r.Host
	if host != fmt.Sprintf("127.0.0.1:%d", u.port) && host != fmt.Sprintf("localhost:%d", u.port) {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		return false // los navegadores siempre mandan Origin en POST entre sitios
	}
	return true
}

// guard protege la API local: solo con el token y desde 127.0.0.1/localhost
// (evita que una página web cualquiera la use).
func (u *UIServer) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if host != fmt.Sprintf("127.0.0.1:%d", u.port) && host != fmt.Sprintf("localhost:%d", u.port) {
			fail(w, 403, "host no permitido")
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+host {
			fail(w, 403, "origen no permitido")
			return
		}
		tok := r.Header.Get("X-Pasalo-Token")
		if tok == "" {
			tok = r.URL.Query().Get("t")
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(u.token)) != 1 {
			fail(w, 401, "sin permiso")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		fail(w, 400, "petición inválida")
		return false
	}
	return true
}

func (u *UIServer) events(w http.ResponseWriter, r *http.Request) {
	fl, okf := w.(http.Flusher)
	if !okf {
		fail(w, 500, "sin streaming")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	ch, unsub := u.app.subscribe()
	defer unsub()
	send := func() bool {
		b, _ := json.Marshal(u.app.snapshot())
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	if !send() {
		return
	}
	hb := time.NewTicker(10 * time.Second)
	defer hb.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			if !send() {
				return
			}
			select { // junta cambios seguidos (progreso)
			case <-time.After(90 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		case <-hb.C:
			if !send() {
				return
			}
		}
	}
}

func (u *UIServer) pickFiles(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind string `json:"kind"`
	}
	if !decode(w, r, &in) {
		return
	}
	var paths []string
	var err error
	if in.Kind == "folder" {
		var p string
		p, err = pickFolder("Elige la carpeta que quieres enviar", "", u.app.window().Handle())
		if p != "" {
			paths = []string{p}
		}
	} else {
		paths, err = pickFiles("Elige los archivos que quieres enviar", u.app.window().Handle())
	}
	if err != nil {
		if errors.Is(err, errDialogCanceled) {
			writeJSON(w, 200, map[string]any{"ok": true, "added": 0, "canceled": true})
			return
		}
		fail(w, 500, "No pude abrir el selector de archivos: "+err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "added": u.app.addPaths(paths)})
}

func (u *UIServer) addFiles(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths []string `json:"paths"`
	}
	if !decode(w, r, &in) {
		return
	}
	n := u.app.addPaths(in.Paths)
	if n == 0 && len(in.Paths) > 0 {
		fail(w, 400, "No encontré esos archivos")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "added": n})
}

const (
	dropMaxRequest = 128 << 20 // 128 MiB por lote arrastrado
	dropMaxFile    = 100 << 20 // 100 MiB por archivo individual arrastrado
)

func dropStagingRoot() string {
	return filepath.Join(os.TempDir(), "pasalo-drop")
}

func pruneDropStaging() {
	root := dropStagingRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

func copyPasteHint() (fileMgr, copyKey, pasteKey string) {
	if runtime.GOOS == "darwin" {
		return "Finder", "⌘C", "⌘V"
	}
	return "el Explorador", "Ctrl+C", "Ctrl+V"
}

func (u *UIServer) pasteFiles(w http.ResponseWriter, r *http.Request) {
	paths, err := clipboardFilePaths()
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if len(paths) == 0 {
		fm, ck, pk := copyPasteHint()
		fail(w, 400, fmt.Sprintf("No hay archivos copiados en el portapapeles. Copia archivos o carpetas en %s (%s) y pega aquí (%s).", fm, ck, pk))
		return
	}
	n := u.app.addPaths(paths)
	if n == 0 {
		fail(w, 400, "Esos archivos ya estaban en la lista o ya no existen")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "added": n})
}

func (u *UIServer) dropFiles(w http.ResponseWriter, r *http.Request) {
	_, ck, pk := copyPasteHint()
	r.Body = http.MaxBytesReader(w, r.Body, dropMaxRequest)
	mr, err := r.MultipartReader()
	if err != nil {
		fail(w, 400, "No pude leer los archivos arrastrados")
		return
	}
	dir := filepath.Join(dropStagingRoot(), randomID(6))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(w, 500, "No pude preparar la carpeta temporal")
		return
	}
	var paths []string
	var total int64
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = os.RemoveAll(dir)
			fail(w, 400, fmt.Sprintf("El lote arrastrado supera el límite (100 MB). Para archivos grandes o carpetas usa %s y %s o los botones Archivos / Carpeta.", ck, pk))
			return
		}
		fname := sanitizeSegment(filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/")))
		if fname == "" {
			_ = part.Close()
			continue
		}
		dst := filepath.Join(dir, fname)
		if _, stErr := os.Stat(dst); stErr == nil {
			ext := filepath.Ext(fname)
			base := strings.TrimSuffix(fname, ext)
			dst = filepath.Join(dir, fmt.Sprintf("%s-%s%s", base, randomID(3), ext))
		}
		fh, ferr := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if ferr != nil {
			_ = part.Close()
			continue
		}
		n, cerr := io.Copy(fh, io.LimitReader(part, dropMaxFile+1))
		_ = fh.Close()
		_ = part.Close()
		if cerr != nil || n > dropMaxFile {
			_ = os.Remove(dst)
			if n > dropMaxFile {
				_ = os.RemoveAll(dir)
				fail(w, 413, fmt.Sprintf("«%s» supera 100 MB: cópialo con %s y pégalo aquí con %s (funciona hasta +2 TB sin copiar nada).", fname, ck, pk))
				return
			}
			continue
		}
		total += n
		if total > dropMaxRequest {
			_ = os.RemoveAll(dir)
			fail(w, 413, fmt.Sprintf("El lote arrastrado supera 128 MB: usa %s / %s o el botón Carpeta para envíos grandes.", ck, pk))
			return
		}
		paths = append(paths, dst)
	}
	if len(paths) == 0 {
		_ = os.RemoveAll(dir)
		fail(w, 400, fmt.Sprintf("No se recibieron archivos válidos. Si arrastraste una carpeta, usa %s / %s o el botón Carpeta.", ck, pk))
		return
	}
	added := u.app.addPaths(paths)
	writeJSON(w, 200, map[string]any{"ok": true, "added": added})
}

func (u *UIServer) removeFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.removeItem(in.ID)
	ok(w)
}

func (u *UIServer) receive(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On bool `json:"on"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.setReceiving(in.On)
	ok(w)
}

func (u *UIServer) setDest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := u.app.setDest(in.Path); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ok(w)
}

func (u *UIServer) pickDest(w http.ResponseWriter, r *http.Request) {
	u.app.mu.Lock()
	start := u.app.cfg.DestDir
	u.app.mu.Unlock()
	p, err := pickFolder("¿En qué carpeta quieres guardar lo que recibas?", start, u.app.window().Handle())
	if err != nil {
		if errors.Is(err, errDialogCanceled) {
			ok(w)
			return
		}
		fail(w, 500, "No pude abrir el selector de carpetas: "+err.Error())
		return
	}
	if err := u.app.setDest(p); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ok(w)
}

func (u *UIServer) scan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On bool `json:"on"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.setScanning(in.On)
	ok(w)
}

func (u *UIServer) manual(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Addr string `json:"addr"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := u.app.addManual(in.Addr); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ok(w)
}

func (u *UIServer) send(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DeviceID string `json:"deviceId"`
	}
	if !decode(w, r, &in) {
		return
	}
	t, err := u.app.startSend(in.DeviceID)
	if err != nil {
		fail(w, 400, capitalize(err.Error()))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": t.ID})
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 32
	}
	return string(r)
}

func (u *UIServer) respond(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID     string `json:"id"`
		Accept bool   `json:"accept"`
		Trust  bool   `json:"trust"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.mu.Lock()
	var target *Incoming
	for _, x := range u.app.incoming {
		if x.ID == in.ID {
			target = x
		}
	}
	u.app.mu.Unlock()
	if target == nil {
		fail(w, 404, "Esa solicitud ya no existe")
		return
	}
	if in.Accept && in.Trust && target.FP != "" {
		u.app.addTrustedPeer(target.FP, target.From)
	}
	select {
	case target.decision <- in.Accept:
	default:
	}
	ok(w)
}

func (u *UIServer) pauseTransfer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := u.app.pauseTransfer(in.ID); err != nil {
		fail(w, 400, capitalize(err.Error()))
		return
	}
	ok(w)
}

func (u *UIServer) resumeTransfer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := u.app.resumeTransfer(in.ID); err != nil {
		fail(w, 400, capitalize(err.Error()))
		return
	}
	ok(w)
}

func (u *UIServer) cancelTransfer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.cancelTransfer(in.ID)
	ok(w)
}

func (u *UIServer) removeTransfer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.removeTransfer(in.ID)
	ok(w)
}

func (u *UIServer) reveal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	t := u.app.findTransfer(in.ID)
	if t == nil {
		fail(w, 404, "No encuentro esa transferencia")
		return
	}
	u.app.mu.Lock()
	path, dest := t.Reveal, t.Dest
	u.app.mu.Unlock()
	if path == "" {
		path = dest
	}
	if path == "" {
		fail(w, 400, "No hay nada que abrir")
		return
	}
	revealInFileManager(path)
	ok(w)
}

func (u *UIServer) settings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name         *string `json:"name"`
		AskConfirm   *bool   `json:"askConfirm"`
		MaxSpeedMBps *int    `json:"maxSpeedMBps"`
		MuteSound    *bool   `json:"muteSound"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name != nil {
		u.app.setDeviceName(*in.Name)
	}
	if in.AskConfirm != nil {
		u.app.setAskConfirm(*in.AskConfirm)
	}
	if in.MaxSpeedMBps != nil {
		u.app.setMaxSpeed(*in.MaxSpeedMBps)
	}
	if in.MuteSound != nil {
		u.app.setMuteSound(*in.MuteSound)
	}
	ok(w)
}

func (u *UIServer) integration(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if !decode(w, r, &in) {
		return
	}
	var err error
	switch in.Action {
	case "install":
		err = u.app.installIntegration()
	case "uninstall":
		err = u.app.uninstallIntegration()
	case "share-install":
		err = u.app.installShare()
	case "share-uninstall":
		err = u.app.uninstallShare()
	case "share-refresh":
		go u.app.refreshShare()
	case "devsettings":
		openDevSettings()
	default:
		fail(w, 400, "acción desconocida")
		return
	}
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	ok(w)
}

func (u *UIServer) remoteAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if !decode(w, r, &in) {
		return
	}
	var err error
	switch in.Action {
	case "enable":
		err = u.app.enableRemote()
	case "disable":
		err = u.app.disableRemote()
	case "logout":
		err = u.app.logoutRemote()
	case "open-auth":
		rv := u.app.remote.snapshot()
		if rv.AuthURL == "" {
			fail(w, 400, "Todavía no hay enlace de inicio de sesión; espera un momento.")
			return
		}
		openBrowserURL(rv.AuthURL)
	default:
		fail(w, 400, "acción desconocida")
		return
	}
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	ok(w)
}

func (u *UIServer) openFromOutside(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paths []string `json:"paths"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Paths) > 5000 {
		in.Paths = in.Paths[:5000]
	}
	u.app.openFromOutside(in.Paths)
	ok(w)
}

func (u *UIServer) codeConnect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	dev, err := u.app.connectByCode(in.Code)
	if err != nil {
		fail(w, 400, capitalize(err.Error()))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "deviceId": dev.ID, "name": dev.Name})
}

func (u *UIServer) codeRotate(w http.ResponseWriter, r *http.Request) {
	code := u.app.p2p.startReceive(true)
	writeJSON(w, 200, map[string]any{"ok": true, "code": code})
}

func (u *UIServer) removeTrusted(w http.ResponseWriter, r *http.Request) {
	var in struct {
		FP string `json:"fp"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.removeTrustedPeer(in.FP)
	ok(w)
}

func (u *UIServer) webShareAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
		IP     string `json:"ip"`
	}
	if !decode(w, r, &in) {
		return
	}
	switch in.Action {
	case "start":
		if err := u.app.webShare.start(); err != nil {
			fail(w, 500, err.Error())
			return
		}
	case "stop":
		u.app.webShare.stop()
	case "rotate":
		if err := u.app.webShare.rotate(); err != nil {
			fail(w, 500, err.Error())
			return
		}
	case "select":
		u.app.webShare.selectIP(in.IP)
	case "open-self":
		snap := u.app.snapshot()
		if snap.WebShare.URL != "" {
			openBrowserURL(snap.WebShare.URL)
		}
	case "open-wifi":
		openNetworkSettings()
	case "open-firewall":
		openFirewallSettings()
	default:
		fail(w, 400, "acción no válida")
		return
	}
	ok(w)
}

func (u *UIServer) sendText(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DeviceID string `json:"deviceId"`
		Text     string `json:"text"`
	}
	if !decode(w, r, &in) {
		return
	}
	if err := u.app.sendTextToDevice(in.DeviceID, in.Text); err != nil {
		fail(w, 400, capitalize(err.Error()))
		return
	}
	ok(w)
}

func (u *UIServer) shareText(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.mu.Lock()
	name := u.app.cfg.DeviceName
	u.app.mu.Unlock()
	if _, err := u.app.addNote(name, in.Text, "mobile"); err != nil {
		fail(w, 400, capitalize(err.Error()))
		return
	}
	ok(w)
}

func (u *UIServer) removeText(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.removeNote(in.ID)
	ok(w)
}

