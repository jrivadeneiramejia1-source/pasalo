package main

import (
	"archive/zip"
	"bytes"
	"crypto/subtle"
	"embed"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"
)

// Versión para teléfono: no se instala nada en el teléfono. El computador muestra
// un código QR; el teléfono lo escanea, abre una página de Pásalo (por la misma
// red Wi-Fi) y desde ahí envía archivos al computador o baja los que este le ofrece.
// La página viaja por el mismo puerto HTTPS que usan los computadores, con la
// clave del código QR en la dirección: sin ella, el servidor responde "no existe".

//go:embed phoneweb
var phoneFS embed.FS

// phoneShare es el estado de la versión para teléfono (se guarda en App).
type phoneShare struct {
	token string // clave de esta sesión; va dentro del código QR
	share bool   // el computador ofrece lo que tiene seleccionado para bajar desde el teléfono
}

// PhoneView es lo que la interfaz necesita para mostrar el código QR.
type PhoneView struct {
	URLs []string `json:"urls"`
	// HTTPURLs es lo mismo pero sin cifrar: el teléfono abre sin aviso de seguridad. Otros equipos de la
	// misma Wi-Fi podrían espiarlo, por eso es una opción y no lo normal.
	HTTPURLs []string `json:"httpUrls"`
	Share    bool     `json:"share"`
	Peers    []string `json:"peers"` // teléfonos que están abiertos ahora en la sala
}

// phoneViewLocked arma las direcciones que van en el código QR (con a.mu tomado).
func (a *App) phoneViewLocked(ips []string) PhoneView {
	v := PhoneView{URLs: []string{}, HTTPURLs: []string{}, Share: a.phone.share, Peers: a.room.names()}
	if a.peerPort == 0 || a.phone.token == "" {
		return v
	}
	for _, ip := range ips {
		v.URLs = append(v.URLs, "https://"+net.JoinHostPort(ip, strconv.Itoa(a.peerPort))+"/m/"+a.phone.token+"/")
		if a.httpPort != 0 {
			v.HTTPURLs = append(v.HTTPURLs, "http://"+net.JoinHostPort(ip, strconv.Itoa(a.httpPort))+"/m/"+a.phone.token+"/")
		}
	}
	return v
}

// startPhoneHTTP abre, además del puerto cifrado, uno sin cifrar que solo sirve la página del teléfono
// (nada de lo que usan los computadores). Existe porque algunos teléfonos no dejan abrir páginas
// con certificado propio; es opcional y el código QR normal sigue siendo el cifrado.
func (a *App) startPhoneHTTP(base int) {
	var ln net.Listener
	var err error
	if base == 0 {
		ln, err = net.Listen("tcp", ":0")
	} else {
		for i := 0; i < 10; i++ {
			if ln, err = net.Listen("tcp", ":"+strconv.Itoa(base+10+i)); err == nil {
				break
			}
		}
	}
	if err != nil {
		log.Printf("no pude abrir el puerto sin cifrar para el teléfono: %v", err)
		return
	}
	a.httpPort = ln.Addr().(*net.TCPAddr).Port
	mux := http.NewServeMux()
	a.phoneRoutes(mux)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	go func() { _ = srv.Serve(ln) }()
}

// rotatePhoneToken cambia la clave del código QR (los iconos o marcadores guardados en teléfonos dejan de servir).
func (a *App) rotatePhoneToken() {
	a.mu.Lock()
	a.cfg.PhoneToken = randomID(8)
	a.phone.token = a.cfg.PhoneToken
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.touch()
}

func (a *App) setPhoneShare(on bool) {
	a.mu.Lock()
	changed := a.phone.share != on
	a.phone.share = on
	a.mu.Unlock()
	if changed {
		a.touch()
	}
}

// phoneRoutes agrega las rutas del teléfono al servidor de los computadores.
func (a *App) phoneRoutes(mux *http.ServeMux) {
	page, _ := phoneFS.ReadFile("phoneweb/phone.html")
	g := a.phoneGuard
	mux.HandleFunc("GET /m/{token}", g(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/m/"+r.PathValue("token")+"/", http.StatusFound)
	}))
	mux.HandleFunc("GET /m/{token}/{$}", g(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(page)
	}))
	mux.HandleFunc("GET /m/{token}/api/info", g(a.phoneInfo))
	mux.HandleFunc("POST /m/{token}/api/offer", g(a.handleOffer))
	mux.HandleFunc("PUT /m/{token}/api/upload/{sid}/{idx}", g(a.handleUpload))
	mux.HandleFunc("GET /m/{token}/api/status/{sid}/{idx}", g(a.handleStatus))
	mux.HandleFunc("POST /m/{token}/api/finish/{sid}", g(a.handleFinish))
	mux.HandleFunc("POST /m/{token}/api/cancel/{sid}", g(a.handleCancel))
	mux.HandleFunc("GET /m/{token}/get/{id}", g(a.phoneDownload))
	mux.HandleFunc("GET /m/{token}/static/{name}", g(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		b, err := phoneFS.ReadFile("phoneweb/" + name)
		if err != nil || strings.ContainsAny(name, "/\\") {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".js") {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		} else if strings.HasSuffix(name, ".svg") {
			w.Header().Set("Content-Type", "image/svg+xml")
		} else if strings.HasSuffix(name, ".webmanifest") {
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(b)
	}))
	a.roomRoutes(mux, g)
}

func (a *App) phoneGuard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		want := a.phone.token
		a.mu.Unlock()
		if want == "" || subtle.ConstantTimeCompare([]byte(r.PathValue("token")), []byte(want)) != 1 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	}
}

type phoneItem struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	IsDir bool   `json:"isDir"`
	Count int    `json:"count"`
	Ready bool   `json:"ready"`
}

func (a *App) phoneInfo(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	out := struct {
		Name      string      `json:"name"`
		Version   string      `json:"version"`
		Receiving bool        `json:"receiving"`
		Ask       bool        `json:"ask"`
		Share     bool        `json:"share"`
		Items     []phoneItem `json:"items"`
	}{Name: a.cfg.DeviceName, Version: version, Receiving: a.receiving, Ask: a.cfg.AskConfirm, Share: a.phone.share, Items: []phoneItem{}}
	if a.phone.share {
		for _, it := range a.selection {
			out.Items = append(out.Items, phoneItem{ID: it.ID, Name: it.Name, Size: it.Size, IsDir: it.IsDir, Count: it.Count, Ready: it.Ready})
		}
	}
	a.mu.Unlock()
	writeJSON(w, 200, out)
}

// countingWriter suma lo que sale hacia el teléfono al progreso del envío.
type countingWriter struct {
	http.ResponseWriter
	t   *Transfer
	a   *App
	err error
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	if n > 0 {
		c.t.done.Add(int64(n))
		c.a.touch()
	}
	if err != nil {
		c.err = err
	}
	return n, err
}

// phoneDownload entrega al teléfono un archivo (o una carpeta en un .zip) de lo
// que el computador tiene seleccionado, solo mientras el usuario lo está ofreciendo.
func (a *App) phoneDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a.mu.Lock()
	var it *FileItem
	if a.phone.share {
		for _, x := range a.selection {
			if x.ID == id {
				cp := *x
				it = &cp
			}
		}
	}
	a.mu.Unlock()
	if it == nil {
		http.NotFound(w, r)
		return
	}
	st, err := os.Stat(it.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	t := &Transfer{ID: randomID(6), Dir: "send", Peer: "Teléfono", Status: "active", Started: time.Now(), Files: 1, Current: it.Name}
	cw := &countingWriter{ResponseWriter: w, t: t, a: a}
	finish := func() {
		switch {
		case cw.err != nil || r.Context().Err() != nil:
			a.setStatus(t, "canceled", "El teléfono dejó de descargar")
		default:
			a.setStatus(t, "done", "")
		}
	}

	if !st.IsDir() {
		f, err := os.Open(it.Path)
		if err != nil {
			http.Error(w, "no se pudo abrir", http.StatusNotFound)
			return
		}
		defer f.Close()
		t.Total = st.Size()
		a.addTransfer(t)
		defer finish()
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": it.Name}))
		http.ServeContent(cw, r, it.Name, st.ModTime(), f)
		return
	}

	files, _, err := expandSelection([]*FileItem{it})
	if err != nil || len(files) == 0 {
		http.Error(w, "la carpeta está vacía", http.StatusNotFound)
		return
	}
	for _, f := range files {
		t.Total += f.size
	}
	t.Files = len(files)
	a.addTransfer(t)
	defer finish()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": it.Name + ".zip"}))
	zw := zip.NewWriter(cw)
	for _, f := range files {
		if r.Context().Err() != nil {
			return
		}
		fh := &zip.FileHeader{Name: f.rel, Method: zip.Store, Modified: time.Unix(f.mtime, 0)}
		ew, err := zw.CreateHeader(fh)
		if err != nil {
			return
		}
		src, err := os.Open(f.abs)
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
}

// ---------------------------------------------------------------- código QR

// qrSVG dibuja un código QR como imagen SVG (un solo trazo, nítido a cualquier tamaño).
func qrSVG(text string) ([]byte, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	const quiet = 4
	n := code.Size
	var b bytes.Buffer
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, n+2*quiet, n+2*quiet)
	fmt.Fprintf(&b, `<rect width="100%%" height="100%%" fill="#fff"/><path fill="#000" d="`)
	for y := 0; y < n; y++ {
		for x := 0; x < n; {
			if !code.Black(x, y) {
				x++
				continue
			}
			start := x
			for x < n && code.Black(x, y) {
				x++
			}
			fmt.Fprintf(&b, "M%d %dh%dv1h-%dz", start+quiet, y+quiet, x-start, x-start)
		}
	}
	b.WriteString(`"/></svg>`)
	return b.Bytes(), nil
}

func (u *UIServer) qr(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("u")
	if !(strings.HasPrefix(text, "https://") || strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "WIFI:")) || len(text) > 300 {
		fail(w, 400, "dirección inválida")
		return
	}
	svg, err := qrSVG(text)
	if err != nil {
		fail(w, 500, "no pude dibujar el código")
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	_, _ = w.Write(svg)
}

func (u *UIServer) phoneRotate(w http.ResponseWriter, r *http.Request) {
	u.app.rotatePhoneToken()
	ok(w)
}

func (u *UIServer) phoneShare(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On bool `json:"on"`
	}
	if !decode(w, r, &in) {
		return
	}
	u.app.setPhoneShare(in.On)
	ok(w)
}
