package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCandidateAddrsDropsPublicAndKeepsOrder(t *testing.T) {
	src := net.ParseIP("192.168.1.50")
	got := candidateAddrs(src, []string{
		"8.8.8.8",         // pública: se descarta
		"192.168.1.50",    // repetida
		"10.1.2.3",        // privada
		"169.254.9.9",     // automática
		"100.101.102.103", // VPN tipo Tailscale
		"basura",
		"::1",
	})
	if got[0] != "192.168.1.50" {
		t.Fatalf("la primera debe ser desde donde llegó el anuncio: %v", got)
	}
	for _, g := range got {
		if g == "8.8.8.8" || g == "basura" || g == "::1" {
			t.Fatalf("no debía quedar %q en %v", g, got)
		}
	}
	if len(got) != 4 {
		t.Fatalf("esperaba 4 direcciones, hay %v", got)
	}
}

func TestIPRankPutsAutomaticAddressesLast(t *testing.T) {
	if r := ipRank(net.ParseIP("169.254.3.4").To4(), "Ethernet"); r != 5 {
		t.Fatalf("169.254 debía ir al final, rank=%d", r)
	}
	if r := ipRank(net.ParseIP("192.168.0.9").To4(), "Bluetooth Network Connection"); r != 4 {
		t.Fatalf("Bluetooth debía contar como virtual, rank=%d", r)
	}
}

func TestNetErrKind(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("sin red local")
	}
	addr := l.Addr().String()
	l.Close()
	_, err = (&net.Dialer{Timeout: time.Second}).Dial("tcp", addr)
	if k := netErrKind(err); k != "refused" {
		t.Fatalf("puerto cerrado = %q (%v)", k, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	<-ctx.Done()
	if k := netErrKind(ctx.Err()); k != "timeout" {
		t.Fatalf("plazo vencido = %q", k)
	}
	if k := netErrKind(errors.New("tls: la huella del equipo no coincide")); k != "identity" {
		t.Fatalf("huella = %q", k)
	}
	if k := netErrKind(errors.New("otra cosa")); k != "other" {
		t.Fatalf("otro = %q", k)
	}
}

// silentServer acepta conexiones y no contesta nada: lo mismo que se ve cuando un
// Firewall "se traga" los paquetes.
func silentServer(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("sin red local")
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func reachOf(a *App, id string) (string, string) {
	for _, d := range a.snapshot().Devices {
		if d.ID == id {
			return d.Reach, d.ReachWhy
		}
	}
	return "", ""
}

func TestBlockedDeviceIsMarkedAndExplained(t *testing.T) {
	tx := newTestApp(t, "TX")

	// 1) nadie escucha en ese puerto: "rechazó la conexión"
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("sin red local")
	}
	closed := l.Addr().(*net.TCPAddr).Port
	l.Close()
	tx.seenDevice(&Device{ID: "a1", Name: "PC-CERRADA", Addr: "127.0.0.1", Port: closed, Via: "udp"})
	waitFor(t, "marcar como no alcanzable", func() bool { r, _ := reachOf(tx, "a1"); return r == "blocked" })
	if _, why := reachOf(tx, "a1"); !strings.Contains(why, "rechazó") {
		t.Fatalf("mensaje inesperado: %q", why)
	}

	// 2) acepta la conexión pero no contesta
	tx.seenDevice(&Device{ID: "a2", Name: "PC-CON-FIREWALL", Addr: "127.0.0.1", Port: silentServer(t), Via: "udp"})
	waitFor(t, "marcar como bloqueado por silencio", func() bool { r, _ := reachOf(tx, "a2"); return r == "blocked" })
	if _, why := reachOf(tx, "a2"); !strings.Contains(why, "Firewall") || !strings.Contains(why, "Arreglar conexión") {
		t.Fatalf("debía explicar el Firewall: %q", why)
	}
}

func TestSendExplainsWhenPeerIsBlocked(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	src := t.TempDir()
	write(t, filepath.Join(src, "x.txt"), 10, 1)
	tx.addPaths([]string{filepath.Join(src, "x.txt")})
	tx.seenDevice(&Device{ID: rx.cfg.DeviceID, Name: "RX", Addr: "127.0.0.1", Port: silentServer(t), FP: rx.fp})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "error explicado", func() bool { return transferStatus(tx, tr.ID) == "error" })
	if e := tx.findTransfer(tr.ID).Err; !strings.Contains(e, "Firewall") {
		t.Fatalf("debía mencionar el Firewall: %q", e)
	}
}

func TestSendPicksTheAddressThatWorks(t *testing.T) {
	rx, tx := newTestApp(t, "RX"), newTestApp(t, "TX")
	rx.cfg.AskConfirm = false
	rx.setReceiving(true)
	src := t.TempDir()
	write(t, filepath.Join(src, "x.txt"), 1234, 1)
	tx.addPaths([]string{filepath.Join(src, "x.txt")})
	// el anuncio llegó desde una dirección que no sirve (adaptador raro); la buena viene después
	tx.seenDevice(&Device{ID: rx.cfg.DeviceID, Name: "RX", Addr: "192.0.2.1", Addrs: []string{"192.0.2.1", "127.0.0.1"}, Port: rx.peerPort, FP: rx.fp, Via: "udp"})
	waitFor(t, "dirección verificada", func() bool {
		for _, d := range tx.snapshot().Devices {
			if d.ID == rx.cfg.DeviceID {
				return d.Reach == "ok" && d.Addr == "127.0.0.1"
			}
		}
		return false
	})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "enviado", func() bool { return transferStatus(tx, tr.ID) == "done" })
	sameContent(t, filepath.Join(src, "x.txt"), filepath.Join(rx.cfg.DestDir, "x.txt"))
}

func TestBeaconCarriesAllAddresses(t *testing.T) {
	rx, tx := newTestApp(t, "RX-IPS"), newTestApp(t, "TX-IPS")
	pr, pt := freeUDPPort(t), freeUDPPort(t)
	rx.startDiscovery(pr, fmt.Sprintf("127.0.0.1:%d", pt))
	tx.startDiscovery(pt, fmt.Sprintf("127.0.0.1:%d", pr))
	if !rx.disc.ok || !tx.disc.ok {
		t.Skip("no hay UDP local en este entorno")
	}
	tx.setScanning(true)
	rx.setReceiving(true)
	waitFor(t, "ver al receptor", func() bool { return len(tx.snapshot().Devices) == 1 })
	d := tx.snapshot().Devices[0]
	if d.Addrs[0] != "127.0.0.1" {
		t.Fatalf("la primera debía ser desde donde llegó: %v", d.Addrs)
	}
	for _, ad := range d.Addrs[1:] {
		if !lanAddr(net.ParseIP(ad)) {
			t.Fatalf("dirección no local en la lista: %s", ad)
		}
	}
	waitFor(t, "verificado", func() bool { r, _ := reachOf(tx, d.ID); return r == "ok" })
}

func TestDeepScanFindsReceivers(t *testing.T) {
	rx, tx := newTestApp(t, "RX-SCAN"), newTestApp(t, "TX-SCAN")
	rx.cfg.AskConfirm = false
	tx.scanHosts = func() []string { return []string{"127.0.0.1"} }
	tx.scanPorts = []int{rx.peerPort}
	// sin estar en modo Recibir no debe aparecer
	if n := tx.deepScan(context.Background()); n != 0 {
		t.Fatalf("encontró %d equipos que no están recibiendo", n)
	}
	rx.setReceiving(true)
	if n := tx.deepScan(context.Background()); n != 1 {
		t.Fatalf("esperaba 1 equipo, encontró %d", n)
	}
	ds := tx.snapshot().Devices
	if len(ds) != 1 || ds[0].Name != "RX-SCAN" || ds[0].Via != "scan" || ds[0].Reach != "ok" {
		t.Fatalf("equipo inesperado: %+v", ds)
	}
	// y debe poder enviarle
	src := t.TempDir()
	write(t, filepath.Join(src, "y.txt"), 99, 1)
	tx.addPaths([]string{filepath.Join(src, "y.txt")})
	tr, err := tx.startSend(rx.cfg.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "enviado", func() bool { return transferStatus(tx, tr.ID) == "done" })
}

func TestScanTargetsStayInsideLocalNetworks(t *testing.T) {
	ts := scanTargets()
	for _, h := range ts {
		ip := net.ParseIP(h)
		if ip == nil || !lanAddr(ip) || ip.IsLinkLocalUnicast() {
			t.Fatalf("no debía escanear %s", h)
		}
	}
	if len(ts) > 4*254 {
		t.Fatalf("demasiadas direcciones a revisar: %d", len(ts))
	}
}

func TestDeepScanResultsKeepTheirLabelAndFadeWhenGone(t *testing.T) {
	rx, tx := newTestApp(t, "RX-FADE"), newTestApp(t, "TX-FADE")
	rx.setReceiving(true)
	tx.scanHosts = func() []string { return []string{"127.0.0.1"} }
	tx.scanPorts = []int{rx.peerPort}
	if n := tx.deepScan(context.Background()); n != 1 {
		t.Fatalf("esperaba 1 equipo, encontró %d", n)
	}
	key := fmt.Sprintf("127.0.0.1:%d", rx.peerPort)
	tx.pollManual(key)
	if ds := tx.snapshot().Devices; len(ds) != 1 || ds[0].Via != "scan" || ds[0].Manual {
		t.Fatalf("tras consultarlo debía seguir marcado como hallado a fondo: %+v", ds)
	}
	// el equipo deja de responder: tras varias consultas fallidas se suelta
	rx.setReceiving(false)
	for i := 0; i < 5; i++ {
		tx.mu.Lock()
		if p := tx.manual[key]; p != nil {
			p.busy = true
		}
		tx.mu.Unlock()
		tx.pollManual(key)
	}
	tx.mu.Lock()
	_, still := tx.manual[key]
	tx.mu.Unlock()
	if still {
		t.Fatalf("la dirección hallada a fondo debía soltarse después de 5 fallos")
	}
	// en cambio, una escrita a mano se conserva
	rx.setReceiving(true)
	if err := tx.addManual(key); err != nil {
		t.Fatal(err)
	}
	rx.setReceiving(false)
	for i := 0; i < 8; i++ {
		tx.pollManual(key)
	}
	tx.mu.Lock()
	_, kept := tx.manual[key]
	tx.mu.Unlock()
	if !kept {
		t.Fatalf("una dirección escrita a mano no debía soltarse")
	}
}
