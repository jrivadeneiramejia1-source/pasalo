package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.3.0", "2.2.0", 1},
		{"v2.3.0", "2.3.0", 0},
		{"2.1.2", "2.2.0", -1},
		{"2.10.0", "2.9.9", 1},
		{"2.3.0", "", 1},
		{"", "2.3.0", -1},
		{"2.3.0-rc1", "2.3.0", 0},
		{"3.0.0", "2.99.99", 1},
	}
	for _, tc := range cases {
		if got := compareSemver(tc.a, tc.b); got != tc.want {
			t.Errorf("compareSemver(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestReplaceEndpointSecurityAndQuit(t *testing.T) {
	a := newTestApp(t, "ReplaceTest")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ui := newUIServer(a, "tok-replace")
	ui.serve(ln)
	base := fmt.Sprintf("http://127.0.0.1:%d", ui.port)

	// 1. Petición desde un navegador (con Origin) debe ser rechazada con 403
	req, _ := http.NewRequest("POST", base+"/api/replace", nil)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("POST /api/replace con Origin = %d, esperaba 403", resp.StatusCode)
	}
	select {
	case <-ui.quit:
		t.Fatalf("ui.quit no debía cerrarse con petición rechazada")
	default:
	}

	// 2. Petición local legítima sin Origin cierra ui.quit limpiamente
	resp, err = http.Post(base+"/api/replace", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("POST /api/replace local = %d, esperaba 200", resp.StatusCode)
	}
	select {
	case <-ui.quit:
	case <-time.After(time.Second):
		t.Fatalf("ui.quit no se cerró tras POST /api/replace")
	}

	// 3. Llamar una segunda vez debe ser idempotente (sin panic)
	resp, err = http.Post(base+"/api/replace", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("segundo POST /api/replace = %d, esperaba 200", resp.StatusCode)
	}
}

func TestForwardToPrimaryReplacesOlderAndForwardsSameVersion(t *testing.T) {
	// Caso 1: copia abierta con versión anterior (2.2.0) -> debe reemplazarse
	lnOld, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	oldPort := lnOld.Addr().(*net.TCPAddr).Port
	var replaced atomic.Bool
	muxOld := http.NewServeMux()
	srvOld := &http.Server{Handler: muxOld}
	muxOld.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"app": "pasalo", "pid": 0, "version": "2.2.0"})
	})
	muxOld.HandleFunc("POST /api/replace", func(w http.ResponseWriter, r *http.Request) {
		replaced.Store(true)
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		go func() {
			time.Sleep(40 * time.Millisecond)
			_ = srvOld.Close()
		}()
	})
	go func() { _ = srvOld.Serve(lnOld) }()

	err = forwardToPrimary(oldPort, nil)
	if !errors.Is(err, errReplacedPrimary) {
		t.Fatalf("forwardToPrimary contra 2.2.0 = %v, esperaba errReplacedPrimary", err)
	}
	if !replaced.Load() {
		t.Fatalf("esperaba que /api/replace fuera invocado contra versión anterior")
	}
	// El puerto ya debe haber quedado libre para la versión nueva
	rebound, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", oldPort))
	if err != nil {
		t.Fatalf("el puerto %d no quedó libre tras reemplazar la versión anterior: %v", oldPort, err)
	}
	rebound.Close()

	// Caso 2: copia abierta con la misma versión -> debe reenviar a /api/open sin cerrar
	lnSame, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lnSame.Close()
	samePort := lnSame.Addr().(*net.TCPAddr).Port
	var opened atomic.Bool
	muxSame := http.NewServeMux()
	srvSame := &http.Server{Handler: muxSame}
	defer srvSame.Close()
	muxSame.HandleFunc("GET /api/ping", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"app": "pasalo", "pid": 0, "version": version})
	})
	muxSame.HandleFunc("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		opened.Store(true)
		_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	go func() { _ = srvSame.Serve(lnSame) }()

	if err := forwardToPrimary(samePort, []string{"/tmp/demo.txt"}); err != nil {
		t.Fatalf("forwardToPrimary contra misma versión = %v, esperaba nil", err)
	}
	if !opened.Load() {
		t.Fatalf("esperaba que /api/open fuera invocado con misma versión")
	}
}
