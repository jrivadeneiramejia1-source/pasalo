package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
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
	var out []*net.UDPAddr
	seen := map[string]bool{}
	add := func(ua *net.UDPAddr) {
		if ua == nil {
			return
		}
		k := ua.String()
		if !seen[k] {
			seen[k] = true
			out = append(out, ua)
		}
	}
	for _, ua := range d.extra {
		add(ua)
	}
	add(&net.UDPAddr{IP: net.IPv4bcast, Port: d.port})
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
			add(&net.UDPAddr{IP: bc, Port: d.port})
		}
	}
	return out
}

func (d *Discovery) selfBeacon(t string) []byte {
	a := d.app
	a.mu.Lock()
	b := beacon{
		App: "pasalo", V: 1, T: t, ID: a.cfg.DeviceID, Name: a.cfg.DeviceName,
		OS: runtime.GOOS, Port: a.peerPort, FP: a.fp, Rx: a.receiving,
	}
	a.mu.Unlock()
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
		receiving := a.receiving && a.peerPort > 0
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
			if b.Rx && b.Port > 0 {
				a.seenDevice(&Device{ID: b.ID, Name: cleanName(b.Name), OS: b.OS, Addr: ua.IP.String(), Port: b.Port, FP: b.FP})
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

func (a *App) seenDevice(d *Device) {
	d.LastSeen = time.Now()
	a.mu.Lock()
	old, existed := a.devices[d.ID]
	if existed {
		// Si ya lo vemos por Wi-Fi/LAN local reciente, no degradar a conexión remota.
		if !old.Remote && d.Remote && time.Since(old.LastSeen) <= deviceTTL {
			a.mu.Unlock()
			return
		}
		d.Manual = d.Manual || old.Manual
	}
	a.devices[d.ID] = d
	a.mu.Unlock()
	if !existed || old.Name != d.Name || old.Addr != d.Addr || old.Port != d.Port || old.Remote != d.Remote {
		a.touch()
	}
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

// broadcastNow avisa de inmediato (al entrar o cambiar de nombre).
func (a *App) broadcastNow() {
	select {
	case a.nudge <- struct{}{}:
	default:
	}
}

// announceStop avisa de inmediato a la red que este equipo dejó de recibir.
func (a *App) announceStop() {
	a.mu.Lock()
	d := a.disc
	a.mu.Unlock()
	if d != nil && d.ok {
		d.send(d.selfBeacon("ann"), d.targets())
	}
}

func (a *App) discoveryLoop(d *Discovery) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
		case <-a.nudge:
		}
		a.mu.Lock()
		receiving, scanning, peerPort := a.receiving, a.scanning, a.peerPort
		manual := make([]string, 0, len(a.manual))
		for m := range a.manual {
			manual = append(manual, m)
		}
		a.mu.Unlock()
		if d != nil && d.ok {
			if receiving && peerPort > 0 {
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
			if a.remote != nil {
				a.remote.scanPeers()
			}
		}
		a.pruneDevices()
	}
}

func (a *App) pruneDevices() {
	a.mu.Lock()
	changed := false
	for id, dv := range a.devices {
		ttl := deviceTTL
		if dv.Remote {
			ttl = 15 * time.Second
		}
		if time.Since(dv.LastSeen) > ttl {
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

type probeResult struct {
	info   peerInfo
	port   int
	fp     string
	remote bool
}

func (a *App) probe(host string, port int) (*probeResult, error) {
	useRemote := a.remote != nil && a.remote.connected() && isTailscaleHost(host)
	if useRemote {
		pr, err := a.remote.probeRemotePeer(host, port)
		if err == nil {
			pr.remote = true
			return pr, nil
		}
		return nil, err
	}

	ports := []int{port}
	if port == 0 {
		ports = ports[:0]
		for i := 0; i < 10; i++ {
			ports = append(ports, defaultPeerPort+i)
		}
	}
	type res struct {
		r   *probeResult
		err error
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	ch := make(chan res, len(ports))
	for _, p := range ports {
		go func(p int) {
			var fp string
			tr := newPeerClient(func(got string) error { fp = got; return nil })
			defer tr.CloseIdleConnections()
			req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+net.JoinHostPort(host, strconv.Itoa(p))+"/v1/info", nil)
			resp, err := tr.Do(req)
			if err != nil {
				ch <- res{nil, err}
				return
			}
			defer resp.Body.Close()
			var info peerInfo
			if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<16)).Decode(&info); err != nil || info.ID == "" {
				ch <- res{nil, fmt.Errorf("no es Pásalo")}
				return
			}
			ch <- res{&probeResult{info: info, port: p, fp: fp}, nil}
		}(p)
	}
	var last error
	for range ports {
		r := <-ch
		if r.err == nil {
			return r.r, nil
		}
		last = r.err
	}
	return nil, last
}

// addManual intenta conectar con una IP escrita por la persona (LAN o remota 100.x.y.z).
func (a *App) addManual(addr string) error {
	host, port := parseHostPort(addr)
	if host == "" {
		return fmt.Errorf("escribe la dirección que aparece en el otro equipo, por ejemplo 192.168.1.25 o 100.x.y.z")
	}
	if ip := net.ParseIP(host); ip == nil && strings.ContainsAny(host, " /\\") {
		return fmt.Errorf("esa dirección no es válida")
	}
	pr, err := a.probe(host, port)
	if err != nil {
		if isTailscaleHost(host) && (a.remote == nil || !a.remote.connected()) {
			return fmt.Errorf("para conectar a %s primero activa «Enviar por Internet» en ambos equipos", host)
		}
		return fmt.Errorf("no encontré Pásalo en %s. Revisa que esté abierto allá y conectado a la red", host)
	}
	if pr.info.ID == a.cfg.DeviceID {
		return fmt.Errorf("esa es la dirección de este mismo equipo")
	}
	if !pr.info.Receiving {
		return fmt.Errorf("%s está abierto pero no en modo Recibir. Pulsa Recibir allá", cleanName(pr.info.Name))
	}
	a.mu.Lock()
	a.manual[net.JoinHostPort(host, strconv.Itoa(pr.port))] = true
	a.mu.Unlock()
	a.seenDevice(&Device{ID: pr.info.ID, Name: cleanName(pr.info.Name), OS: pr.info.OS, Addr: host, Port: pr.port, FP: pr.fp, Manual: true, Remote: pr.remote})
	return nil
}

func (a *App) pollManual(hostport string) {
	host, port := parseHostPort(hostport)
	pr, err := a.probe(host, port)
	if err != nil || !pr.info.Receiving {
		return
	}
	a.seenDevice(&Device{ID: pr.info.ID, Name: cleanName(pr.info.Name), OS: pr.info.OS, Addr: host, Port: pr.port, FP: pr.fp, Manual: true, Remote: pr.remote})
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
