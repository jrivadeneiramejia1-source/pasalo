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
	"github.com/pion/webrtc/v4"
)

// CodeView expone el estado del modo "Código P2P directo" (WebRTC sin cuentas).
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
	Nonce string                    `json:"n"`
	SDP   webrtc.SessionDescription `json:"s"`
}

type p2pOutbound struct {
	code   string
	pc     *webrtc.PeerConnection
	sess   *yamux.Session
	devID  string
	cancel context.CancelFunc
}

type p2pInbound struct {
	pc      *webrtc.PeerConnection
	sess    *yamux.Session
	httpSrv *http.Server
}

type codeManager struct {
	mu         sync.Mutex
	app        *App
	sig        signalTransport
	iceServers []webrtc.ICEServer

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
	se.SetSCTPMaxReceiveBufferSize(4 << 20)
	se.SetICETimeouts(12*time.Second, 25*time.Second, 2*time.Second)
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
		if json.Unmarshal(plain, &env) != nil || env.Nonce == "" || env.SDP.Type != webrtc.SDPTypeOffer {
			return
		}
		seenMu.Lock()
		if seenNonces[env.Nonce] {
			seenMu.Unlock()
			return
		}
		seenNonces[env.Nonce] = true
		seenMu.Unlock()

		go cm.acceptOffer(ctx, roomID, key, env)
	})
}

func (cm *codeManager) acceptOffer(ctx context.Context, roomID string, key [32]byte, env signalEnvelope) {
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

	if err := pc.SetRemoteDescription(env.SDP); err != nil {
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
	rawEnv, _ := json.Marshal(signalEnvelope{Nonce: env.Nonce, SDP: *localDesc})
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

// establishOutbound abre una sesión WebRTC + yamux hacia un receptor con el código indicado.
func (cm *codeManager) establishOutbound(ctx context.Context, rawCode string) (*p2pOutbound, error) {
	code := normalizeShareCode(rawCode)
	if code == "" {
		return nil, errors.New("escribe el código que aparece en la pantalla Recibir del otro equipo")
	}
	roomID, key := deriveCodeKeys(code)
	nonce := randomID(6)

	api := cm.newWebRTCAPI()
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: cm.iceServers})
	if err != nil {
		return nil, fmt.Errorf("no pude iniciar la conexión P2P: %w", err)
	}
	cleanupPC := func() { _ = pc.Close() }

	dc, err := pc.CreateDataChannel("pasalo-mux", nil)
	if err != nil {
		cleanupPC()
		return nil, err
	}

	openCh := make(chan datachannel.ReadWriteCloser, 1)
	openErr := make(chan error, 1)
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

	iceFailed := make(chan struct{}, 1)
	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		if state == webrtc.ICEConnectionStateFailed {
			select {
			case iceFailed <- struct{}{}:
			default:
			}
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		cleanupPC()
		return nil, err
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		cleanupPC()
		return nil, err
	}
	select {
	case <-gatherDone:
	case <-time.After(3500 * time.Millisecond):
	case <-ctx.Done():
		cleanupPC()
		return nil, ctx.Err()
	}

	localDesc := pc.LocalDescription()
	if localDesc == nil {
		cleanupPC()
		return nil, errors.New("no pude preparar la oferta P2P")
	}
	rawEnv, _ := json.Marshal(signalEnvelope{Nonce: nonce, SDP: *localDesc})
	sealed, err := sealSignal(key, rawEnv)
	if err != nil {
		cleanupPC()
		return nil, err
	}

	// Suscribirse a la respuesta ANTES de publicar la oferta para evitar carreras.
	ansCtx, ansCancel := context.WithCancel(ctx)
	defer ansCancel()
	ansCh := make(chan webrtc.SessionDescription, 1)
	go func() {
		_ = cm.sig.subscribe(ansCtx, roomID+"-ans-"+nonce, 30*time.Second, func(payload string) {
			plain, oerr := openSignal(key, payload)
			if oerr != nil {
				return
			}
			var got signalEnvelope
			if json.Unmarshal(plain, &got) != nil || got.Nonce != nonce || got.SDP.Type != webrtc.SDPTypeAnswer {
				return
			}
			select {
			case ansCh <- got.SDP:
				ansCancel()
			default:
			}
		})
	}()

	// Pequeña espera para asegurar que la suscripción de respuesta esté abierta (para ntfy SSE).
	select {
	case <-time.After(200 * time.Millisecond):
	case <-ctx.Done():
		cleanupPC()
		return nil, ctx.Err()
	}

	if err := cm.sig.publish(ctx, roomID+"-req", sealed); err != nil {
		cleanupPC()
		return nil, fmt.Errorf("no pude contactar el servicio de códigos (revisa tu conexión a Internet): %v", err)
	}

	// Esperar respuesta del receptor (hasta 14s).
	var answer webrtc.SessionDescription
	select {
	case answer = <-ansCh:
	case <-time.After(14 * time.Second):
		cleanupPC()
		return nil, fmt.Errorf("no respondió ningún equipo con el código «%s». Revisa que esté bien escrito y que la otra persona tenga abierta la pantalla Recibir", code)
	case <-ctx.Done():
		cleanupPC()
		return nil, ctx.Err()
	}

	if err := pc.SetRemoteDescription(answer); err != nil {
		cleanupPC()
		return nil, fmt.Errorf("no pude completar el saludo con el otro equipo: %v", err)
	}

	// Esperar a que el túnel P2P directo (ICE + DTLS + DataChannel) quede abierto (hasta 14s).
	var raw datachannel.ReadWriteCloser
	select {
	case raw = <-openCh:
	case derr := <-openErr:
		cleanupPC()
		return nil, derr
	case <-iceFailed:
		cleanupPC()
		return nil, errors.New("encontré el otro equipo, pero ambas redes bloquearon la conexión P2P directa (NAT estricto / doble datos móviles). Intenta que al menos uno use Wi-Fi normal o usa «Mis equipos» en Ajustes")
	case <-time.After(14 * time.Second):
		cleanupPC()
		return nil, errors.New("encontré el otro equipo pero no se pudo abrir el túnel P2P directo (NAT o firewall estricto). Si ambos están con datos móviles, intenta con Wi-Fi normal o usa «Mis equipos» en Ajustes")
	case <-ctx.Done():
		cleanupPC()
		return nil, ctx.Err()
	}

	conn := newDCConn(raw, "p2p-send", "p2p-recv")
	sess, err := yamux.Client(conn, p2pYamuxConfig())
	if err != nil {
		_ = conn.Close()
		cleanupPC()
		return nil, err
	}

	monCtx, monCancel := context.WithCancel(context.Background())
	ob := &p2pOutbound{
		code:   code,
		pc:     pc,
		sess:   sess,
		cancel: monCancel,
	}

	cm.mu.Lock()
	old := cm.outbounds[code]
	cm.outbounds[code] = ob
	cm.mu.Unlock()
	if old != nil {
		cm.closeOutbound(old)
	}

	// Mantener visible el dispositivo mientras la sesión yamux siga viva.
	go cm.monitorOutbound(monCtx, ob)
	return ob, nil
}

func (cm *codeManager) monitorOutbound(ctx context.Context, ob *p2pOutbound) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ob.sess.CloseChan():
			return
		case <-tick.C:
			if ob.sess.IsClosed() {
				return
			}
			cm.mu.Lock()
			devID := ob.devID
			cm.mu.Unlock()
			if devID != "" {
				cm.app.mu.Lock()
				if d, ok := cm.app.devices[devID]; ok && d.P2PCode == ob.code {
					d.LastSeen = time.Now()
				}
				cm.app.mu.Unlock()
			}
		}
	}
}

// dialContextFor devuelve un DialContext que abre streams sobre el túnel WebRTC+yamux
// asociado al código; si el túnel se cayó (p. ej. corte de Wi-Fi en un envío de 2 TB),
// intenta renegociar automáticamente sobre el mismo código.
func (cm *codeManager) dialContextFor(code string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	norm := normalizeShareCode(code)
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		cm.mu.Lock()
		ob := cm.outbounds[norm]
		cm.mu.Unlock()
		if ob != nil && ob.sess != nil && !ob.sess.IsClosed() {
			if st, err := ob.sess.OpenStream(); err == nil {
				return st, nil
			}
		}
		// Reconectar bajo lock para no abrir múltiples ofertas simultáneas desde los 4 workers.
		cm.dialMu.Lock()
		defer cm.dialMu.Unlock()
		cm.mu.Lock()
		ob = cm.outbounds[norm]
		cm.mu.Unlock()
		if ob != nil && ob.sess != nil && !ob.sess.IsClosed() {
			if st, err := ob.sess.OpenStream(); err == nil {
				return st, nil
			}
		}
		var err error
		ob, err = cm.establishOutbound(ctx, norm)
		if err != nil {
			return nil, err
		}
		return ob.sess.OpenStream()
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
	cl := newPeerClientWithDialer(func(got string) error { fp = got; return nil }, a.p2p.dialContextFor(code))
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
	}
	a.seenDevice(dev)
	return dev, nil
}
