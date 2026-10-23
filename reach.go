package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Todo lo que hace falta para saber si de verdad se puede llegar a otro equipo:
// qué direcciones probar, probarlas, y explicar con palabras simples por qué no.

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// lanAddr dice si una dirección es de una red local (casera, de oficina,
// automática o de VPN tipo Tailscale). Una dirección pública que llegue en un
// anuncio se descarta: así nadie puede hacer que enviemos datos a internet.
func lanAddr(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4.IsPrivate() || ip4.IsLinkLocalUnicast() || cgnat.Contains(ip4)
}

// localNets son las redes IPv4 a las que este equipo está conectado ahora.
func localNets() []*net.IPNet {
	var out []*net.IPNet
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, ad := range addrs {
			if ipn, ok := ad.(*net.IPNet); ok && ipn.IP.To4() != nil {
				out = append(out, ipn)
			}
		}
	}
	return out
}

// candidateAddrs arma la lista de direcciones a probar para un equipo: primero
// desde la que llegó su anuncio (es la que seguro nos alcanzó), luego las que
// dice tener en una red igual a la nuestra, y al final las demás.
func candidateAddrs(src net.IP, advertised []string) []string {
	out := []string{src.String()}
	seen := map[string]bool{src.String(): true}
	nets := localNets()
	var same, other []string
	for _, s := range advertised {
		ip := net.ParseIP(strings.TrimSpace(s))
		if ip == nil || !lanAddr(ip) || seen[ip.String()] {
			continue
		}
		seen[ip.String()] = true
		inSame := false
		for _, n := range nets {
			if n.Contains(ip) {
				inSame = true
				break
			}
		}
		if inSame {
			same = append(same, ip.String())
		} else {
			other = append(other, ip.String())
		}
	}
	out = append(out, same...)
	out = append(out, other...)
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

// ---------------------------------------------------------------- errores de red explicados

// netErrKind clasifica un error de red sin depender del idioma de Windows
// (los textos del sistema salen traducidos, los números no).
func netErrKind(err error) string {
	if err == nil {
		return ""
	}
	if strings.Contains(err.Error(), "huella") {
		return "identity"
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch uintptr(errno) {
		case 10061, uintptr(syscall.ECONNREFUSED):
			return "refused"
		case 10060, uintptr(syscall.ETIMEDOUT):
			return "timeout"
		case 10051, 10065, 10050, uintptr(syscall.ENETUNREACH), uintptr(syscall.EHOSTUNREACH):
			return "unreachable"
		}
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return "timeout"
	}
	return "other"
}

// kindRank sirve para quedarse con el error más útil cuando fallan varias direcciones.
func kindRank(k string) int {
	switch k {
	case "identity":
		return 4
	case "refused":
		return 3
	case "unreachable":
		return 2
	case "timeout":
		return 1
	}
	return 0
}

// whyUnreachable explica en palabras simples por qué no se pudo entrar a un equipo.
func whyUnreachable(kind, name string) string {
	switch kind {
	case "identity":
		return "«" + name + "» cambió de identidad. Vuelve a buscarlo en la lista."
	case "refused":
		return "«" + name + "» rechazó la conexión. Revisa que Pásalo siga abierto allá, en modo Recibir."
	case "unreachable":
		return "No hay camino hasta «" + name + "». ¿Están los dos en la misma red Wi-Fi o conectados por cable?"
	}
	return "Veo a «" + name + "» en la red, pero no puedo entrar. Casi siempre es el Firewall de Windows de ese equipo (o su antivirus). " +
		"Allá: abre Pásalo → Ajustes → «Arreglar conexión». Si sigue igual, revisa que el antivirus deje pasar a Pásalo."
}

// ---------------------------------------------------------------- probar direcciones

type probeResult struct {
	info peerInfo
	port int
	fp   string
	host string
}

// fetchInfo pide /v1/info a un equipo. Si se conoce la huella, debe coincidir.
func fetchInfo(ctx context.Context, host string, port int, wantFP string) (*probeResult, error) {
	var got string
	cl := newPeerClient(func(fp string) error {
		got = fp
		if wantFP != "" && fp != wantFP {
			return errors.New("la huella del equipo no coincide")
		}
		return nil
	})
	if tr, ok := cl.Transport.(*http.Transport); ok {
		tr.DisableKeepAlives = true
		defer tr.CloseIdleConnections()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "https://"+net.JoinHostPort(host, strconv.Itoa(port))+"/v1/info", nil)
	if err != nil {
		return nil, err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var info peerInfo
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<16)).Decode(&info); err != nil || info.ID == "" {
		return nil, fmt.Errorf("no es Pásalo")
	}
	return &probeResult{info: info, port: port, fp: got, host: host}, nil
}

// probeHosts prueba varias direcciones del mismo equipo. Empieza por la primera
// y, si tarda, va sumando las otras; se queda con la primera que responde.
func probeHosts(parent context.Context, hosts []string, port int, wantFP string, stagger time.Duration) (*probeResult, error) {
	if len(hosts) == 0 {
		return nil, errors.New("sin direcciones")
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	type res struct {
		r   *probeResult
		err error
	}
	ch := make(chan res, len(hosts))
	for i, h := range hosts {
		go func(i int, h string) {
			if i > 0 {
				select {
				case <-time.After(time.Duration(i) * stagger):
				case <-ctx.Done():
					ch <- res{nil, ctx.Err()}
					return
				}
			}
			r, err := fetchInfo(ctx, h, port, wantFP)
			ch <- res{r, err}
		}(i, h)
	}
	var best error
	for range hosts {
		r := <-ch
		if r.err == nil {
			return r.r, nil
		}
		if best == nil || kindRank(netErrKind(r.err)) > kindRank(netErrKind(best)) {
			best = r.err
		}
	}
	return nil, best
}

// probe busca Pásalo en una dirección escrita a mano. Sin puerto, prueba los
// puertos normales a la vez.
func (a *App) probe(host string, port int) (*probeResult, error) {
	ports := []int{port}
	if port == 0 {
		ports = ports[:0]
		for i := 0; i < 10; i++ {
			ports = append(ports, defaultPeerPort+i)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	type res struct {
		r   *probeResult
		err error
	}
	ch := make(chan res, len(ports))
	for _, p := range ports {
		go func(p int) {
			r, err := fetchInfo(ctx, host, p, "")
			ch <- res{r, err}
		}(p)
	}
	var best error
	for range ports {
		r := <-ch
		if r.err == nil {
			return r.r, nil
		}
		if best == nil || kindRank(netErrKind(r.err)) > kindRank(netErrKind(best)) {
			best = r.err
		}
	}
	return nil, best
}

// ---------------------------------------------------------------- comprobar equipos vistos por UDP

// needsVerify dice si hay que comprobar por TCP a este equipo (lo llama seenDevice con a.mu tomado).
func needsVerify(d *Device) bool {
	switch d.Reach {
	case "ok":
		return false
	case "blocked":
		return time.Since(d.checked) > 4*time.Second
	}
	return time.Since(d.checked) > 4*time.Second || d.checked.IsZero()
}

// verifyDevice comprueba que al equipo se le puede entrar de verdad por TCP y
// anota qué dirección funcionó. Se ve por UDP != se puede enviar: si el Firewall
// del otro equipo bloquea la entrada, aquí queda marcado como "blocked".
func (a *App) verifyDevice(id string) {
	defer func() {
		a.mu.Lock()
		delete(a.verifying, id)
		a.mu.Unlock()
	}()
	a.mu.Lock()
	cur := a.devices[id]
	if cur == nil {
		a.mu.Unlock()
		return
	}
	hosts, port, fp := append([]string(nil), cur.Addrs...), cur.Port, cur.FP
	a.mu.Unlock()

	r, err := probeHosts(context.Background(), hosts, port, fp, 200*time.Millisecond)

	a.mu.Lock()
	dv := a.devices[id]
	if dv == nil || dv.Port != port {
		a.mu.Unlock()
		return
	}
	dv.checked = time.Now()
	changed := false
	if err == nil && r.info.ID == id {
		changed = dv.Reach != "ok" || dv.Addr != r.host
		dv.Addr, dv.Reach, dv.ReachWhy = r.host, "ok", ""
	} else {
		kind := "other"
		if err != nil {
			kind = netErrKind(err)
		}
		why := whyUnreachable(kind, dv.Name)
		changed = dv.Reach != "blocked" || dv.ReachWhy != why
		dv.Reach, dv.ReachWhy = "blocked", why
	}
	a.mu.Unlock()
	if changed {
		a.touch()
	}
}

// resolveDevice elige la dirección con la que se va a enviar. Comprueba de nuevo
// justo antes de enviar, así un cambio de red o un equipo que cerró Pásalo se
// avisa con un mensaje claro y no con un "se acabó el tiempo".
func (a *App) resolveDevice(ctx context.Context, dev Device) (*probeResult, error) {
	hosts := dev.Addrs
	if len(hosts) == 0 {
		hosts = []string{dev.Addr}
	}
	if dev.Reach == "ok" && dev.Addr != "" { // la que ya funcionó, primero
		hosts = append([]string{dev.Addr}, without(hosts, dev.Addr)...)
	}
	return probeHosts(ctx, hosts, dev.Port, dev.FP, 150*time.Millisecond)
}

func without(list []string, drop string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
}

// ---------------------------------------------------------------- búsqueda a fondo

const scanPorts = 5 // 47625..47629

// scanTargets son las direcciones a revisar: la red de cada conexión real del
// equipo (como mucho un /24, 254 direcciones), sin la propia.
func scanTargets() []string {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	type netw struct {
		base net.IP
		n    int
	}
	var nets []netw
	own := map[string]bool{}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, ad := range addrs {
			ipn, ok := ad.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLinkLocalUnicast() || !lanAddr(ip) || ipRank(ip, ifc.Name) >= 4 {
				continue
			}
			own[ip.String()] = true
			mask := net.CIDRMask(24, 32)
			if ones, _ := ipn.Mask.Size(); ones > 24 {
				mask = ipn.Mask
			}
			ones, bits := mask.Size()
			nets = append(nets, netw{base: ip.Mask(mask), n: 1 << uint(bits-ones)})
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, nw := range nets {
		b := nw.base.To4()
		v0 := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		for i := 1; i < nw.n-1; i++ { // sin la dirección de red ni la de difusión
			v := v0 + uint32(i)
			s := net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)).String()
			if !own[s] && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// deepScan recorre las redes locales buscando equipos con Pásalo abierto en
// modo Recibir. Sirve cuando el router no deja pasar los anuncios por UDP
// (pasa en redes de oficina, hoteles y algunos Wi-Fi). Devuelve cuántos encontró.
func (a *App) deepScan(ctx context.Context) int {
	a.mu.Lock()
	if a.deepBusy {
		a.mu.Unlock()
		return 0
	}
	a.deepBusy = true
	a.mu.Unlock()
	a.touch()
	defer func() {
		a.mu.Lock()
		a.deepBusy = false
		a.mu.Unlock()
		a.touch()
	}()

	targets := scanTargets()
	if a.scanHosts != nil {
		targets = a.scanHosts()
	}
	if len(targets) == 0 {
		return 0
	}
	ports := a.scanPorts
	if ports == nil {
		for i := 0; i < scanPorts; i++ {
			ports = append(ports, defaultPeerPort+i)
		}
	}
	sem := make(chan struct{}, 200)
	var wg sync.WaitGroup
	var mu sync.Mutex
	found := 0
	for _, host := range targets {
		for _, port := range ports {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				wg.Wait()
				return found
			}
			wg.Add(1)
			go func(host string, port int) {
				defer wg.Done()
				defer func() { <-sem }()
				c, err := (&net.Dialer{Timeout: 700 * time.Millisecond}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
				if err != nil {
					return
				}
				_ = c.Close()
				cx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				r, err := fetchInfo(cx, host, port, "")
				if err != nil || r.info.ID == "" || !r.info.Receiving || r.info.ID == a.selfID() {
					return
				}
				a.seenDevice(&Device{ID: r.info.ID, Name: cleanName(r.info.Name), OS: cleanOS(r.info.OS), Addr: host, Addrs: []string{host},
					Port: port, FP: r.fp, Via: "scan", Reach: "ok"})
				a.mu.Lock()
				if key := net.JoinHostPort(host, strconv.Itoa(port)); a.manual[key] == nil {
					a.manual[key] = &pinned{scan: true}
				}
				a.mu.Unlock()
				mu.Lock()
				found++
				mu.Unlock()
			}(host, port)
		}
	}
	wg.Wait()
	return found
}

func (a *App) selfID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.DeviceID
}

// cleanOS deja solo letras minúsculas y números (viene de la red, no se confía).
func cleanOS(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
		if b.Len() >= 16 {
			break
		}
	}
	return b.String()
}
