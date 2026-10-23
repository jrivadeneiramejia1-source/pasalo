package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Discovery anuncia este equipo (solo mientras está en modo Recibir) y busca
// otros equipos (solo mientras la pantalla Enviar está abierta). Todo por UDP en
// la red local; no sale nada a internet.
type Discovery struct {
	conn    net.PacketConn
	ok      bool
	extra   []*net.UDPAddr // destinos adicionales (pruebas / redes que bloquean broadcast)
	app     *App
	port    int
	closeMu sync.Once
}

type beacon struct {
	App  string `json:"app"`
	V    int    `json:"v"`
	T    string `json:"t"` // "ann" (anuncio) | "q" (pregunta)
	ID   string `json:"id"`
	Name string `json:"name"`
	OS   string `json:"os"`
	Port int    `json:"port"`
	FP   string `json:"fp"`
	Rx   bool   `json:"rx"`
	// IPs son todas las direcciones del equipo: así, si el anuncio sale por un
	// adaptador raro (VPN, máquina virtual), los demás igual saben cómo llegar.
	IPs []string `json:"ips,omitempty"`
}

func (a *App) startDiscovery(port int, extra string) {
	d := &Discovery{app: a, port: port}
	a.disc = d
	for _, e := range strings.Split(extra, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if ua, err := net.ResolveUDPAddr("udp4", e); err == nil {
			d.extra = append(d.extra, ua)
		}
	}
	conn, err := net.ListenPacket("udp4", ":"+strconv.Itoa(port))
	if err != nil {
		log.Printf("descubrimiento desactivado (UDP %d): %v", port, err)
		go a.discoveryLoop(nil) // igual sigue consultando equipos escritos a mano
		return
	}
	d.conn = conn
	d.ok = true
	go d.readLoop()
	go a.discoveryLoop(d)
}

func (d *Discovery) targets() []*net.UDPAddr {
	out := append([]*net.UDPAddr(nil), d.extra...)
	out = append(out, &net.UDPAddr{IP: net.IPv4bcast, Port: d.port})
	ifs, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, ad := range addrs {
			ipn, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || len(ipn.Mask) != 4 {
				continue
			}
			bc := make(net.IP, 4)
			for i := range ip {
				bc[i] = ip[i] | ^ipn.Mask[i]
			}
			out = append(out, &net.UDPAddr{IP: bc, Port: d.port})
		}
	}
	return out
}

func (d *Discovery) selfBeacon(t string) []byte {
	a := d.app
	a.mu.Lock()
	b := beacon{
		App: "pasalo", V: 2, T: t, ID: a.cfg.DeviceID, Name: a.cfg.DeviceName,
		OS: runtime.GOOS, Port: a.peerPort, FP: a.fp, Rx: a.receiving,
	}
	a.mu.Unlock()
	b.IPs = a.ips()
	raw, _ := json.Marshal(b)
	return raw
}

func (d *Discovery) send(raw []byte, to []*net.UDPAddr) {
	if d.conn == nil {
		return
	}
	for _, t := range to {
		_, _ = d.conn.WriteTo(raw, t)
	}
}

func (d *Discovery) readLoop() {
	buf := make([]byte, 2048)
	for {
		n, from, err := d.conn.ReadFrom(buf)
		if err != nil {
			return
		}
		var b beacon
		if json.Unmarshal(buf[:n], &b) != nil || b.App != "pasalo" || b.ID == "" {
			continue
		}
		a := d.app
		a.mu.Lock()
		self := a.cfg.DeviceID
		receiving := a.receiving
		a.mu.Unlock()
		if b.ID == self {
			continue
		}
		ua, ok := from.(*net.UDPAddr)
		if !ok {
			continue
		}
		switch b.T {
		case "q":
			if receiving {
				d.send(d.selfBeacon("ann"), []*net.UDPAddr{ua})
			}
		case "ann":
			if b.Port < 1 || b.Port > 65535 {
				continue
			}
			if b.Rx {
				addrs := candidateAddrs(ua.IP, b.IPs)
				a.seenDevice(&Device{ID: b.ID, Name: cleanName(b.Name), OS: cleanOS(b.OS), Addr: addrs[0], Addrs: addrs, Port: b.Port, FP: b.FP, Via: "udp"})
			} else {
				a.forgetDevice(b.ID)
			}
		}
	}
}

func cleanName(s string) string {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 40 {
		s = string([]rune(s)[:40])
	}
	if s == "" {
		s = "Equipo sin nombre"
	}
	return s
}

// seenDevice anota (o refresca) un equipo visto en la red y, si todavía no se
// sabe si se le puede entrar por TCP, lo comprueba en segundo plano.
func (a *App) seenDevice(d *Device) {
	d.LastSeen = time.Now()
	if len(d.Addrs) == 0 {
		d.Addrs = []string{d.Addr}
	}
	a.mu.Lock()
	old, existed := a.devices[d.ID]
	changed := !existed
	d.Reach, d.ReachWhy = orStr(d.Reach, "checking"), ""
	if existed {
		d.Manual = d.Manual || old.Manual
		if d.Via == "" {
			d.Via = old.Via
		}
		// misma dirección y mismo puerto que la última vez: se conserva lo ya comprobado
		if old.Port == d.Port && old.FP == d.FP && contains(d.Addrs, old.Addr) && d.Reach == "checking" {
			d.Addr, d.Reach, d.ReachWhy, d.checked = old.Addr, old.Reach, old.ReachWhy, old.checked
		}
		changed = old.Name != d.Name || old.Addr != d.Addr || old.Port != d.Port || old.Reach != d.Reach || !sameStrings(old.Addrs, d.Addrs)
	}
	a.devices[d.ID] = d
	verify := d.Reach != "ok" && needsVerify(d) && !a.verifying[d.ID]
	if verify {
		a.verifying[d.ID] = true
	}
	a.mu.Unlock()
	if verify {
		go a.verifyDevice(d.ID)
	}
	if changed {
		a.touch()
	}
}

func orStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (a *App) forgetDevice(id string) {
	a.mu.Lock()
	_, ok := a.devices[id]
	delete(a.devices, id)
	a.mu.Unlock()
	if ok {
		a.touch()
	}
}

// broadcastNow avisa de inmediato (al entrar o salir del modo Recibir).
func (a *App) broadcastNow() {
	select {
	case a.nudge <- struct{}{}:
	default:
	}
}

func (a *App) discoveryLoop(d *Discovery) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var scanStart time.Time // desde cuándo está abierta la pantalla Enviar
	autoDone := false       // la búsqueda a fondo automática ya se hizo en esta visita
	for {
		select {
		case <-tick.C:
		case <-a.nudge:
		}
		a.mu.Lock()
		receiving, scanning := a.receiving, a.scanning
		manual := make([]string, 0, len(a.manual))
		for m, pin := range a.manual {
			if !pin.busy {
				pin.busy = true
				manual = append(manual, m)
			}
		}
		a.mu.Unlock()
		if d != nil && d.ok {
			if receiving {
				d.send(d.selfBeacon("ann"), d.targets())
			}
			if scanning {
				d.send(d.selfBeacon("q"), d.targets())
			}
		}
		if scanning {
			for _, m := range manual {
				go a.pollManual(m)
			}
			if scanStart.IsZero() {
				scanStart, autoDone = time.Now(), false
			}
			// Si en unos segundos no apareció nadie, el router quizá no deja pasar
			// los anuncios: se revisa la red directamente (una sola vez por visita).
			a.mu.Lock()
			none := len(a.devices) == 0
			a.mu.Unlock()
			if none && !autoDone && time.Since(scanStart) > 6*time.Second {
				autoDone = true
				go a.deepScan(context.Background())
			}
		} else {
			scanStart = time.Time{}
		}
		a.pruneDevices()
	}
}

func (a *App) pruneDevices() {
	a.mu.Lock()
	changed := false
	for id, dv := range a.devices {
		if time.Since(dv.LastSeen) > deviceTTL {
			delete(a.devices, id)
			changed = true
		}
	}
	a.mu.Unlock()
	if changed {
		a.touch()
	}
}

// ---------------------------------------------------------------- equipos escritos a mano (IP)

func parseHostPort(s string) (host string, port int) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	s = strings.TrimSuffix(s, "/")
	if h, p, err := net.SplitHostPort(s); err == nil {
		if n, err := strconv.Atoi(p); err == nil && n > 0 && n < 65536 {
			return h, n
		}
		return h, 0
	}
	return s, 0
}

// addManual intenta conectar con una IP escrita por la persona.
func (a *App) addManual(addr string) error {
	host, port := parseHostPort(addr)
	if host == "" {
		return fmt.Errorf("escribe la dirección que aparece en el otro equipo, por ejemplo 192.168.1.25")
	}
	if ip := net.ParseIP(host); ip == nil && strings.ContainsAny(host, " /\\") {
		return fmt.Errorf("esa dirección no es válida")
	}
	pr, err := a.probe(host, port)
	if err != nil {
		switch netErrKind(err) {
		case "refused":
			return fmt.Errorf("el equipo %s está encendido pero Pásalo no está abierto allá", host)
		case "timeout":
			return fmt.Errorf("%s no responde. Si Pásalo está abierto allá, el Firewall de Windows de ese equipo lo está bloqueando: en ese equipo abre Pásalo → Ajustes → «Arreglar conexión». También revisa que estén en la misma red", host)
		case "unreachable":
			return fmt.Errorf("no hay camino hasta %s: no están en la misma red", host)
		}
		return fmt.Errorf("no encontré Pásalo en %s. Revisa que esté abierto allá y que ambos estén en la misma red", host)
	}
	if pr.info.ID == a.cfg.DeviceID {
		return fmt.Errorf("esa es la dirección de este mismo equipo")
	}
	if !pr.info.Receiving {
		return fmt.Errorf("%s está abierto pero no en modo Recibir. Pulsa Recibir allá", cleanName(pr.info.Name))
	}
	a.mu.Lock()
	key := net.JoinHostPort(host, strconv.Itoa(pr.port))
	if a.manual[key] == nil {
		a.manual[key] = &pinned{}
	}
	a.manual[key].scan = false // lo escribió la persona: se conserva
	a.mu.Unlock()
	a.seenDevice(&Device{ID: pr.info.ID, Name: cleanName(pr.info.Name), OS: cleanOS(pr.info.OS), Addr: host, Addrs: []string{host}, Port: pr.port, FP: pr.fp, Manual: true, Via: "ip", Reach: "ok"})
	return nil
}

func (a *App) pollManual(hostport string) {
	host, port := parseHostPort(hostport)
	pr, err := a.probe(host, port)
	a.mu.Lock()
	pin := a.manual[hostport]
	via := "ip"
	if pin != nil && pin.scan {
		via = "scan"
	}
	if pin != nil {
		pin.busy = false
		if err != nil || !pr.info.Receiving {
			pin.fails++
			if pin.scan && pin.fails >= 5 { // la búsqueda a fondo la halló; ya no responde
				delete(a.manual, hostport)
			}
		} else {
			pin.fails = 0
		}
	}
	a.mu.Unlock()
	if err != nil || !pr.info.Receiving {
		return
	}
	a.seenDevice(&Device{ID: pr.info.ID, Name: cleanName(pr.info.Name), OS: cleanOS(pr.info.OS), Addr: host, Addrs: []string{host}, Port: pr.port, FP: pr.fp, Manual: via == "ip", Via: via, Reach: "ok"})
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
