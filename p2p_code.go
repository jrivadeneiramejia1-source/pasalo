package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/pion/datachannel"
	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/webrtc/v4"
)

// CodeView expone el estado del modo "Código P2P directo" (QUIC HTTP/3 + respaldo WebRTC sin cuentas).
type CodeView struct {
	Code  string `json:"code,omitempty"`
	Ready bool   `json:"ready"`
	Peers int    `json:"peers,omitempty"`
	Error string `json:"error,omitempty"`
}

// Palabras cortas, fáciles de dictar por voz o WhatsApp (sin tildes ni ambigüedad).
var codeWords = []string{
	"sol", "mar", "rio", "luz", "pan", "sal", "ola", "ave",
	"oso", "pez", "oro", "red", "sur", "voz", "dia", "mes",
	"flor", "luna", "nube", "casa", "gato", "lobo", "faro", "pino",
	"rosa", "cafe", "azul", "rojo", "miel", "lago", "isla", "ruta",
	"tren", "nave", "vela", "arco", "rayo", "agua", "aire", "alma",
	"arte", "base", "beso", "boca", "bota", "cabo", "caja", "cama",
	"capa", "cara", "cero", "cima", "cine", "coco", "codo", "cola",
	"copa", "cosa", "cruz", "cubo", "dado", "dama", "dato", "dedo",
	"duna", "ecos", "fama", "fase", "fiel", "fila", "fino", "foco",
	"foto", "frio", "gala", "gema", "giro", "gota", "guia", "hada",
	"hilo", "hoja", "hora", "humo", "idea", "iman", "jade", "jefe",
	"joya", "jugo", "kilo", "lado", "lana", "lazo", "leon", "lima",
	"lino", "lira", "loma", "lote", "lupa", "mago", "maiz", "mapa",
	"mesa", "meta", "mina", "mira", "moda", "modo", "mono", "mora",
	"moto", "muro", "nido", "nota", "nudo", "obra", "ocho", "odio",
	"ojos", "olmo", "onda", "orbe", "palo", "pato", "pavo", "pera",
}

var shareCodePattern = regexp.MustCompile(`^\d{3}-[a-z]{2,12}-[a-z]{2,12}$`)

func generateShareCode() string {
	n := randInt(900) + 100 // 100..999
	w1 := codeWords[randInt(len(codeWords))]
	w2 := codeWords[randInt(len(codeWords))]
	if w2 == w1 {
		w2 = codeWords[(randInt(len(codeWords)-1)+1)%len(codeWords)]
	}
	return fmt.Sprintf("%03d-%s-%s", n, w1, w2)
}

func randInt(max int) int {
	if max <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func normalizeShareCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(strings.Trim(s, `"'`)))
	for _, pref := range []string{"código:", "codigo:", "pasalo:", "pásalo:", "code:"} {
		if strings.HasPrefix(s, pref) {
			s = strings.TrimSpace(s[len(pref):])
		}
	}
	repl := strings.NewReplacer(
		"á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
		" ", "-", "_", "-", ".", "-", "/", "-",
	)
	s = repl.Replace(s)
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	return strings.Trim(s, "-")
}

func looksLikeShareCode(s string) bool {
	return shareCodePattern.MatchString(normalizeShareCode(s))
}

func deriveCodeKeys(code string) (roomID string, key [32]byte) {
	norm := normalizeShareCode(code)
	rh := sha256.Sum256([]byte("pasalo-p2p-room-v1:" + norm))
	roomID = "psl-" + hex.EncodeToString(rh[:12])
	key = sha256.Sum256([]byte("pasalo-p2p-key-v1:" + norm))
	return roomID, key
}

// sealSignal comprime con gzip y cifra con AES-256-GCM para que el servidor de
// señalización nunca vea IPs, nombres ni datos de sesión.
func sealSignal(key [32]byte, plain []byte) (string, error) {
	var gzBuf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := gz.Write(plain); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, gzBuf.Bytes(), nil)
	return base64.RawURLEncoding.EncodeToString(ct), nil
}

func openSignal(key [32]byte, token string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns+gcm.Overhead() {
		return nil, errors.New("mensaje demasiado corto")
	}
	gzBytes, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return nil, err
	}
	gr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	return io.ReadAll(io.LimitReader(gr, 64<<10))
}

// ---------------------------------------------------------------- señalización (ntfy.sh por defecto, intercambiable en pruebas)

type signalTransport interface {
	publish(ctx context.Context, topic, payload string) error
	subscribe(ctx context.Context, topic string, since time.Duration, onMsg func(payload string)) error
}

type ntfySignal struct {
	baseURL string
	client  *http.Client
}

func newNtfySignal(base string) *ntfySignal {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		base = "https://ntfy.sh"
	}
	return &ntfySignal{
		baseURL: base,
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				TLSHandshakeTimeout: 10 * time.Second,
				IdleConnTimeout:     60 * time.Second,
			},
		},
	}
}

func (n *ntfySignal) publish(ctx context.Context, topic, payload string) error {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, "POST", n.baseURL+"/"+topic, strings.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("Cache", "yes")
	resp, err := n.client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("servidor de señalización respondió %d", resp.StatusCode)
	}
	return nil
}

func (n *ntfySignal) subscribe(ctx context.Context, topic string, since time.Duration, onMsg func(payload string)) error {
	seen := map[string]bool{}
	backoff := 400 * time.Millisecond
	sinceArg := fmt.Sprintf("%ds", maxInt(int(since.Seconds()), 10))
	first := true
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		u := fmt.Sprintf("%s/%s/json?since=%s", n.baseURL, topic, sinceArg)
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return err
		}
		resp, err := n.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if first {
				first = false
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
			if backoff < 5*time.Second {
				backoff *= 2
			}
			continue
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
			continue
		}
		backoff = 400 * time.Millisecond
		sinceArg = "15s"
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 16<<10), 128<<10)
		for sc.Scan() {
			var ev struct {
				ID      string `json:"id"`
				Event   string `json:"event"`
				Message string `json:"message"`
			}
			if json.Unmarshal(sc.Bytes(), &ev) != nil {
				continue
			}
			if ev.Event != "message" || ev.Message == "" {
				continue
			}
			if ev.ID != "" {
				if seen[ev.ID] {
					continue
				}
				seen[ev.ID] = true
			}
			onMsg(ev.Message)
		}
		resp.Body.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// ---------------------------------------------------------------- adaptador DataChannel → net.Conn (para yamux)

const dcMaxWrite = 16384 // 16 KiB por mensaje SCTP para máxima compatibilidad

type dcAddr string

func (a dcAddr) Network() string { return "webrtc" }
func (a dcAddr) String() string  { return string(a) }

// dcConn adapta un datachannel.ReadWriteCloser (orientado a mensajes) a un
// net.Conn orientado a flujo de bytes con búfer interno para evitar ErrShortBuffer.
type dcConn struct {
	rwc     datachannel.ReadWriteCloser
	readMu  sync.Mutex
	writeMu sync.Mutex
	buf     []byte
	scratch []byte
	local   dcAddr
	remote  dcAddr
}

func newDCConn(rwc datachannel.ReadWriteCloser, local, remote string) *dcConn {
	return &dcConn{
		rwc:     rwc,
		scratch: make([]byte, 64<<10),
		local:   dcAddr(local),
		remote:  dcAddr(remote),
	}
}

func (c *dcConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		return n, nil
	}
	n, err := c.rwc.Read(c.scratch)
	if n > 0 {
		copied := copy(p, c.scratch[:n])
		if copied < n {
			c.buf = append(c.buf[:0], c.scratch[copied:n]...)
		}
		return copied, nil
	}
	return 0, err
}

func (c *dcConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	total := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > dcMaxWrite {
			chunk = chunk[:dcMaxWrite]
		}
		n, err := c.rwc.Write(chunk)
		total += n
		if err != nil {
			return total, err
		}
		p = p[n:]
	}
	return total, nil
}

func (c *dcConn) Close() error                       { return c.rwc.Close() }
func (c *dcConn) LocalAddr() net.Addr                { return c.local }
func (c *dcConn) RemoteAddr() net.Addr               { return c.remote }
func (c *dcConn) SetDeadline(time.Time) error        { return nil }
func (c *dcConn) SetReadDeadline(time.Time) error    { return nil }
func (c *dcConn) SetWriteDeadline(time.Time) error   { return nil }

func p2pYamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.MaxStreamWindowSize = 2 << 20 // 2 MiB por stream para buen rendimiento en WAN
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 15 * time.Second
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.LogOutput = io.Discard
	return cfg
}

// ---------------------------------------------------------------- gestor de códigos P2P directos

var defaultICEServers = []webrtc.ICEServer{
	{URLs: []string{
		"stun:stun.l.google.com:19302",
		"stun:stun1.l.google.com:19302",
		"stun:stun.cloudflare.com:3478",
		"stun:stun.nextcloud.com:443",
	}},
}

type signalEnvelope struct {
	Nonce string                     `json:"n"`
	Proto string                     `json:"p,omitempty"` // "ice-quic-v1" | "" (WebRTC clásico)
	SDP   *webrtc.SessionDescription `json:"s,omitempty"`
	ICE   *iceQuicSignal             `json:"q,omitempty"`
}

type p2pOutbound struct {
	code   string
	quic   *p2pQuicOutbound       // motor principal v2.6: ICE + QUIC HTTP/3 + RS-FEC adaptativo
	pc     *webrtc.PeerConnection // respaldo compatible con Pásalo <= v2.5.1
	sess   *yamux.Session
	devID  string
	cancel context.CancelFunc
}

func (o *p2pOutbound) isClosed() bool {
	if o == nil {
		return true
	}
	if o.quic != nil {
		return o.quic.isClosed()
	}
	return o.sess == nil || o.sess.IsClosed()
}

func (o *p2pOutbound) routeSummary() string {
	if o == nil {
		return ""
	}
	if o.quic != nil {
		return o.quic.routeSummary()
	}
	if o.sess != nil && !o.sess.IsClosed() {
		return "WebRTC (compatibilidad)"
	}
	return ""
}

type p2pInbound struct {
	quic    *p2pQuicInbound
	pc      *webrtc.PeerConnection
	sess    *yamux.Session
	httpSrv *http.Server
}

type codeManager struct {
	mu          sync.Mutex
	app         *App
	sig         signalTransport
	iceServers  []webrtc.ICEServer
	netFactory         func() transport.Net // opcional en pruebas WAN (vnet)
	disableQuic        bool                 // opcional en pruebas de compatibilidad WebRTC
	skipWebRTCFallback bool                 // opcional en pruebas rápidas solo QUIC

	// Lado receptor (escuchando con código)
	recvCode   string
	recvReady  bool
	recvErr    string
	recvCancel context.CancelFunc
	inbounds   map[*p2pInbound]struct{}

	// Lado emisor (túneles salientes indexados por código normalizado)
	outbounds map[string]*p2pOutbound
	dialMu    sync.Mutex // serializa reconexiones sobre el mismo código
}

func newCodeManager(a *App) *codeManager {
	return &codeManager{
		app:        a,
		sig:        newNtfySignal(envOr("PASALO_SIGNAL_URL", "https://ntfy.sh")),
		iceServers: defaultICEServers,
		inbounds:   map[*p2pInbound]struct{}{},
		outbounds:  map[string]*p2pOutbound{},
	}
}

func (cm *codeManager) newWebRTCAPI() *webrtc.API {
	var se webrtc.SettingEngine
	se.DetachDataChannels()
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetSCTPMaxReceiveBufferSize(8 << 20)
	se.EnableSCTPZeroChecksum(true)
	se.SetICETimeouts(12*time.Second, 25*time.Second, 2*time.Second)
	var customNet transport.Net
	if cm.netFactory != nil {
		customNet = cm.netFactory()
	}
	if tn := newBufferedTransportNet(customNet); tn != nil {
		se.SetNet(tn)
	}
	return webrtc.NewAPI(webrtc.WithSettingEngine(se))
}

func (cm *codeManager) snapshot() CodeView {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return CodeView{
		Code:  cm.recvCode,
		Ready: cm.recvReady,
		Peers: len(cm.inbounds),
		Error: cm.recvErr,
	}
}

// startReceive activa el código de recepción (o conserva el actual si ya existe).
func (cm *codeManager) startReceive(rotate bool) string {
	cm.mu.Lock()
	if !rotate && cm.recvCode != "" && cm.recvCancel != nil {
		code := cm.recvCode
		cm.mu.Unlock()
		return code
	}
	if cm.recvCancel != nil {
		cm.recvCancel()
		cm.recvCancel = nil
	}
	code := cm.recvCode
	if rotate || code == "" {
		code = generateShareCode()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cm.recvCode = code
	cm.recvReady = true
	cm.recvErr = ""
	cm.recvCancel = cancel
	cm.mu.Unlock()
	cm.app.touch()

	go cm.listenOffers(ctx, code)
	return code
}

// stopReceive deja de aceptar nuevas conexiones por código (sin cortar descargas activas).
func (cm *codeManager) stopReceive() {
	cm.mu.Lock()
	cancel := cm.recvCancel
	cm.recvCancel = nil
	cm.recvReady = false
	cm.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	cm.app.touch()
}

// stop cierra todo al salir de la aplicación.
func (cm *codeManager) stop() {
	cm.stopReceive()
	cm.mu.Lock()
	inb := make([]*p2pInbound, 0, len(cm.inbounds))
	for x := range cm.inbounds {
		inb = append(inb, x)
	}
	cm.inbounds = map[*p2pInbound]struct{}{}
	out := make([]*p2pOutbound, 0, len(cm.outbounds))
	for k, x := range cm.outbounds {
		out = append(out, x)
		delete(cm.outbounds, k)
	}
	cm.mu.Unlock()
	for _, x := range inb {
		if x.quic != nil {
			x.quic.close()
		}
		if x.httpSrv != nil {
			_ = x.httpSrv.Close()
		}
		if x.sess != nil {
			_ = x.sess.Close()
		}
		if x.pc != nil {
			_ = x.pc.Close()
		}
	}
	for _, x := range out {
		cm.closeOutbound(x)
	}
}

func (cm *codeManager) closeOutbound(o *p2pOutbound) {
	if o == nil {
		return
	}
	if o.cancel != nil {
		o.cancel()
	}
	if o.quic != nil {
		o.quic.close()
	}
	if o.sess != nil {
		_ = o.sess.Close()
	}
	if o.pc != nil {
		_ = o.pc.Close()
	}
}

func (cm *codeManager) listenOffers(ctx context.Context, code string) {
	roomID, key := deriveCodeKeys(code)
	reqTopic := roomID + "-req"
	var seenMu sync.Mutex
	seenNonces := map[string]bool{}

	_ = cm.sig.subscribe(ctx, reqTopic, 20*time.Second, func(payload string) {
		plain, err := openSignal(key, payload)
		if err != nil {
			return
		}
		var env signalEnvelope
		if json.Unmarshal(plain, &env) != nil || env.Nonce == "" {
			return
		}
		wantQuic := !cm.disableQuic && env.Proto == p2pProtoICEQUIC && env.ICE != nil && env.ICE.Ufrag != ""
		wantWebRTC := env.SDP != nil && env.SDP.Type == webrtc.SDPTypeOffer
		if !wantQuic && !wantWebRTC {
			return
		}
		seenMu.Lock()
		if seenNonces[env.Nonce] {
			seenMu.Unlock()
			return
		}
		seenNonces[env.Nonce] = true
		seenMu.Unlock()

		if wantQuic {
			go cm.acceptQuicOffer(ctx, roomID, key, env)
			return
		}
		go cm.acceptOffer(ctx, roomID, key, env)
	})
}

func (cm *codeManager) acceptOffer(ctx context.Context, roomID string, key [32]byte, env signalEnvelope) {
	if env.SDP == nil {
		return
	}
	api := cm.newWebRTCAPI()
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: cm.iceServers})
	if err != nil {
		log.Printf("[p2p] error creando PeerConnection receptor: %v", err)
		return
	}

	inb := &p2pInbound{pc: pc}
	cleanup := func() {
		cm.mu.Lock()
		_, existed := cm.inbounds[inb]
		delete(cm.inbounds, inb)
		cm.mu.Unlock()
		if inb.httpSrv != nil {
			_ = inb.httpSrv.Close()
		}
		if inb.sess != nil {
			_ = inb.sess.Close()
		}
		_ = pc.Close()
		if existed {
			cm.app.touch()
		}
	}

	connected := make(chan struct{})
	var connOnce sync.Once
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "pasalo-mux" {
			return
		}
		dc.OnOpen(func() {
			raw, derr := dc.Detach()
			if derr != nil {
				cleanup()
				return
			}
			connOnce.Do(func() { close(connected) })
			conn := newDCConn(raw, "p2p-recv", "p2p-send")
			sess, serr := yamux.Server(conn, p2pYamuxConfig())
			if serr != nil {
				_ = conn.Close()
				cleanup()
				return
			}
			httpSrv := &http.Server{
				Handler:           cm.app.peerHandler(),
				ReadHeaderTimeout: 20 * time.Second,
				IdleTimeout:       120 * time.Second,
				TLSNextProto:      map[string]func(*http.Server, *tls.Conn, http.Handler){},
			}
			cm.mu.Lock()
			inb.sess = sess
			inb.httpSrv = httpSrv
			cm.inbounds[inb] = struct{}{}
			cm.mu.Unlock()
			cm.app.touch()

			go func() {
				_ = httpSrv.Serve(tls.NewListener(sess, cm.app.peerTLSConfig()))
				cleanup()
			}()
		})
	})

	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		if state == webrtc.ICEConnectionStateFailed || state == webrtc.ICEConnectionStateClosed {
			cleanup()
		}
	})

	if err := pc.SetRemoteDescription(*env.SDP); err != nil {
		cleanup()
		return
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		cleanup()
		return
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(ans); err != nil {
		cleanup()
		return
	}
	select {
	case <-gatherDone:
	case <-time.After(3500 * time.Millisecond):
	case <-ctx.Done():
		cleanup()
		return
	}

	localDesc := pc.LocalDescription()
	if localDesc == nil {
		cleanup()
		return
	}
	rawEnv, _ := json.Marshal(signalEnvelope{Nonce: env.Nonce, SDP: localDesc})
	sealed, err := sealSignal(key, rawEnv)
	if err != nil {
		cleanup()
		return
	}
	if err := cm.sig.publish(ctx, roomID+"-ans-"+env.Nonce, sealed); err != nil {
		log.Printf("[p2p] error publicando respuesta: %v", err)
		cleanup()
		return
	}

	// Si el canal P2P no se abre en 25s, liberar recursos.
	go func() {
		select {
		case <-connected:
		case <-time.After(25 * time.Second):
			cleanup()
		}
	}()
}

// establishOutbound abre una sesión P2P directa hacia un receptor con el código indicado.
// Envía oferta dual (ICE + QUIC HTTP/3 + RS-FEC como motor principal y SDP WebRTC como
// respaldo transparente para versiones <= v2.5.1), sin retrasos extra de negociación.
func (cm *codeManager) establishOutbound(ctx context.Context, rawCode string) (*p2pOutbound, error) {
	code := normalizeShareCode(rawCode)
	if code == "" {
		return nil, errors.New("escribe el código que aparece en la pantalla Recibir del otro equipo")
	}
	roomID, key := deriveCodeKeys(code)
	nonce := randomID(6)

	var (
		iceAgent *ice.Agent
		qSig     *iceQuicSignal
		pc       *webrtc.PeerConnection
		openCh   = make(chan datachannel.ReadWriteCloser, 1)
		openErr  = make(chan error, 1)
		iceFail  = make(chan struct{}, 1)
		localSDP *webrtc.SessionDescription
	)
	cleanupAll := func() {
		if iceAgent != nil {
			_ = iceAgent.Close()
		}
		if pc != nil {
			_ = pc.Close()
		}
	}

	// Preparar oferta ICE+QUIC y oferta WebRTC en paralelo.
	var prepWG sync.WaitGroup
	var qErr, wErr error
	if !cm.disableQuic {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			ag, err := cm.newICEAgent()
			if err != nil {
				qErr = err
				return
			}
			sig, err := gatherICECandidates(ctx, ag, 2500*time.Millisecond)
			if err != nil {
				_ = ag.Close()
				qErr = err
				return
			}
			iceAgent = ag
			qSig = &sig
		}()
	}

	// Preparar oferta WebRTC de respaldo en paralelo para compatibilidad transparente con <= v2.5.1.
	wantWebRTCFallback := cm.disableQuic || !cm.skipWebRTCFallback
	if wantWebRTCFallback {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			api := cm.newWebRTCAPI()
			p, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: cm.iceServers})
			if err != nil {
				wErr = err
				return
			}
			dc, err := p.CreateDataChannel("pasalo-mux", nil)
			if err != nil {
				_ = p.Close()
				wErr = err
				return
			}
			dc.OnOpen(func() {
				raw, derr := dc.Detach()
				if derr != nil {
					select {
					case openErr <- derr:
					default:
					}
					return
				}
				select {
				case openCh <- raw:
				default:
					_ = raw.Close()
				}
			})
			p.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
				if state == webrtc.ICEConnectionStateFailed {
					select {
					case iceFail <- struct{}{}:
					default:
					}
				}
			})
			offer, err := p.CreateOffer(nil)
			if err != nil {
				_ = p.Close()
				wErr = err
				return
			}
			gatherDone := webrtc.GatheringCompletePromise(p)
			if err := p.SetLocalDescription(offer); err != nil {
				_ = p.Close()
				wErr = err
				return
			}
			select {
			case <-gatherDone:
			case <-time.After(2500 * time.Millisecond):
			case <-ctx.Done():
				_ = p.Close()
				wErr = ctx.Err()
				return
			}
			ld := p.LocalDescription()
			if ld == nil {
				_ = p.Close()
				wErr = errors.New("no pude preparar la oferta P2P")
				return
			}
			pc = p
			localSDP = ld
		}()
	}
	prepWG.Wait()

	if qSig == nil && localSDP == nil {
		cleanupAll()
		if qErr != nil {
			return nil, fmt.Errorf("no pude iniciar la conexión P2P: %w", qErr)
		}
		return nil, fmt.Errorf("no pude iniciar la conexión P2P: %v", wErr)
	}

	env := signalEnvelope{Nonce: nonce, SDP: localSDP}
	if qSig != nil {
		env.Proto = p2pProtoICEQUIC
		env.ICE = qSig
	}
	rawEnv, _ := json.Marshal(env)
	sealed, err := sealSignal(key, rawEnv)
	if err != nil {
		cleanupAll()
		return nil, err
	}

	// Suscribirse a la respuesta ANTES de publicar la oferta para evitar carreras.
	ansCtx, ansCancel := context.WithCancel(ctx)
	defer ansCancel()
	ansCh := make(chan signalEnvelope, 1)
	go func() {
		_ = cm.sig.subscribe(ansCtx, roomID+"-ans-"+nonce, 30*time.Second, func(payload string) {
			plain, oerr := openSignal(key, payload)
			if oerr != nil {
				return
			}
			var got signalEnvelope
			if json.Unmarshal(plain, &got) != nil || got.Nonce != nonce {
				return
			}
			isQuicAns := got.Proto == p2pProtoICEQUIC && got.ICE != nil && got.ICE.Ufrag != ""
			isWebRTCAns := got.SDP != nil && got.SDP.Type == webrtc.SDPTypeAnswer
			if !isQuicAns && !isWebRTCAns {
				return
			}
			select {
			case ansCh <- got:
				ansCancel()
			default:
			}
		})
	}()

	// Pequeña espera para asegurar que la suscripción de respuesta esté abierta (para ntfy SSE).
	select {
	case <-time.After(200 * time.Millisecond):
	case <-ctx.Done():
		cleanupAll()
		return nil, ctx.Err()
	}

	if err := cm.sig.publish(ctx, roomID+"-req", sealed); err != nil {
		cleanupAll()
		return nil, fmt.Errorf("no pude contactar el servicio de códigos (revisa tu conexión a Internet): %v", err)
	}

	// Esperar respuesta del receptor (hasta 14s).
	var answer signalEnvelope
	select {
	case answer = <-ansCh:
	case <-time.After(14 * time.Second):
		cleanupAll()
		return nil, fmt.Errorf("no respondió ningún equipo con el código «%s». Revisa que esté bien escrito y que la otra persona tenga abierta la pantalla Recibir", code)
	case <-ctx.Done():
		cleanupAll()
		return nil, ctx.Err()
	}

	var ob *p2pOutbound
	monCtx, monCancel := context.WithCancel(context.Background())

	if answer.Proto == p2pProtoICEQUIC && answer.ICE != nil && iceAgent != nil {
		// Receptor soporta ICE + QUIC HTTP/3 + RS-FEC: cerrar oferta WebRTC sin usar.
		if pc != nil {
			_ = pc.Close()
			pc = nil
		}
		qo, qderr := dialQuicOutbound(ctx, iceAgent, answer.ICE, cm.app.cert, p2pQuicPoolSize)
		if qderr != nil {
			monCancel()
			_ = iceAgent.Close()
			return nil, qderr
		}
		ob = &p2pOutbound{
			code:   code,
			quic:   qo,
			cancel: monCancel,
		}
	} else {
		// Respaldo WebRTC clásico (receptor Pásalo <= v2.5.1).
		if iceAgent != nil {
			_ = iceAgent.Close()
			iceAgent = nil
		}
		if pc == nil || answer.SDP == nil {
			monCancel()
			if pc != nil {
				_ = pc.Close()
			}
			return nil, errors.New("el otro equipo respondió con un protocolo incompatible")
		}
		if err := pc.SetRemoteDescription(*answer.SDP); err != nil {
			monCancel()
			_ = pc.Close()
			return nil, fmt.Errorf("no pude completar el saludo con el otro equipo: %v", err)
		}
		var raw datachannel.ReadWriteCloser
		select {
		case raw = <-openCh:
		case derr := <-openErr:
			monCancel()
			_ = pc.Close()
			return nil, derr
		case <-iceFail:
			monCancel()
			_ = pc.Close()
			return nil, errors.New("encontré el otro equipo, pero ambas redes bloquearon la conexión P2P directa (NAT estricto / doble datos móviles). Intenta que al menos uno use Wi-Fi normal o usa «Mis equipos» en Ajustes")
		case <-time.After(14 * time.Second):
			monCancel()
			_ = pc.Close()
			return nil, errors.New("encontré el otro equipo pero no se pudo abrir el túnel P2P directo (NAT o firewall estricto). Si ambos están con datos móviles, intenta con Wi-Fi normal o usa «Mis equipos» en Ajustes")
		case <-ctx.Done():
			monCancel()
			_ = pc.Close()
			return nil, ctx.Err()
		}
		conn := newDCConn(raw, "p2p-send", "p2p-recv")
		sess, err := yamux.Client(conn, p2pYamuxConfig())
		if err != nil {
			monCancel()
			_ = conn.Close()
			_ = pc.Close()
			return nil, err
		}
		ob = &p2pOutbound{
			code:   code,
			pc:     pc,
			sess:   sess,
			cancel: monCancel,
		}
	}

	cm.mu.Lock()
	old := cm.outbounds[code]
	cm.outbounds[code] = ob
	cm.mu.Unlock()
	if old != nil {
		cm.closeOutbound(old)
	}

	// Mantener visible el dispositivo y actualizar su ruta/latencia mientras la sesión siga viva.
	go cm.monitorOutbound(monCtx, ob)
	return ob, nil
}

func (cm *codeManager) monitorOutbound(ctx context.Context, ob *p2pOutbound) {
	var closeCh <-chan struct{}
	if ob.quic != nil {
		closeCh = ob.quic.closedCh
	} else if ob.sess != nil {
		closeCh = ob.sess.CloseChan()
	}
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-closeCh:
			return
		case <-tick.C:
			if ob.isClosed() {
				return
			}
			cm.mu.Lock()
			devID := ob.devID
			cm.mu.Unlock()
			route := ob.routeSummary()
			if devID != "" {
				changed := false
				cm.app.mu.Lock()
				if d, ok := cm.app.devices[devID]; ok && d.P2PCode == ob.code {
					d.LastSeen = time.Now()
					if route != "" && d.Route != route {
						d.Route = route
						changed = true
					}
				}
				cm.app.mu.Unlock()
				if changed {
					cm.app.touch()
				}
			}
		}
	}
}

func (cm *codeManager) routeFor(code string) string {
	norm := normalizeShareCode(code)
	cm.mu.Lock()
	ob := cm.outbounds[norm]
	cm.mu.Unlock()
	if ob == nil {
		return ""
	}
	return ob.routeSummary()
}

// p2pRoundTripper enruta peticiones HTTP por el túnel P2P activo (QUIC HTTP/3 + RS-FEC
// o WebRTC+yamux de respaldo) y renegocia automáticamente si el túnel se cae a mitad
// de un envío grande.
type p2pRoundTripper struct {
	cm         *codeManager
	code       string
	verify     func(fp string) error
	clientCert tls.Certificate

	mu          sync.Mutex
	legacyOb    *p2pOutbound
	legacyTrans *http.Transport
}

func (rt *p2pRoundTripper) getOutbound(ctx context.Context) (*p2pOutbound, error) {
	rt.cm.mu.Lock()
	ob := rt.cm.outbounds[rt.code]
	rt.cm.mu.Unlock()
	if ob != nil && !ob.isClosed() {
		return ob, nil
	}
	// Reconectar bajo lock para no abrir múltiples ofertas simultáneas desde los workers.
	rt.cm.dialMu.Lock()
	defer rt.cm.dialMu.Unlock()
	rt.cm.mu.Lock()
	ob = rt.cm.outbounds[rt.code]
	rt.cm.mu.Unlock()
	if ob != nil && !ob.isClosed() {
		return ob, nil
	}
	return rt.cm.establishOutbound(ctx, rt.code)
}

func (rt *p2pRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	ob, err := rt.getOutbound(req.Context())
	if err != nil {
		return nil, err
	}
	if ob.quic != nil {
		if rt.verify != nil {
			if verr := rt.verify(ob.quic.peerFP); verr != nil {
				return nil, verr
			}
		}
		return ob.quic.RoundTrip(req)
	}
	// Respaldo WebRTC + yamux + HTTPS/1.1
	rt.mu.Lock()
	tr := rt.legacyTrans
	if tr == nil || rt.legacyOb != ob {
		if tr != nil {
			tr.CloseIdleConnections()
		}
		curOb := ob
		cl := withClientCert(newPeerClientWithDialer(rt.verify, func(ctx context.Context, _, _ string) (net.Conn, error) {
			if curOb.sess == nil || curOb.sess.IsClosed() {
				return nil, net.ErrClosed
			}
			return curOb.sess.OpenStream()
		}), rt.clientCert)
		tr = cl.Transport.(*http.Transport)
		rt.legacyOb = curOb
		rt.legacyTrans = tr
	}
	rt.mu.Unlock()
	return tr.RoundTrip(req)
}

func (rt *p2pRoundTripper) CloseIdleConnections() {
	rt.mu.Lock()
	tr := rt.legacyTrans
	rt.mu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

func (cm *codeManager) httpClientFor(code string, verify func(fp string) error, clientCert tls.Certificate) *http.Client {
	return &http.Client{
		Transport: &p2pRoundTripper{
			cm:         cm,
			code:       normalizeShareCode(code),
			verify:     verify,
			clientCert: clientCert,
		},
	}
}

// connectByCode conecta con otro Pásalo usando solo su código corto (sin cuentas),
// obtiene su información + huella TLS y lo agrega a la lista de equipos listos para enviar.
func (a *App) connectByCode(rawCode string) (*Device, error) {
	code := normalizeShareCode(rawCode)
	if code == "" {
		return nil, errors.New("escribe el código que aparece en la pantalla Recibir del otro equipo")
	}
	if a.p2p == nil {
		return nil, errors.New("el modo por código no está disponible")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	ob, err := a.p2p.establishOutbound(ctx, code)
	if err != nil {
		return nil, err
	}

	var fp string
	cl := a.p2p.httpClientFor(code, func(got string) error { fp = got; return nil }, a.cert)
	defer cl.CloseIdleConnections()

	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	defer pcancel()
	req, err := http.NewRequestWithContext(pctx, "GET", "https://p2p.pasalo/v1/info", nil)
	if err != nil {
		return nil, err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, fmt.Errorf("se abrió el túnel P2P pero el otro equipo no respondió: %v", err)
	}
	defer resp.Body.Close()
	var info peerInfo
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<16)).Decode(&info); err != nil || info.ID == "" {
		return nil, errors.New("el otro equipo no respondió con datos válidos de Pásalo")
	}
	if info.ID == a.cfg.DeviceID {
		return nil, errors.New("ese código pertenece a este mismo equipo")
	}
	if !info.Receiving {
		return nil, fmt.Errorf("%s ya no está en modo Recibir. Pídele que abra Recibir de nuevo", cleanName(info.Name))
	}

	a.p2p.mu.Lock()
	ob.devID = info.ID
	a.p2p.mu.Unlock()

	dev := &Device{
		ID:      info.ID,
		Name:    cleanName(info.Name),
		OS:      info.OS,
		Addr:    "p2p.pasalo",
		Port:    defaultPeerPort,
		FP:      fp,
		Manual:  true,
		Remote:  true,
		P2PCode: code,
		Route:   ob.routeSummary(),
	}
	a.seenDevice(dev)
	return dev, nil
}
