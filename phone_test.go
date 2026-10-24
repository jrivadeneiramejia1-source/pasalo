package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func phoneClient() *http.Client { return newPeerClient(func(string) error { return nil }) }

func phoneBase(a *App) string {
	return fmt.Sprintf("https://127.0.0.1:%d/m/%s/", a.peerPort, a.phone.token)
}

func getBody(t *testing.T, c *http.Client, url string, hdr map[string]string) (int, http.Header, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}

func TestPhonePageNeedsTheRightToken(t *testing.T) {
	a := newTestApp(t, "PC-JEILER")
	c := phoneClient()
	base := phoneBase(a)
	code, _, body := getBody(t, c, base, nil)
	if code != 200 || !strings.Contains(string(body), "static/phone.js") || !strings.Contains(string(body), "Pásalo") {
		t.Fatalf("la página no cargó: %d", code)
	}
	for name, want := range map[string]string{"phone.js": "api/info", "p2p.js": "RTCPeerConnection", "qr-gen.js": "qrcode", "qr-scan.js": "jsQR", "manifest.webmanifest": "Pásalo", "icon.svg": "<svg"} {
		code, hdr, body := getBody(t, c, base+"static/"+name, nil)
		if code != 200 || !strings.Contains(string(body), want) {
			t.Fatalf("static/%s = %d", name, code)
		}
		if name == "phone.js" && !strings.HasPrefix(hdr.Get("Content-Type"), "text/javascript") {
			t.Fatalf("tipo de phone.js = %q", hdr.Get("Content-Type"))
		}
	}
	if code, _, _ := getBody(t, c, base+"static/..%2Fphone.go", nil); code != 404 {
		t.Fatalf("static fuera de la carpeta = %d", code)
	}
	if code, _, _ := getBody(t, c, base+"static/noexiste.js", nil); code != 404 {
		t.Fatalf("static inexistente = %d", code)
	}
	for _, bad := range []string{
		fmt.Sprintf("https://127.0.0.1:%d/m/%s/", a.peerPort, "0000000000000000"),
		fmt.Sprintf("https://127.0.0.1:%d/m/%s/api/info", a.peerPort, "x"),
		fmt.Sprintf("https://127.0.0.1:%d/m//api/info", a.peerPort),
	} {
		if code, _, _ := getBody(t, c, bad, nil); code != 404 {
			t.Fatalf("%s = %d, esperaba 404", bad, code)
		}
	}
	// sin la barra final redirige a la página
	cl := phoneClient()
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if code, hdr, _ := getBody(t, cl, strings.TrimSuffix(base, "/"), nil); code != 302 || !strings.HasSuffix(hdr.Get("Location"), "/m/"+a.phone.token+"/") {
		t.Fatalf("redirección = %d %s", code, hdr.Get("Location"))
	}
	code, _, body = getBody(t, c, base+"api/info", nil)
	var info struct {
		Name      string        `json:"name"`
		Receiving bool          `json:"receiving"`
		Share     bool          `json:"share"`
		Items     []interface{} `json:"items"`
	}
	if err := json.Unmarshal(body, &info); err != nil || code != 200 || info.Name != "PC-JEILER" || info.Receiving || info.Share || info.Items == nil {
		t.Fatalf("info inesperada: %d %s", code, body)
	}
}

func TestPhoneUploadsToComputer(t *testing.T) {
	a := newTestApp(t, "PC")
	c := phoneClient()
	base := phoneBase(a)
	offer := func(names ...string) (int, []byte) {
		var files []string
		for _, n := range names {
			files = append(files, fmt.Sprintf(`{"name":%q,"size":2000000,"mtime":1700000000}`, n))
		}
		resp, err := c.Post(base+"api/offer", "application/json", strings.NewReader(`{"from":{"name":"iPhone"},"files":[`+strings.Join(files, ",")+`]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	// sin modo Recibir
	if code, _ := offer("foto.jpg"); code != 409 {
		t.Fatalf("sin Recibir = %d, esperaba 409", code)
	}
	a.setReceiving(true)

	// con confirmación: el teléfono espera a que la persona acepte
	a.cfg.AskConfirm = true
	type res struct {
		code int
		b    []byte
	}
	ch := make(chan res, 1)
	go func() { code, b := offer("foto.jpg"); ch <- res{code, b} }()
	waitFor(t, "solicitud del teléfono", func() bool { a.mu.Lock(); defer a.mu.Unlock(); return len(a.incoming) == 1 })
	a.mu.Lock()
	in := a.incoming[0]
	a.mu.Unlock()
	if in.From != "iPhone" || in.Count != 1 {
		t.Fatalf("solicitud mal descrita: %+v", in)
	}
	in.decision <- true
	r := <-ch
	if r.code != 200 {
		t.Fatalf("oferta aceptada = %d %s", r.code, r.b)
	}
	var or offerResp
	_ = json.Unmarshal(r.b, &or)

	data := bytes.Repeat([]byte("0123456789"), 200000)
	// sube los primeros 700 KB, se "corta", y continúa desde donde quedó
	req, _ := http.NewRequest("PUT", base+"api/upload/"+or.Session+"/0", bytes.NewReader(data[:700000]))
	req.ContentLength = int64(len(data)) // promete más de lo que manda: la conexión se corta
	if resp, err := c.Do(req); err == nil {
		resp.Body.Close()
	}
	code, _, body := getBody(t, c, base+"api/status/"+or.Session+"/0", nil)
	var st statusResp
	_ = json.Unmarshal(body, &st)
	if code != 200 || st.State != "partial" || st.Bytes <= 0 || st.Bytes > 700000 {
		t.Fatalf("estado parcial inesperado: %d %s", code, body)
	}
	req, _ = http.NewRequest("PUT", base+"api/upload/"+or.Session+"/0", bytes.NewReader(data[st.Bytes:]))
	req.Header.Set(offsetHeader, fmt.Sprint(st.Bytes))
	resp, err := c.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("continuar: %v %v", err, resp)
	}
	resp.Body.Close()
	resp, err = c.Post(base+"api/finish/"+or.Session, "application/json", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("terminar: %v %v", err, resp)
	}
	resp.Body.Close()
	got, err := os.ReadFile(filepath.Join(a.cfg.DestDir, "foto.jpg"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("el archivo no llegó completo (%d bytes, %v)", len(got), err)
	}
	if fi, _ := os.Stat(filepath.Join(a.cfg.DestDir, "foto.jpg")); fi.ModTime().Unix() != 1700000000 {
		t.Fatalf("no se conservó la fecha")
	}
}

func TestPhoneDownloadsFromComputer(t *testing.T) {
	a := newTestApp(t, "PC")
	c := phoneClient()
	base := phoneBase(a)
	src := t.TempDir()
	write(t, filepath.Join(src, "informe ñ.pdf"), 300000, 4)
	write(t, filepath.Join(src, "Fotos", "a.jpg"), 1000, 1)
	write(t, filepath.Join(src, "Fotos", "sub", "b.jpg"), 2000, 2)
	a.addPaths([]string{filepath.Join(src, "informe ñ.pdf"), filepath.Join(src, "Fotos")})
	waitFor(t, "carpeta calculada", func() bool {
		for _, it := range a.snapshot().Selection {
			if !it.Ready {
				return false
			}
		}
		return true
	})
	ids := map[string]string{}
	for _, it := range a.snapshot().Selection {
		ids[it.Name] = it.ID
	}

	// sin ofrecerlo, no se baja nada
	if code, _, _ := getBody(t, c, base+"get/"+ids["informe ñ.pdf"], nil); code != 404 {
		t.Fatalf("sin ofrecer = %d, esperaba 404", code)
	}
	if _, _, b := getBody(t, c, base+"api/info", nil); strings.Contains(string(b), "informe") {
		t.Fatalf("la lista no debía verse sin ofrecerla: %s", b)
	}
	a.setPhoneShare(true)
	if _, _, b := getBody(t, c, base+"api/info", nil); !strings.Contains(string(b), "informe") {
		t.Fatalf("la lista debía verse: %s", b)
	}

	code, hdr, body := getBody(t, c, base+"get/"+ids["informe ñ.pdf"], nil)
	want, _ := os.ReadFile(filepath.Join(src, "informe ñ.pdf"))
	if code != 200 || !bytes.Equal(body, want) {
		t.Fatalf("descarga = %d (%d bytes)", code, len(body))
	}
	if cd := hdr.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, "informe") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	// continuar una descarga cortada
	code, _, part := getBody(t, c, base+"get/"+ids["informe ñ.pdf"], map[string]string{"Range": "bytes=1000-"})
	if code != 206 || !bytes.Equal(part, want[1000:]) {
		t.Fatalf("rango = %d (%d bytes)", code, len(part))
	}

	// una carpeta baja como .zip
	code, hdr, body = getBody(t, c, base+"get/"+ids["Fotos"], nil)
	if code != 200 || !strings.Contains(hdr.Get("Content-Disposition"), "Fotos.zip") {
		t.Fatalf("zip = %d %q", code, hdr.Get("Content-Disposition"))
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		names[f.Name] = len(b)
	}
	if names["Fotos/a.jpg"] != 1000 || names["Fotos/sub/b.jpg"] != 2000 || len(names) != 2 {
		t.Fatalf("contenido del zip: %v", names)
	}
	if code, _, _ := getBody(t, c, base+"get/noexiste", nil); code != 404 {
		t.Fatalf("archivo inexistente = %d", code)
	}

	waitFor(t, "descargas anotadas", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		n := 0
		for _, tr := range a.transfers {
			if tr.Dir == "send" && tr.Peer == "Teléfono" && tr.Status == "done" {
				n++
			}
		}
		return n == 3
	})

	// al dejar de ofrecerlo, vuelve a quedar cerrado
	a.setPhoneShare(false)
	if code, _, _ := getBody(t, c, base+"get/"+ids["informe ñ.pdf"], nil); code != 404 {
		t.Fatalf("después de dejar de ofrecer = %d", code)
	}
}

func TestQRSVGAndUIEndpoints(t *testing.T) {
	svg, err := qrSVG("https://192.168.1.25:47625/m/abcdef0123456789/")
	if err != nil || !bytes.HasPrefix(svg, []byte("<svg")) || !bytes.Contains(svg, []byte(`d="M`)) || !bytes.Contains(svg, []byte("viewBox")) {
		t.Fatalf("SVG inesperado: %v %.80s", err, svg)
	}

	a := newTestApp(t, "PC")
	u := newUIServer(a, "tok")
	ln, err := netListenLoopback()
	if err != nil {
		t.Skip("sin red local")
	}
	u.serve(ln)
	base := "http://127.0.0.1:" + itoa(u.port)
	get := func(path, token string) (int, string, []byte) {
		req, _ := http.NewRequest("GET", base+path, nil)
		if token != "" {
			req.Header.Set("X-Pasalo-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type"), b
	}
	if code, _, _ := get("/api/qr?u=https://x/", ""); code != 401 {
		t.Fatalf("QR sin token = %d", code)
	}
	if code, ct, b := get("/api/qr?u=https://192.168.1.2:47625/m/aa/", "tok"); code != 200 || ct != "image/svg+xml" || !bytes.HasPrefix(b, []byte("<svg")) {
		t.Fatalf("QR = %d %s", code, ct)
	}
	if code, _, _ := get("/api/qr?u=ftp://x/", "tok"); code != 400 {
		t.Fatalf("QR de una dirección que no es web ni Wi-Fi = %d", code)
	}
	req, _ := http.NewRequest("POST", base+"/api/phone/share", strings.NewReader(`{"on":true}`))
	req.Header.Set("X-Pasalo-Token", "tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("compartir: %v %v", err, resp)
	}
	resp.Body.Close()
	st := a.snapshot()
	if !st.Phone.Share || len(st.Phone.URLs) == 0 && len(st.Device.IPs) > 0 {
		t.Fatalf("estado del teléfono inesperado: %+v", st.Phone)
	}
	for _, url := range st.Phone.URLs {
		if !strings.HasPrefix(url, "https://") || !strings.Contains(url, fmt.Sprintf(":%d/m/%s/", a.peerPort, a.phone.token)) {
			t.Fatalf("dirección del QR inesperada: %s", url)
		}
	}

}

func TestPhonePageAlsoOverPlainHTTPButOnlyThePhoneRoutes(t *testing.T) {
	a := newTestApp(t, "PC-HTTP")
	if a.httpPort == 0 {
		t.Skip("no se pudo abrir el puerto HTTP en este entorno")
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", a.httpPort)
	get := func(path string) int {
		resp, err := http.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	tok := a.phone.token
	if c := get("/m/" + tok + "/"); c != 200 {
		t.Fatalf("página por HTTP = %d", c)
	}
	if c := get("/m/" + tok + "/api/info"); c != 200 {
		t.Fatalf("info por HTTP = %d", c)
	}
	if c := get("/m/malaclave/api/info"); c != 404 {
		t.Fatalf("clave mala por HTTP = %d", c)
	}
	// nada del protocolo entre computadores se ofrece sin cifrar
	for _, p := range []string{"/v1/info", "/v1/status/x/0"} {
		if c := get(p); c != 404 {
			t.Fatalf("%s sin cifrar = %d, esperaba 404", p, c)
		}
	}
	st := a.snapshot()
	for _, u := range st.Phone.HTTPURLs {
		if !strings.HasPrefix(u, "http://") || !strings.Contains(u, fmt.Sprintf(":%d/m/%s/", a.httpPort, tok)) {
			t.Fatalf("dirección HTTP inesperada: %s", u)
		}
	}
	if len(st.Phone.HTTPURLs) != len(st.Phone.URLs) {
		t.Fatalf("debía haber una dirección HTTP por cada HTTPS")
	}
}

func TestPhoneTokenIsStableAndCanBeChanged(t *testing.T) {
	dir := t.TempDir()
	a := newApp(filepath.Join(dir, "d"))
	b := newApp(filepath.Join(dir, "d")) // "reabrir" el programa
	if a.phone.token == "" || a.phone.token != b.phone.token {
		t.Fatalf("la clave debía conservarse al reabrir: %q vs %q", a.phone.token, b.phone.token)
	}
	old := a.phone.token
	a.rotatePhoneToken()
	c := newApp(filepath.Join(dir, "d"))
	if a.phone.token == old || c.phone.token != a.phone.token {
		t.Fatalf("la clave nueva debía cambiar y guardarse")
	}
}
