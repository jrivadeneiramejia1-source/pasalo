package main

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// El paquete de Compartir debe quedar completo: todo archivo que nombra el
// manifiesto tiene que existir al extraerlo.
func TestSharePackageIsComplete(t *testing.T) {
	dir := t.TempDir()
	if err := extractSharePkg(dir); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "AppxManifest.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Identity struct {
			Name string `xml:"Name,attr"`
		} `xml:"Identity"`
	}
	if err := xml.Unmarshal(raw, &m); err != nil {
		t.Fatalf("manifiesto mal formado: %v", err)
	}
	if m.Identity.Name != "Pasalo.Compartir" {
		t.Fatalf("nombre del paquete = %q", m.Identity.Name)
	}
	text := string(raw)
	for _, must := range []string{`windows.shareTarget`, `StorageItems`, `SupportsAnyFileType`, `runFullTrust`, `Windows.FullTrustApplication`} {
		if !strings.Contains(text, must) {
			t.Errorf("el manifiesto no contiene %q", must)
		}
	}
	refs := regexp.MustCompile(`(?:Executable|Logo|Square150x150Logo|Square44x44Logo)="([^"]+)"|<Logo>([^<]+)</Logo>`).FindAllStringSubmatch(text, -1)
	if len(refs) < 5 {
		t.Fatalf("esperaba al menos 5 archivos referenciados, hay %d", len(refs))
	}
	for _, r := range refs {
		rel := r[1] + r[2]
		// El receptor (.exe) no se guarda en git: lo compila GitHub (o `build` con .NET).
		// Sin él, en un equipo de desarrollo solo se avisa; en GitHub (CI=true) es un error.
		if rel == "PasaloShare.exe" && !shareExeEmbedded() && os.Getenv("CI") == "" {
			t.Logf("aviso: falta PasaloShare.exe (se compila con .NET); se omite en este equipo")
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(strings.ReplaceAll(rel, `\`, "/")))); err != nil {
			t.Errorf("el manifiesto nombra %q pero no existe: %v", rel, err)
		}
	}
}

func TestOpenEndpointNeedsNoTokenButRejectsBrowsers(t *testing.T) {
	a := newTestApp(t, "X")
	u := newUIServer(a, "tok")
	ln, err := netListenLoopback()
	if err != nil {
		t.Skip("sin red local")
	}
	u.serve(ln)
	base := "http://127.0.0.1:" + itoa(u.port)
	f := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := post(t, base+"/api/open", `{"paths":["`+filepath.ToSlash(f)+`"]}`, ""); code != 200 {
		t.Fatalf("open sin token = %d", code)
	}
	if n := len(a.snapshot().Selection); n != 1 {
		t.Fatalf("selección = %d", n)
	}
	if code := post(t, base+"/api/open", `{"paths":[]}`, "http://evil.example"); code != 403 {
		t.Fatalf("open con Origin = %d, esperaba 403", code)
	}
	if code := post(t, base+"/api/files/clear", `{}`, ""); code != 401 {
		t.Fatalf("API protegida sin token = %d, esperaba 401", code)
	}
}
