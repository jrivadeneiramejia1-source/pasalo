package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
)

// RemoteView describe el estado de la red remota embebida (Tailscale / tsnet)
// que permite enviar archivos entre distintos Wi-Fi y ciudades sin instalar nada aparte.
type RemoteView struct {
	State   string `json:"state"`             // off | starting | needs_login | connected | error
	IP      string `json:"ip,omitempty"`      // 100.x.y.z
	DNSName string `json:"dnsName,omitempty"` // pasalo-equipo.tailxxxx.ts.net
	Account string `json:"account,omitempty"` // correo / cuenta conectada
	AuthURL string `json:"authUrl,omitempty"` // enlace de inicio de sesión único en navegador
	Error   string `json:"error,omitempty"`
}

type remoteManager struct {
	mu       sync.Mutex
	app      *App
	view     RemoteView
	srv      *tsnet.Server
	lc       *local.Client
	httpSrv  *http.Server
	cancel   context.CancelFunc
	listening bool
	scanning  bool
	lastScan  time.Time
}

func newRemoteManager(a *App) *remoteManager {
	return &remoteManager{
		app:  a,
		view: RemoteView{State: "off"},
	}
}

func (rm *remoteManager) snapshot() RemoteView {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return rm.view
}

func (rm *remoteManager) connected() bool {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return rm.view.State == "connected" && rm.srv != nil
}

func (rm *remoteManager) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	rm.mu.Lock()
	srv := rm.srv
	rm.mu.Unlock()
	if srv == nil {
		return nil, errors.New("la conexión por Internet no está activa")
	}
	return srv.Dial(ctx, network, addr)
}

func sanitizeRemoteHostname(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			prevDash = false
		case r == 'á' || r == 'à' || r == 'ä':
			b.WriteByte('a')
			prevDash = false
		case r == 'é' || r == 'è' || r == 'ë':
			b.WriteByte('e')
			prevDash = false
		case r == 'í' || r == 'ì' || r == 'ï':
			b.WriteByte('i')
			prevDash = false
		case r == 'ó' || r == 'ò' || r == 'ö':
			b.WriteByte('o')
			prevDash = false
		case r == 'ú' || r == 'ù' || r == 'ü':
			b.WriteByte('u')
			prevDash = false
		case r == 'ñ':
			b.WriteByte('n')
			prevDash = false
		case r == '-' || r == '_' || unicode.IsSpace(r):
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 36 {
			break
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		s = "equipo"
	}
	if !strings.HasPrefix(s, "pasalo-") {
		s = "pasalo-" + s
	}
	return s
}

var tailscalePrefix = netip.MustParsePrefix("100.64.0.0/10")

func isTailscaleHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return tailscalePrefix.Contains(addr)
	}
	low := strings.ToLower(host)
	return strings.HasSuffix(low, ".ts.net") || strings.HasPrefix(low, "pasalo-")
}

func (a *App) enableRemote() error {
	a.mu.Lock()
	a.cfg.RemoteEnabled = true
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	return a.remote.start()
}

func (a *App) disableRemote() error {
	a.mu.Lock()
	a.cfg.RemoteEnabled = false
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.remote.stop()
	a.forgetRemoteDevices()
	return nil
}

func (a *App) logoutRemote() error {
	a.remote.logout()
	a.forgetRemoteDevices()
	a.mu.Lock()
	a.cfg.RemoteEnabled = false
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	return nil
}

func (a *App) forgetRemoteDevices() {
	a.mu.Lock()
	changed := false
	for id, d := range a.devices {
		if d.Remote {
			delete(a.devices, id)
			changed = true
		}
	}
	a.mu.Unlock()
	if changed {
		a.touch()
	}
}

func (rm *remoteManager) setView(v RemoteView) {
	rm.mu.Lock()
	changed := rm.view != v
	rm.view = v
	rm.mu.Unlock()
	if changed {
		rm.app.touch()
	}
}

func (rm *remoteManager) start() error {
	rm.mu.Lock()
	if rm.srv != nil {
		rm.mu.Unlock()
		return nil
	}
	dir := filepath.Join(rm.app.dataDir, "remote")
	_ = os.MkdirAll(dir, 0o700)

	rm.app.mu.Lock()
	devName := rm.app.cfg.DeviceName
	rm.app.mu.Unlock()

	srv := &tsnet.Server{
		Hostname: sanitizeRemoteHostname(devName),
		Dir:      dir,
		Logf:     func(string, ...any) {},
		UserLogf: func(format string, args ...any) {
			log.Printf("[remoto] "+format, args...)
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	rm.srv = srv
	rm.cancel = cancel
	rm.listening = false
	rm.view = RemoteView{State: "starting"}
	rm.mu.Unlock()
	rm.app.touch()

	go rm.run(ctx, srv)
	return nil
}

func (rm *remoteManager) run(ctx context.Context, srv *tsnet.Server) {
	if err := srv.Start(); err != nil {
		if ctx.Err() == nil {
			rm.setView(RemoteView{State: "error", Error: "No pude iniciar el modo por Internet: " + err.Error()})
		}
		return
	}
	lc, err := srv.LocalClient()
	if err != nil {
		if ctx.Err() == nil {
			rm.setView(RemoteView{State: "error", Error: "No pude conectar con el motor remoto: " + err.Error()})
		}
		return
	}
	rm.mu.Lock()
	if rm.srv != srv {
		rm.mu.Unlock()
		return
	}
	rm.lc = lc
	rm.mu.Unlock()

	// Escuchar eventos del bus IPN (incluye BrowseToURL para inicio de sesión).
	go rm.watchBus(ctx, srv, lc)

	// Sondeo de respaldo para estado inicial y transiciones.
	loginRequested := false
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		st, err := lc.Status(ctx)
		if err == nil && st != nil {
			rm.applyStatus(ctx, srv, lc, st, &loginRequested)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (rm *remoteManager) watchBus(ctx context.Context, srv *tsnet.Server, lc *local.Client) {
	watcher, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
	if err != nil {
		return
	}
	defer watcher.Close()
	for {
		n, err := watcher.Next()
		if err != nil {
			return
		}
		if n.BrowseToURL != nil && *n.BrowseToURL != "" {
			url := *n.BrowseToURL
			rm.mu.Lock()
			if rm.srv == srv && rm.view.State != "connected" {
				rm.view = RemoteView{State: "needs_login", AuthURL: url}
				rm.mu.Unlock()
				rm.app.touch()
				continue
			}
			rm.mu.Unlock()
		}
		if n.State != nil || n.LoginFinished != nil {
			if st, err := lc.Status(ctx); err == nil && st != nil {
				req := true
				rm.applyStatus(ctx, srv, lc, st, &req)
			}
		}
	}
}

func (rm *remoteManager) applyStatus(ctx context.Context, srv *tsnet.Server, lc *local.Client, st *ipnstate.Status, loginRequested *bool) {
	switch st.BackendState {
	case "Running":
		var ip4 string
		for _, a := range st.TailscaleIPs {
			if a.Is4() {
				ip4 = a.String()
				break
			}
		}
		var dns, acct string
		if st.Self != nil {
			dns = strings.TrimSuffix(st.Self.DNSName, ".")
			if u, ok := st.User[st.Self.UserID]; ok {
				acct = u.LoginName
			}
		}
		rm.ensureListener(srv)
		rm.setView(RemoteView{
			State:   "connected",
			IP:      ip4,
			DNSName: dns,
			Account: acct,
		})
	case "NeedsLogin", "Stopped":
		authURL := st.AuthURL
		rm.mu.Lock()
		if authURL == "" {
			authURL = rm.view.AuthURL
		}
		rm.mu.Unlock()
		if authURL == "" && !*loginRequested {
			*loginRequested = true
			go func() { _ = lc.StartLoginInteractive(ctx) }()
		}
		if authURL != "" {
			rm.setView(RemoteView{State: "needs_login", AuthURL: authURL})
		} else {
			rm.setView(RemoteView{State: "starting"})
		}
	case "NeedsMachineAuth":
		rm.setView(RemoteView{State: "error", Error: "Este equipo requiere aprobación en tu panel de Tailscale."})
	default:
		rm.mu.Lock()
		cur := rm.view.State
		rm.mu.Unlock()
		if cur == "off" || cur == "starting" {
			rm.setView(RemoteView{State: "starting"})
		}
	}
}

func (rm *remoteManager) ensureListener(srv *tsnet.Server) {
	rm.mu.Lock()
	if rm.listening || rm.srv != srv {
		rm.mu.Unlock()
		return
	}
	rm.listening = true
	rm.mu.Unlock()

	ln, err := srv.Listen("tcp", ":"+strconv.Itoa(defaultPeerPort))
	if err != nil {
		log.Printf("[remoto] no pude abrir listener HTTPS remoto: %v", err)
		rm.mu.Lock()
		rm.listening = false
		rm.mu.Unlock()
		return
	}
	httpSrv := &http.Server{
		Handler:           rm.app.peerHandler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
		TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	rm.mu.Lock()
	rm.httpSrv = httpSrv
	rm.mu.Unlock()
	go func() {
		_ = httpSrv.Serve(tls.NewListener(ln, rm.app.peerTLSConfig()))
	}()
	log.Printf("[remoto] escuchando Pásalo por Internet en puerto %d", defaultPeerPort)
}

func (rm *remoteManager) stop() {
	rm.mu.Lock()
	cancel := rm.cancel
	httpSrv := rm.httpSrv
	srv := rm.srv
	rm.cancel = nil
	rm.httpSrv = nil
	rm.srv = nil
	rm.lc = nil
	rm.listening = false
	rm.view = RemoteView{State: "off"}
	rm.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if httpSrv != nil {
		_ = httpSrv.Close()
	}
	if srv != nil {
		_ = srv.Close()
	}
	rm.app.touch()
}

func (rm *remoteManager) logout() {
	rm.mu.Lock()
	lc := rm.lc
	rm.mu.Unlock()
	if lc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = lc.Logout(ctx)
		cancel()
	}
	rm.stop()
	_ = os.RemoveAll(filepath.Join(rm.app.dataDir, "remote"))
}

// scanPeers consulta los equipos en línea de la red remota y descubre cuáles
// tienen Pásalo abierto en modo Recibir (sin necesidad de escribir IP).
func (rm *remoteManager) scanPeers() {
	rm.mu.Lock()
	if rm.view.State != "connected" || rm.lc == nil || rm.srv == nil || rm.scanning || time.Since(rm.lastScan) < 3*time.Second {
		rm.mu.Unlock()
		return
	}
	rm.scanning = true
	rm.lastScan = time.Now()
	lc := rm.lc
	rm.mu.Unlock()

	go func() {
		defer func() {
			rm.mu.Lock()
			rm.scanning = false
			rm.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		st, err := lc.Status(ctx)
		if err != nil || st == nil {
			return
		}
		rm.app.mu.Lock()
		selfID := rm.app.cfg.DeviceID
		rm.app.mu.Unlock()

		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for _, peer := range st.Peer {
			if peer == nil || !peer.Online {
				continue
			}
			var ip4 string
			for _, a := range peer.TailscaleIPs {
				if a.Is4() {
					ip4 = a.String()
					break
				}
			}
			if ip4 == "" {
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(ip string) {
				defer wg.Done()
				defer func() { <-sem }()
				pr, err := rm.probeRemotePeer(ip, defaultPeerPort)
				if err != nil || pr.info.ID == "" || pr.info.ID == selfID {
					return
				}
				if pr.info.Receiving {
					rm.app.seenDevice(&Device{
						ID:     pr.info.ID,
						Name:   cleanName(pr.info.Name),
						OS:     pr.info.OS,
						Addr:   ip,
						Port:   pr.port,
						FP:     pr.fp,
						Remote: true,
					})
				} else {
					// Si dejó de recibir en remoto (y no está en LAN), quitarlo
					rm.app.forgetRemoteDevice(pr.info.ID)
				}
			}(ip4)
		}
		wg.Wait()
	}()
}

func (rm *remoteManager) probeRemotePeer(host string, port int) (*probeResult, error) {
	if port == 0 {
		port = defaultPeerPort
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
	defer cancel()
	var fp string
	cl := newPeerClientWithDialer(func(got string) error { fp = got; return nil }, rm.dialContext)
	defer cl.CloseIdleConnections()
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
	return &probeResult{info: info, port: port, fp: fp}, nil
}

func (a *App) forgetRemoteDevice(id string) {
	a.mu.Lock()
	if d, ok := a.devices[id]; ok && d.Remote {
		delete(a.devices, id)
		a.mu.Unlock()
		a.touch()
		return
	}
	a.mu.Unlock()
}
