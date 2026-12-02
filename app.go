package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultPeerPort = 47625
	defaultDiscPort = 47625
	deviceTTL       = 7 * time.Second
	maxHistory      = 30
)

// App concentra todo el estado del programa. La interfaz lo recibe completo
// (snapshot) cada vez que algo cambia.
type App struct {
	mu      sync.Mutex
	dataDir string
	cfg     Config

	cert     tls.Certificate
	fp       string
	peerPort int
	discPort int

	selection []*FileItem
	receiving bool
	scanning  bool
	devices   map[string]*Device
	manual    map[string]bool // direcciones escritas a mano (se siguen consultando)
	incoming         []*Incoming
	transfers        []*Transfer
	notes            []QuickNote
	sessions         map[string]*recvSession
	canceledSessions map[string]time.Time
	reservedDirs     map[string]bool

	openSeq  int
	openMode string

	subMu       sync.Mutex
	subs        map[chan struct{}]struct{}
	lastTouchNS atomic.Int64

	nudge    chan struct{}
	disc     *Discovery
	remote   *remoteManager
	p2p      *codeManager
	webShare *webShareManager
	win      Window

	integration Integration

	cacheMu       sync.Mutex
	cacheAt       time.Time
	cacheDest     []FolderOption
	cacheIPs      []string
	cacheIPInfos  []localIPInfo
	cacheDestFree uint64
	cacheFreeDir  string

	rateMu        sync.Mutex
	rateNext      time.Time
	maxSpeedBytes atomic.Int64
}

func (a *App) window() Window {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.win
}

// Window es lo que la app necesita de la ventana (solo Windows tiene una real).
type Window interface {
	Focus()
	Attention()
	Handle() uintptr
}

type noWindow struct{}

func (noWindow) Focus()          {}
func (noWindow) Attention()      {}
func (noWindow) Handle() uintptr { return 0 }

type FileItem struct {
	ID      string      `json:"id"`
	Path    string      `json:"path"`
	Name    string      `json:"name"`
	IsDir   bool        `json:"isDir"`
	Size    int64       `json:"size"`
	Count   int         `json:"count"`
	Ready   bool        `json:"ready"`
	removed atomic.Bool
}

type Device struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	OS        string    `json:"os"`
	Addr      string    `json:"addr"`
	Port      int       `json:"port"`
	FP        string    `json:"-"`
	Manual    bool      `json:"manual"`
	Remote    bool      `json:"remote,omitempty"`
	P2PCode   string    `json:"p2pCode,omitempty"`
	Route     string    `json:"route,omitempty"`
	RouteWarn bool      `json:"routeWarn,omitempty"`
	LastSeen  time.Time `json:"-"`
}

type Incoming struct {
	ID       string    `json:"id"`
	From     string    `json:"from"`
	Addr     string    `json:"addr"`
	Count    int       `json:"count"`
	Total    int64     `json:"total"`
	Names    []string  `json:"names"`
	FP       string    `json:"-"`
	CanTrust bool      `json:"canTrust,omitempty"`
	Created  time.Time `json:"-"`
	decision chan bool
}

type Transfer struct {
	ID         string
	Dir        string // "send" | "recv"
	Peer       string
	DeviceID   string
	Status     string // preparing | waiting | active | reconnecting | paused | done | error | canceled | rejected
	Err        string
	Route      string
	RouteWarn  bool
	Total      int64
	Files      int
	Current    string
	Dest       string
	Reveal     string // ruta para "Abrir carpeta"
	Started    time.Time
	Ended      time.Time
	done       atomic.Int64
	filesDone  atomic.Int32
	cancel     func()
	cancelHook func()
	canceled   atomic.Bool
	paused     atomic.Bool
	items      []*FileItem
	peerDev    Device

	sampleT   time.Time
	sampleB   int64
	speed     float64
	speedHist []float64
}

type TransferView struct {
	ID           string    `json:"id"`
	Dir          string    `json:"dir"`
	Peer         string    `json:"peer"`
	DeviceID     string    `json:"deviceId,omitempty"`
	Status       string    `json:"status"`
	Err          string    `json:"err,omitempty"`
	Route        string    `json:"route,omitempty"`
	RouteWarn    bool      `json:"routeWarn,omitempty"`
	Total        int64     `json:"total"`
	Done         int64     `json:"done"`
	Files        int       `json:"files"`
	FilesDone    int       `json:"filesDone"`
	Current      string    `json:"current,omitempty"`
	Speed        float64   `json:"speed"`
	SpeedHistory []float64 `json:"speedHistory,omitempty"`
	ETA          int       `json:"eta"`
	Started      int64     `json:"started"`
	Ended        int64     `json:"ended"`
	Dest         string    `json:"dest,omitempty"`
	CanReveal    bool      `json:"canReveal"`
	CanResume    bool      `json:"canResume,omitempty"`
}

type State struct {
	Version      string          `json:"version"`
	OS           string          `json:"os"`
	Device       DeviceView      `json:"device"`
	Selection    []*FileItem     `json:"selection"`
	Receiving    bool            `json:"receiving"`
	Dest         string          `json:"dest"`
	DestFree     uint64          `json:"destFree,omitempty"`
	DestOptions  []FolderOption  `json:"destOptions"`
	AskConfirm   bool            `json:"askConfirm"`
	MaxSpeedMBps int             `json:"maxSpeedMBps"`
	MuteSound    bool            `json:"muteSound"`
	TrustedPeers []TrustedPeer   `json:"trustedPeers"`
	Devices      []*Device       `json:"devices"`
	Incoming     []*Incoming     `json:"incoming"`
	Transfers    []TransferView  `json:"transfers"`
	Notes        []QuickNote     `json:"notes"`
	Integration  IntegrationView `json:"integration"`
	Remote       RemoteView      `json:"remote"`
	Code         CodeView        `json:"code"`
	WebShare     WebShareView    `json:"webShare"`
	OpenSeq      int             `json:"openSeq"`
	OpenMode     string          `json:"openMode"`
	DiscoveryOK  bool            `json:"discoveryOk"`
	DataDir      string          `json:"dataDir"`
}

type DeviceView struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	IPs  []string `json:"ips"`
	Port int      `json:"port"`
}

func (f *FileItem) clone() *FileItem {
	return &FileItem{
		ID: f.ID, Path: f.Path, Name: f.Name, IsDir: f.IsDir,
		Size: f.Size, Count: f.Count, Ready: f.Ready,
	}
}

func newApp(dataDir string) *App {
	a := &App{
		dataDir:          dataDir,
		cfg:              loadConfig(dataDir),
		devices:          map[string]*Device{},
		manual:           map[string]bool{},
		transfers:        loadHistory(dataDir),
		sessions:         map[string]*recvSession{},
		canceledSessions: map[string]time.Time{},
		reservedDirs:     map[string]bool{},
		subs:             map[chan struct{}]struct{}{},
		nudge:            make(chan struct{}, 1),
		win:              noWindow{},
	}
	if a.cfg.MaxSpeedMBps > 0 {
		a.maxSpeedBytes.Store(int64(a.cfg.MaxSpeedMBps) << 20)
	}
	a.remote = newRemoteManager(a)
	a.p2p = newCodeManager(a)
	a.webShare = newWebShareManager(a)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Printf("no pude crear %s: %v", dataDir, err)
	}
	_ = saveConfig(dataDir, a.cfg)
	go a.pruneOldResumes()
	go pruneDropStaging()
	return a
}

// ---------------------------------------------------------------- avisos a la UI

func (a *App) touch() {
	a.subMu.Lock()
	for ch := range a.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	a.subMu.Unlock()
}

// touchProgress notifica cambios de progreso de transferencia como máximo cada 80 ms,
// evitando contención en subMu cuando varios hilos leen/escriben a alta velocidad.
func (a *App) touchProgress() {
	now := time.Now().UnixNano()
	prev := a.lastTouchNS.Load()
	if now-prev < int64(80*time.Millisecond) {
		return
	}
	if a.lastTouchNS.CompareAndSwap(prev, now) {
		a.touch()
	}
}

func (a *App) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	a.subMu.Lock()
	a.subs[ch] = struct{}{}
	a.subMu.Unlock()
	return ch, func() {
		a.subMu.Lock()
		delete(a.subs, ch)
		a.subMu.Unlock()
	}
}

func (a *App) subscriberCount() int {
	a.subMu.Lock()
	defer a.subMu.Unlock()
	return len(a.subs)
}

// ---------------------------------------------------------------- instantánea

type localIPInfo struct {
	IP   string
	Name string
	Rank int
}

// defaultOutboundIP consulta la tabla de rutas del sistema (sin enviar paquetes)
// para identificar la IP local que realmente sale al router/Wi-Fi activo.
func defaultOutboundIP() string {
	conn, err := net.DialTimeout("udp4", "1.1.1.1:80", 300*time.Millisecond)
	if err != nil {
		return ""
	}
	defer conn.Close()
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil {
		if ip4 := ua.IP.To4(); ip4 != nil {
			return ip4.String()
		}
	}
	return ""
}

// ipRank ordena las direcciones: primero las de redes domésticas/de oficina,
// al final las de adaptadores virtuales (WSL, Hyper-V, Docker, VirtualBox, VPN, bridge...).
func ipRank(ip net.IP, ifaceName string) int {
	low := strings.ToLower(ifaceName)
	for _, v := range []string{
		"vethernet", "vmware", "vmnet", "virtualbox", "vbox", "hyper-v",
		"docker", "wsl", "vpn", "tap", "tun", "utun", "bridge", "virbr",
		"awdl", "llw", "zerotier", "tailscale", "hamachi", "nordlynx", "wg",
	} {
		if strings.Contains(low, v) {
			return 4
		}
	}
	// Subredes típicas de VirtualBox (192.168.56.x), macOS VM bridge (192.168.64.x) y Hotspot/ICS (192.168.137.x)
	if ip[0] == 192 && ip[1] == 168 && (ip[2] == 56 || ip[2] == 64 || ip[2] == 137) {
		return 3
	}
	// Rango CGNAT usado por Tailscale/VPNs (100.64.0.0/10)
	if ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127 {
		return 3
	}
	switch {
	case ip[0] == 192 && ip[1] == 168:
		return 0
	case ip[0] == 10:
		return 1
	case ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31:
		return 2
	}
	return 3
}

func localIPInfos() []localIPInfo {
	defIP := defaultOutboundIP()
	var found []localIPInfo
	ifs, err := net.Interfaces()
	if err != nil {
		return []localIPInfo{}
	}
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
			if ip == nil || ip.IsLinkLocalUnicast() {
				continue
			}
			rank := ipRank(ip, ifc.Name)
			ipStr := ip.String()
			if ipStr == defIP && rank < 3 {
				rank = -1 // interfaz LAN/Wi-Fi activa según la tabla de rutas
			}
			found = append(found, localIPInfo{IP: ipStr, Name: ifc.Name, Rank: rank})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].Rank < found[j].Rank })
	return found
}

func localIPs() []string {
	infos := localIPInfos()
	out := make([]string, 0, len(infos))
	for _, c := range infos {
		out = append(out, c.IP)
	}
	return out
}

func (a *App) invalidateNetworkCache() {
	a.cacheMu.Lock()
	a.cacheAt = time.Time{}
	a.cacheMu.Unlock()
}

// slowInfo devuelve carpetas rápidas, IPs y espacio libre sin tocar el disco ni la red en cada
// actualización (una carpeta de red caída podría congelar la interfaz).
func (a *App) slowInfo(destDir string) ([]FolderOption, []string, []localIPInfo, uint64) {
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	if a.cacheDest == nil || a.cacheFreeDir != destDir || time.Since(a.cacheAt) > 4*time.Second {
		infos := localIPInfos()
		ips := make([]string, 0, len(infos))
		for _, c := range infos {
			ips = append(ips, c.IP)
		}
		a.cacheDest, a.cacheIPs, a.cacheIPInfos, a.cacheAt = destOptions(), ips, infos, time.Now()
		a.cacheFreeDir = destDir
		if free, err := freeDiskSpace(destDir); err == nil {
			a.cacheDestFree = free
		} else {
			a.cacheDestFree = 0
		}
	}
	return a.cacheDest, a.cacheIPs, a.cacheIPInfos, a.cacheDestFree
}

func (a *App) snapshot() State {
	a.mu.Lock()
	destDir := a.cfg.DestDir
	a.mu.Unlock()
	opts, ips, ipInfos, destFree := a.slowInfo(destDir)
	remoteView := a.remote.snapshot()
	codeView := a.p2p.snapshot()
	webShareView := a.webShare.snapshot(ipInfos, remoteView.IP)

	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()

	st := State{
		Version:      version,
		OS:           runtime.GOOS,
		Receiving:    a.receiving,
		Dest:         a.cfg.DestDir,
		DestFree:     destFree,
		AskConfirm:   a.cfg.AskConfirm,
		MaxSpeedMBps: a.cfg.MaxSpeedMBps,
		MuteSound:    a.cfg.MuteSound,
		OpenSeq:      a.openSeq,
		OpenMode:     a.openMode,
		DiscoveryOK:  a.disc != nil && a.disc.ok,
		DataDir:      a.dataDir,
		Device: DeviceView{
			ID:   a.cfg.DeviceID,
			Name: a.cfg.DeviceName,
			IPs:  ips,
			Port: a.peerPort,
		},
		Selection:    make([]*FileItem, 0, len(a.selection)),
		TrustedPeers: make([]TrustedPeer, 0, len(a.cfg.TrustedPeers)),
		Devices:      []*Device{},
		Incoming:     []*Incoming{},
		Transfers:    []TransferView{},
		Notes:        make([]QuickNote, 0, len(a.notes)),
		Integration:  a.integration.view(),
		Remote:       remoteView,
		Code:         codeView,
		WebShare:     webShareView,
	}
	st.DestOptions = opts
	st.TrustedPeers = append(st.TrustedPeers, a.cfg.TrustedPeers...)
	st.Notes = append(st.Notes, a.notes...)
	for _, it := range a.selection {
		st.Selection = append(st.Selection, it.clone())
	}
	for id, d := range a.devices {
		ttl := deviceTTL
		if d.Remote {
			ttl = remoteDeviceTTL
		}
		if now.Sub(d.LastSeen) > ttl {
			delete(a.devices, id)
			continue
		}
		cp := *d
		st.Devices = append(st.Devices, &cp)
	}
	sort.Slice(st.Devices, func(i, j int) bool {
		return strings.ToLower(st.Devices[i].Name) < strings.ToLower(st.Devices[j].Name)
	})
	for _, in := range a.incoming {
		cp := *in
		st.Incoming = append(st.Incoming, &cp)
	}
	for _, t := range a.transfers {
		st.Transfers = append(st.Transfers, t.view(now))
	}
	return st
}

func (t *Transfer) view(now time.Time) TransferView {
	done := t.done.Load()
	if t.Status == "active" {
		if t.sampleT.IsZero() {
			t.sampleT, t.sampleB = now, done
		} else if dt := now.Sub(t.sampleT); dt >= 400*time.Millisecond {
			inst := float64(done-t.sampleB) / dt.Seconds()
			if inst < 0 {
				inst = 0
			}
			if t.speed == 0 {
				t.speed = inst
			} else {
				t.speed = t.speed*0.6 + inst*0.4
			}
			t.speedHist = append(t.speedHist, t.speed)
			if len(t.speedHist) > 28 {
				t.speedHist = t.speedHist[len(t.speedHist)-28:]
			}
			t.sampleT, t.sampleB = now, done
		}
	} else {
		t.speed = 0
		t.sampleT = time.Time{}
	}
	eta := 0
	if t.speed > 1 && t.Total > done {
		eta = int(float64(t.Total-done) / t.speed)
	}
	var hist []float64
	if len(t.speedHist) > 0 && (t.Status == "active" || t.Status == "reconnecting" || t.Status == "paused") {
		hist = append([]float64(nil), t.speedHist...)
	}
	v := TransferView{
		ID: t.ID, Dir: t.Dir, Peer: t.Peer, DeviceID: t.DeviceID, Status: t.Status, Err: t.Err,
		Route: t.Route, RouteWarn: t.RouteWarn,
		Total: t.Total, Done: done, Files: t.Files, FilesDone: int(t.filesDone.Load()),
		Current: t.Current, Speed: t.speed, SpeedHistory: hist, ETA: eta,
		Started: t.Started.UnixMilli(), Dest: t.Dest,
		CanReveal: t.Reveal != "",
		CanResume: t.Dir == "send" && (t.Status == "paused" || t.Status == "error") && len(t.items) > 0 && (t.DeviceID != "" || t.peerDev.Addr != ""),
	}
	if !t.Ended.IsZero() {
		v.Ended = t.Ended.UnixMilli()
	}
	return v
}

// ---------------------------------------------------------------- selección de archivos

var errEmptySelection = errors.New("elige al menos un archivo o carpeta")

func (a *App) addPaths(paths []string) (added int) {
	for _, p := range paths {
		p = strings.TrimSpace(strings.Trim(p, "\""))
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		st, err := os.Stat(abs)
		if err != nil {
			continue
		}
		a.mu.Lock()
		dup := false
		for _, it := range a.selection {
			if strings.EqualFold(it.Path, abs) {
				dup = true
				break
			}
		}
		if dup {
			a.mu.Unlock()
			continue
		}
		it := &FileItem{ID: randomID(4), Path: abs, Name: filepath.Base(abs), IsDir: st.IsDir()}
		if st.IsDir() {
			it.Name = filepath.Base(abs)
			if it.Name == "." || it.Name == string(filepath.Separator) || it.Name == "" {
				it.Name = abs
			}
		} else {
			it.Size, it.Count, it.Ready = st.Size(), 1, true
		}
		a.selection = append(a.selection, it)
		a.mu.Unlock()
		added++
		if it.IsDir {
			go a.scanDir(it)
		}
	}
	a.touch()
	return added
}

func (a *App) scanDir(it *FileItem) {
	var size int64
	var count int
	_ = filepath.WalkDir(it.Path, func(_ string, d fs.DirEntry, err error) error {
		if it.removed.Load() {
			return filepath.SkipAll
		}
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if !d.IsDir() {
			if info, e := d.Info(); e == nil {
				size += info.Size()
				count++
			}
		}
		return nil
	})
	if it.removed.Load() {
		return
	}
	a.mu.Lock()
	it.Size, it.Count, it.Ready = size, count, true
	a.mu.Unlock()
	a.touch()
}

func (a *App) removeItem(id string) {
	a.mu.Lock()
	out := a.selection[:0]
	for _, it := range a.selection {
		if it.ID != id {
			out = append(out, it)
		} else {
			it.removed.Store(true)
		}
	}
	a.selection = out
	a.mu.Unlock()
	a.touch()
}

func (a *App) clearSelection() {
	a.mu.Lock()
	for _, it := range a.selection {
		it.removed.Store(true)
	}
	a.selection = nil
	a.mu.Unlock()
	a.touch()
}

// openFromOutside se usa cuando otra instancia (clic derecho / Enviar a) manda archivos.
func (a *App) openFromOutside(paths []string) {
	if len(paths) > 0 {
		a.addPaths(paths)
	}
	a.mu.Lock()
	a.openSeq++
	if len(paths) > 0 {
		a.openMode = "send"
	} else {
		a.openMode = ""
	}
	win := a.win
	a.mu.Unlock()
	a.touch()
	win.Focus()
}

// ---------------------------------------------------------------- ajustes

func (a *App) setDeviceName(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = defaultDeviceName()
	}
	if len([]rune(name)) > 40 {
		name = string([]rune(name)[:40])
	}
	a.mu.Lock()
	a.cfg.DeviceName = name
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.broadcastNow()
	a.touch()
}

func (a *App) setAskConfirm(v bool) {
	a.mu.Lock()
	a.cfg.AskConfirm = v
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.touch()
}

func (a *App) setMaxSpeed(mbps int) {
	if mbps < 0 {
		mbps = 0
	}
	if mbps > 1000 {
		mbps = 1000
	}
	a.mu.Lock()
	a.cfg.MaxSpeedMBps = mbps
	cfg := a.cfg
	a.mu.Unlock()
	a.maxSpeedBytes.Store(int64(mbps) << 20)
	_ = saveConfig(a.dataDir, cfg)
	a.touch()
}

func (a *App) setMuteSound(v bool) {
	a.mu.Lock()
	a.cfg.MuteSound = v
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.touch()
}

// throttle limita el ancho de banda agregado entre todos los workers en vivo.
func (a *App) throttle(ctx context.Context, n int) {
	if n <= 0 {
		return
	}
	bps := a.maxSpeedBytes.Load()
	if bps <= 0 {
		return
	}
	dur := time.Duration(int64(n) * int64(time.Second) / bps)
	if dur <= 0 {
		return
	}
	a.rateMu.Lock()
	now := time.Now()
	if a.rateNext.Before(now) {
		a.rateNext = now
	}
	wait := a.rateNext.Sub(now)
	a.rateNext = a.rateNext.Add(dur)
	// Evitar acumulación excesiva si el límite cambia en vivo
	if maxBurst := 500 * time.Millisecond; wait > maxBurst {
		wait = maxBurst
		a.rateNext = now.Add(maxBurst)
	}
	a.rateMu.Unlock()
	if wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
}

func (a *App) setDest(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("esa carpeta no existe")
	}
	if !st.IsDir() {
		return fmt.Errorf("elige una carpeta, no un archivo")
	}
	a.mu.Lock()
	a.cfg.DestDir = path
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.touch()
	return nil
}

func (a *App) setReceiving(v bool) {
	a.mu.Lock()
	changed := a.receiving != v
	a.receiving = v
	a.mu.Unlock()
	if changed {
		if v {
			a.broadcastNow()
			if a.p2p != nil {
				a.p2p.startReceive(false)
			}
		} else {
			a.announceStop()
			if a.p2p != nil {
				a.p2p.stopReceive()
			}
		}
		a.touch()
	}
}

func (a *App) setScanning(v bool) {
	a.mu.Lock()
	a.scanning = v
	a.mu.Unlock()
	if v {
		select {
		case a.nudge <- struct{}{}:
		default:
		}
	}
}

// ---------------------------------------------------------------- historial en memoria

func isRunningStatus(status string) bool {
	return status == "preparing" || status == "waiting" || status == "active" || status == "reconnecting"
}

func (a *App) updateSleepLocked() {
	for _, t := range a.transfers {
		if isRunningStatus(t.Status) {
			setKeepAwake(true)
			return
		}
	}
	setKeepAwake(false)
}

func (a *App) hasActiveTransfer() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.transfers {
		if isRunningStatus(t.Status) {
			return true
		}
	}
	return false
}

func (a *App) addTransferLocked(t *Transfer) {
	a.transfers = append([]*Transfer{t}, a.transfers...)
	if len(a.transfers) > maxHistory {
		a.transfers = a.transfers[:maxHistory]
	}
	a.updateSleepLocked()
}

func (a *App) addTransfer(t *Transfer) {
	a.mu.Lock()
	a.addTransferLocked(t)
	a.mu.Unlock()
	a.touch()
}

func (a *App) findTransfer(id string) *Transfer {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.transfers {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (a *App) setStatus(t *Transfer, status, errMsg string) {
	a.mu.Lock()
	t.Status = status
	t.Err = errMsg
	persist := false
	if !isRunningStatus(status) {
		t.Ended = time.Now()
		persist = status != "paused"
	}
	var snap []*Transfer
	if persist {
		snap = append([]*Transfer(nil), a.transfers...)
	}
	a.updateSleepLocked()
	a.mu.Unlock()
	if persist {
		saveHistory(a.dataDir, snap)
	}
	a.touch()
}

func (a *App) removeTransfer(id string) {
	a.mu.Lock()
	out := a.transfers[:0]
	for _, t := range a.transfers {
		if t.ID == id && !isRunningStatus(t.Status) {
			continue
		}
		out = append(out, t)
	}
	a.transfers = out
	snap := append([]*Transfer(nil), a.transfers...)
	a.updateSleepLocked()
	a.mu.Unlock()
	saveHistory(a.dataDir, snap)
	a.touch()
}

func (a *App) clearFinishedTransfers() {
	a.mu.Lock()
	out := a.transfers[:0]
	for _, t := range a.transfers {
		if isRunningStatus(t.Status) || t.Status == "paused" {
			out = append(out, t)
		}
	}
	a.transfers = out
	snap := append([]*Transfer(nil), a.transfers...)
	a.updateSleepLocked()
	a.mu.Unlock()
	saveHistory(a.dataDir, snap)
	a.touch()
}

func (a *App) isTrustedPeer(fp string) bool {
	fp = strings.ToLower(strings.TrimSpace(fp))
	if fp == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, tp := range a.cfg.TrustedPeers {
		if strings.EqualFold(tp.FP, fp) {
			return true
		}
	}
	return false
}

func (a *App) addTrustedPeer(fp, name string) {
	fp = strings.ToLower(strings.TrimSpace(fp))
	if fp == "" {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Equipo de confianza"
	}
	a.mu.Lock()
	updated := false
	for i := range a.cfg.TrustedPeers {
		if strings.EqualFold(a.cfg.TrustedPeers[i].FP, fp) {
			a.cfg.TrustedPeers[i].Name = name
			updated = true
			break
		}
	}
	if !updated {
		a.cfg.TrustedPeers = append(a.cfg.TrustedPeers, TrustedPeer{
			FP:      fp,
			Name:    name,
			AddedAt: time.Now().UnixMilli(),
		})
	}
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.touch()
}

func (a *App) removeTrustedPeer(fp string) {
	fp = strings.ToLower(strings.TrimSpace(fp))
	if fp == "" {
		return
	}
	a.mu.Lock()
	out := a.cfg.TrustedPeers[:0]
	for _, tp := range a.cfg.TrustedPeers {
		if !strings.EqualFold(tp.FP, fp) {
			out = append(out, tp)
		}
	}
	a.cfg.TrustedPeers = out
	cfg := a.cfg
	a.mu.Unlock()
	_ = saveConfig(a.dataDir, cfg)
	a.touch()
}

func (a *App) hasActiveSendLocked() bool {
	for _, t := range a.transfers {
		if t.Dir == "send" && isRunningStatus(t.Status) {
			return true
		}
	}
	return false
}

func (a *App) hasActiveSend() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hasActiveSendLocked()
}
