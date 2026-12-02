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
	if !existed || old.Name != d.Name || old.Addr != d.Addr || old.Port != d.Port || old.Remote != d.Remote || old.Route != d.Route || old.RouteWarn != d.RouteWarn {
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
				a.remote.scanPeers(false)
			}
		}
		a.pruneDevices()
	}
}

// scanNow fuerza una búsqueda inmediata en red local y por Internet.
func (a *App) scanNow() {
	a.mu.Lock()
	manual := make([]string, 0, len(a.manual))
	for m := range a.manual {
		manual = append(manual, m)
	}
	a.mu.Unlock()
	a.broadcastNow()
	for _, m := range manual {
		go a.pollManual(m)
	}
	if a.remote != nil {
		a.remote.scanPeers(true)
	}
}

func (a *App) pruneDevices() {
	a.mu.Lock()
	changed := false
	for id, dv := range a.devices {
		ttl := deviceTTL
		if dv.Remote {
			ttl = remoteDeviceTTL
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

// ---------------------------------------------------------------- equipos escritos a mano (IP o nombre)

func parseHostPort(s string) (host string, port int) {
	s = strings.TrimSpace(strings.Trim(s, `"'`))
	low := strings.ToLower(s)
	for _, pref := range []string{"por internet:", "internet:", "wi-fi local:", "wifi local:", "wifi:", "solo mismo wi-fi:", "lan:"} {
		if strings.HasPrefix(low, pref) {
			s = strings.TrimSpace(s[len(pref):])
			break
		}
	}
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

func (a *App) probeLAN(host string, port int, timeout time.Duration) (*probeResult, error) {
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
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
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

func (a *App) probe(host string, port int) (*probeResult, error) {
	return a.probeWithTimeout(host, port, remoteProbeManualWait)
}

func (a *App) probeWithTimeout(host string, port int, remoteTimeout time.Duration) (*probeResult, error) {
	useRemote := a.remote != nil && a.remote.connected() && isTailscaleHost(host)
	if useRemote {
		pr, err := a.remote.probeRemotePeer(host, port, remoteTimeout)
		if err == nil {
			pr.remote = true
			return pr, nil
		}
		// Respaldo: si el otro equipo usa Tailscale del sistema y no está en nuestra red embebida, intentar dialer del SO.
		if lpr, lerr := a.probeLAN(host, port, 2500*time.Millisecond); lerr == nil {
			return lpr, nil
		}
		return nil, err
	}
	return a.probeLAN(host, port, 3000*time.Millisecond)
}

// addManual intenta conectar con un código corto, una IP o nombre escrito por la persona.
func (a *App) addManual(addr string) error {
	if looksLikeShareCode(addr) {
		_, err := a.connectByCode(addr)
		return err
	}
	host, port := parseHostPort(addr)
	if host == "" {
		return fmt.Errorf("escribe la dirección por Internet (100.x.y.z) o el nombre del otro equipo")
	}
	if ip := net.ParseIP(host); ip == nil && strings.ContainsAny(host, " /\\") {
		return fmt.Errorf("esa dirección no es válida")
	}

	remoteOn := a.remote != nil && a.remote.connected()
	rv := RemoteView{}
	if a.remote != nil {
		rv = a.remote.snapshot()
	}

	// Si Por Internet está activo, intentar resolver por IP 100.x.y.z o nombre de equipo dentro de la cuenta.
	var resolved resolvedRemotePeer
	if remoteOn {
		resolved = a.remote.resolvePeer(host)
		if resolved.Self {
			return fmt.Errorf("esa es la dirección por Internet de este mismo equipo")
		}
		if resolved.Found && resolved.IP != "" {
			host = resolved.IP
		}
	}

	pr, err := a.probeWithTimeout(host, port, remoteProbeManualWait)
	if err != nil {
		// Diagnóstico claro según el tipo de dirección y si Por Internet está activo.
		if isPrivateLANIP(host) {
			if remoteOn {
				return fmt.Errorf("%s es una dirección de Wi-Fi local (solo sirve en la misma red). Para enviar a otro Wi-Fi usa la dirección verde «Por Internet» (100.x.y.z) del otro equipo", host)
			}
			return fmt.Errorf("%s es una dirección de Wi-Fi local (solo sirve en la misma red). Como están en redes distintas, pulsa «Activar por Internet» en ambos computadores y usa la dirección 100.x.y.z (o aparecerá solo)", host)
		}
		if isTailscaleHost(host) {
			if !remoteOn {
				return fmt.Errorf("para conectar a %s entre redes distintas primero pulsa «Activar por Internet» en ambos equipos e inicia sesión con la misma cuenta", host)
			}
			if !resolved.Found {
				acct := ""
				if rv.Account != "" {
					acct = " (" + rv.Account + ")"
				}
				return fmt.Errorf("la dirección %s no aparece en tu cuenta por Internet%s. Revisa que ambos computadores hayan iniciado sesión con la misma cuenta", host, acct)
			}
			lowErr := strings.ToLower(err.Error())
			if strings.Contains(lowErr, "connection refused") {
				return fmt.Errorf("encontré %s en tu red por Internet, pero Pásalo no está abierto allá con «Por Internet» activo", host)
			}
			return fmt.Errorf("no respondió %s por Internet (tiempo agotado). Revisa que el otro computador esté encendido, con Pásalo abierto y «Por Internet» activado", host)
		}
		if !remoteOn {
			return fmt.Errorf("no encontré Pásalo en %s. Si el otro equipo está en otro Wi-Fi, pulsa «Activar por Internet» en ambos computadores", host)
		}
		return fmt.Errorf("no encontré Pásalo en %s. Revisa que esté abierto allá en modo Recibir y con «Por Internet» activo", host)
	}

	if pr.info.ID == a.cfg.DeviceID {
		return fmt.Errorf("esa es la dirección de este mismo equipo")
	}
	if !pr.info.Receiving {
		return fmt.Errorf("%s está conectado, pero aún no ha pulsado «Recibir». Pulsa Recibir en el otro equipo", cleanName(pr.info.Name))
	}
	a.mu.Lock()
	a.manual[net.JoinHostPort(host, strconv.Itoa(pr.port))] = true
	a.mu.Unlock()
	a.seenDevice(&Device{ID: pr.info.ID, Name: cleanName(pr.info.Name), OS: pr.info.OS, Addr: host, Port: pr.port, FP: pr.fp, Manual: true, Remote: pr.remote})
	return nil
}

func (a *App) pollManual(hostport string) {
	host, port := parseHostPort(hostport)
	pr, err := a.probeWithTimeout(host, port, remoteProbeScanWait)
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
