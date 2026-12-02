package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/stun/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"github.com/pion/webrtc/v4"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

const (
	p2pProtoICEQUIC = "ice-quic-v1"
	p2pQuicPoolSize = 4
)

// iceQuicSignal viaja dentro de signalEnvelope (cifrado con AES-256-GCM) para
// negociar el túnel directo ICE + QUIC HTTP/3 + RS-FEC adaptativo sin cuentas.
type iceQuicSignal struct {
	Ufrag      string   `json:"u"`
	Pwd        string   `json:"p"`
	Candidates []string `json:"c"`
	FEC        bool     `json:"f,omitempty"`
}

// ---------------------------------------------------------------- búferes UDP ampliados (Windows/macOS)

// bufferedTransportNet envuelve transport.Net para ampliar SO_RCVBUF / SO_SNDBUF
// en todos los sockets UDP usados por ICE/WebRTC (en Windows el predeterminado es 64 KiB,
// lo que provoca pérdidas locales de ráfagas en enlaces de alta velocidad).
type bufferedTransportNet struct {
	transport.Net
}

func newBufferedTransportNet(base transport.Net) transport.Net {
	if base == nil {
		sn, err := stdnet.NewNet()
		if err != nil {
			return nil
		}
		base = sn
	}
	return &bufferedTransportNet{Net: base}
}

func tuneUDPBuffers(c transport.UDPConn) {
	if c == nil {
		return
	}
	for _, sz := range []int{7 << 20, 4 << 20, 2 << 20, 1 << 20} {
		if c.SetReadBuffer(sz) == nil {
			break
		}
	}
	for _, sz := range []int{7 << 20, 4 << 20, 2 << 20, 1 << 20} {
		if c.SetWriteBuffer(sz) == nil {
			break
		}
	}
}

func (n *bufferedTransportNet) ListenUDP(network string, locAddr *net.UDPAddr) (transport.UDPConn, error) {
	c, err := n.Net.ListenUDP(network, locAddr)
	if err == nil && c != nil {
		tuneUDPBuffers(c)
	}
	return c, err
}

func (n *bufferedTransportNet) DialUDP(network string, laddr, raddr *net.UDPAddr) (transport.UDPConn, error) {
	c, err := n.Net.DialUDP(network, laddr, raddr)
	if err == nil && c != nil {
		tuneUDPBuffers(c)
	}
	return c, err
}

// ---------------------------------------------------------------- configuración ICE y QUIC

func p2pQuicConfig() *quic.Config {
	return &quic.Config{
		InitialStreamReceiveWindow:     8 << 20,
		MaxStreamReceiveWindow:         16 << 20,
		InitialConnectionReceiveWindow: 16 << 20,
		MaxConnectionReceiveWindow:     32 << 20,
		MaxIncomingStreams:             256,
		KeepAlivePeriod:                8 * time.Second,
		MaxIdleTimeout:                 45 * time.Second,
		InitialPacketSize:              1320,
		DisablePathMTUDiscovery:        true,
	}
}

func (a *App) peerQUICTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{a.cert},
		ClientAuth:   tls.RequestClientCert,
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{http3.NextProtoH3},
	}
}

func iceServerSTUNURIs(servers []webrtc.ICEServer) []*stun.URI {
	var uris []*stun.URI
	for _, srv := range servers {
		for _, raw := range srv.URLs {
			if u, err := stun.ParseURI(raw); err == nil {
				uris = append(uris, u)
			}
		}
	}
	return uris
}

func (cm *codeManager) newICEAgent() (*ice.Agent, error) {
	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelError

	netTypes := []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeUDP6}
	var customNet transport.Net
	if cm.netFactory != nil {
		customNet = cm.netFactory()
		netTypes = []ice.NetworkType{ice.NetworkTypeUDP4}
	}

	opts := []ice.AgentOption{
		ice.WithUrls(iceServerSTUNURIs(cm.iceServers)),
		ice.WithNetworkTypes(netTypes),
		ice.WithMulticastDNSMode(ice.MulticastDNSModeDisabled),
		ice.WithDisconnectedTimeout(12 * time.Second),
		ice.WithFailedTimeout(25 * time.Second),
		ice.WithKeepaliveInterval(2 * time.Second),
		ice.WithSTUNGatherTimeout(2 * time.Second),
		ice.WithLoggerFactory(lf),
	}
	if tn := newBufferedTransportNet(customNet); tn != nil {
		opts = append(opts, ice.WithNet(tn))
	}
	return ice.NewAgentWithOptions(opts...)
}

func gatherICECandidates(ctx context.Context, agent *ice.Agent, maxWait time.Duration) (iceQuicSignal, error) {
	ufrag, pwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		return iceQuicSignal{}, err
	}
	var mu sync.Mutex
	var cands []string
	done := make(chan struct{})
	srflxCh := make(chan struct{}, 1)
	var doneOnce sync.Once

	if err := agent.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			doneOnce.Do(func() { close(done) })
			return
		}
		mu.Lock()
		cands = append(cands, c.Marshal())
		mu.Unlock()
		if c.Type() == ice.CandidateTypeServerReflexive {
			select {
			case srflxCh <- struct{}{}:
			default:
			}
		}
	}); err != nil {
		return iceQuicSignal{}, err
	}
	if err := agent.GatherCandidates(); err != nil {
		return iceQuicSignal{}, err
	}

	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	var grace <-chan time.Time
	var graceTimer *time.Timer
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()

waitLoop:
	for {
		select {
		case <-done:
			break waitLoop
		case <-srflxCh:
			if graceTimer == nil {
				graceTimer = time.NewTimer(450 * time.Millisecond)
				grace = graceTimer.C
			}
		case <-grace:
			break waitLoop
		case <-timer.C:
			break waitLoop
		case <-ctx.Done():
			return iceQuicSignal{}, ctx.Err()
		}
	}

	mu.Lock()
	out := append([]string(nil), cands...)
	mu.Unlock()
	if len(out) == 0 {
		return iceQuicSignal{}, errors.New("no pude recolectar candidatos de red ICE")
	}
	return iceQuicSignal{
		Ufrag:      ufrag,
		Pwd:        pwd,
		Candidates: out,
		FEC:        true,
	}, nil
}

func addRemoteICECandidates(agent *ice.Agent, raw []string) int {
	added := 0
	for _, s := range raw {
		c, err := ice.UnmarshalCandidate(s)
		if err != nil {
			continue
		}
		if agent.AddRemoteCandidate(c) == nil {
			added++
		}
	}
	return added
}

// ---------------------------------------------------------------- receptor ICE + QUIC HTTP/3

type p2pQuicInbound struct {
	agent     *ice.Agent
	iceConn   *ice.Conn
	fec       *fecPacketConn
	qTr       *quic.Transport
	ln        *quic.Listener
	h3Srv     *http3.Server
	cancel    context.CancelFunc
	closeOnce sync.Once
}

func (q *p2pQuicInbound) close() {
	if q == nil {
		return
	}
	q.closeOnce.Do(func() {
		if q.cancel != nil {
			q.cancel()
		}
		if q.h3Srv != nil {
			_ = q.h3Srv.Close()
		}
		if q.ln != nil {
			_ = q.ln.Close()
		}
		if q.qTr != nil {
			_ = q.qTr.Close()
		}
		if q.fec != nil {
			_ = q.fec.Close()
		}
		if q.iceConn != nil {
			_ = q.iceConn.Close()
		}
		if q.agent != nil {
			_ = q.agent.Close()
		}
	})
}

func (cm *codeManager) acceptQuicOffer(ctx context.Context, roomID string, key [32]byte, env signalEnvelope) {
	if env.ICE == nil || env.ICE.Ufrag == "" || env.ICE.Pwd == "" {
		return
	}
	agent, err := cm.newICEAgent()
	if err != nil {
		return
	}
	qi := &p2pQuicInbound{agent: agent}
	inb := &p2pInbound{quic: qi}
	cleanup := func() {
		cm.mu.Lock()
		_, existed := cm.inbounds[inb]
		delete(cm.inbounds, inb)
		cm.mu.Unlock()
		qi.close()
		if existed {
			cm.app.touch()
		}
	}

	if addRemoteICECandidates(agent, env.ICE.Candidates) == 0 {
		cleanup()
		return
	}
	localSig, err := gatherICECandidates(ctx, agent, 2500*time.Millisecond)
	if err != nil {
		cleanup()
		return
	}

	ansEnv := signalEnvelope{
		Nonce: env.Nonce,
		Proto: p2pProtoICEQUIC,
		ICE:   &localSig,
	}
	rawEnv, _ := json.Marshal(ansEnv)
	sealed, err := sealSignal(key, rawEnv)
	if err != nil {
		cleanup()
		return
	}
	if err := cm.sig.publish(ctx, roomID+"-ans-"+env.Nonce, sealed); err != nil {
		cleanup()
		return
	}

	accCtx, accCancel := context.WithTimeout(ctx, 20*time.Second)
	iceConn, err := agent.Accept(accCtx, env.ICE.Ufrag, env.ICE.Pwd)
	accCancel()
	if err != nil {
		cleanup()
		return
	}
	qi.iceConn = iceConn

	var pc net.PacketConn
	if env.ICE.FEC {
		fec := newFECPacketConn(iceConn, fecDefaultHold)
		qi.fec = fec
		pc = fec
	} else {
		pc = newPlainICEPacketConn(iceConn)
	}

	qTr := &quic.Transport{Conn: pc}
	qi.qTr = qTr
	ln, err := qTr.Listen(cm.app.peerQUICTLSConfig(), p2pQuicConfig())
	if err != nil {
		cleanup()
		return
	}
	qi.ln = ln

	h3Srv := &http3.Server{
		Handler:           cm.app.peerHandler(),
		ReadHeaderTimeout: 20 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	qi.h3Srv = h3Srv

	srvCtx, srvCancel := context.WithCancel(context.Background())
	qi.cancel = srvCancel

	cm.mu.Lock()
	cm.inbounds[inb] = struct{}{}
	cm.mu.Unlock()
	cm.app.touch()

	_ = agent.OnConnectionStateChange(func(state ice.ConnectionState) {
		if state == ice.ConnectionStateFailed || state == ice.ConnectionStateClosed {
			cleanup()
		}
	})

	go func() {
		defer cleanup()
		// Si ningún stream/conexión QUIC entra en 20s, liberar.
		firstDone := make(chan struct{})
		var firstOnce sync.Once
		go func() {
			select {
			case <-firstDone:
			case <-time.After(20 * time.Second):
				cleanup()
			}
		}()

		for {
			qconn, aerr := ln.Accept(srvCtx)
			if aerr != nil {
				return
			}
			firstOnce.Do(func() { close(firstDone) })
			go func(qc *quic.Conn) {
				_ = h3Srv.ServeQUICConn(qc)
			}(qconn)
		}
	}()
}

// ---------------------------------------------------------------- emisor ICE + QUIC HTTP/3 (pool multi-conexión)

type p2pQuicOutbound struct {
	agent     *ice.Agent
	iceConn   *ice.Conn
	fec       *fecPacketConn
	qTr       *quic.Transport
	conns     []*quic.Conn
	h3Conns   []*http3.ClientConn
	peerFP    string
	rr        atomic.Uint64
	closed    atomic.Bool
	closeOnce sync.Once
	closedCh  chan struct{}
}

func (q *p2pQuicOutbound) isClosed() bool {
	if q == nil || q.closed.Load() {
		return true
	}
	for _, qc := range q.conns {
		if qc.Context().Err() == nil {
			return false
		}
	}
	return true
}

func (q *p2pQuicOutbound) close() {
	if q == nil {
		return
	}
	q.closeOnce.Do(func() {
		q.closed.Store(true)
		close(q.closedCh)
		for _, qc := range q.conns {
			_ = qc.CloseWithError(0, "closed")
		}
		if q.qTr != nil {
			_ = q.qTr.Close()
		}
		if q.fec != nil {
			_ = q.fec.Close()
		}
		if q.iceConn != nil {
			_ = q.iceConn.Close()
		}
		if q.agent != nil {
			_ = q.agent.Close()
		}
	})
}

func (q *p2pQuicOutbound) RoundTrip(req *http.Request) (*http.Response, error) {
	n := len(q.h3Conns)
	if n == 0 || q.closed.Load() {
		return nil, net.ErrClosed
	}
	start := int(q.rr.Add(1) % uint64(n))
	for i := 0; i < n; i++ {
		idx := (start + i) % n
		if q.conns[idx].Context().Err() == nil {
			return q.h3Conns[idx].RoundTrip(req)
		}
	}
	return nil, net.ErrClosed
}

func (q *p2pQuicOutbound) routeSummary() string {
	if q == nil || q.closed.Load() {
		return ""
	}
	kind := "QUIC directo"
	if q.iceConn != nil {
		for _, cp := range q.iceConn.GetCandidatePairsInfo() {
			if cp.Nominated {
				if cp.LocalCandidateType == ice.CandidateTypeHost && cp.RemoteCandidateType == ice.CandidateTypeHost {
					kind = "QUIC local"
				} else if cp.LocalCandidateType == ice.CandidateTypeRelay || cp.RemoteCandidateType == ice.CandidateTypeRelay {
					kind = "QUIC relé"
				}
				break
			}
		}
	}
	var bestRTT time.Duration
	for _, qc := range q.conns {
		if qc.Context().Err() != nil {
			continue
		}
		st := qc.ConnectionStats()
		rtt := st.SmoothedRTT
		if rtt == 0 {
			rtt = st.LatestRTT
		}
		if rtt > 0 && (bestRTT == 0 || rtt < bestRTT) {
			bestRTT = rtt
		}
	}
	out := kind
	if bestRTT > 0 {
		ms := int(bestRTT.Milliseconds())
		if ms < 1 {
			ms = 1
		}
		out += fmt.Sprintf(" · %d ms", ms)
	}
	if q.fec != nil {
		fs := q.fec.stats()
		if fs.Active {
			out += " · FEC"
		}
	}
	return out
}

func dialQuicOutbound(ctx context.Context, agent *ice.Agent, remote *iceQuicSignal, clientCert tls.Certificate, poolSize int) (*p2pQuicOutbound, error) {
	if remote == nil || remote.Ufrag == "" || remote.Pwd == "" {
		return nil, errors.New("respuesta P2P QUIC inválida")
	}
	if addRemoteICECandidates(agent, remote.Candidates) == 0 {
		return nil, errors.New("el otro equipo no envió candidatos de red compatibles")
	}
	if poolSize < 1 {
		poolSize = p2pQuicPoolSize
	}

	dialCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	iceConn, err := agent.Dial(dialCtx, remote.Ufrag, remote.Pwd)
	if err != nil {
		return nil, errors.New("encontré el otro equipo pero no se pudo abrir el túnel P2P directo (NAT o firewall estricto). Si ambos están con datos móviles, intenta con Wi-Fi normal o usa «Mis equipos» en Ajustes")
	}

	var pc net.PacketConn
	var fec *fecPacketConn
	var remoteAddr net.Addr
	if remote.FEC {
		fec = newFECPacketConn(iceConn, fecDefaultHold)
		pc = fec
		remoteAddr = fec.remoteAddr
	} else {
		plain := newPlainICEPacketConn(iceConn)
		pc = plain
		remoteAddr = plain.remoteAddr
	}

	qTr := &quic.Transport{Conn: pc}
	qCfg := p2pQuicConfig()

	var fpMu sync.Mutex
	var peerFP string
	cliTLS := &tls.Config{
		InsecureSkipVerify: true, // certificado autofirmado; la huella SHA-256 se valida al conectar y en cada envío
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{http3.NextProtoH3},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("sin certificado")
			}
			sum := sha256.Sum256(raw[0])
			got := hex.EncodeToString(sum[:])
			fpMu.Lock()
			if peerFP == "" {
				peerFP = got
			} else if peerFP != got {
				fpMu.Unlock()
				return errors.New("la huella del equipo no coincide")
			}
			fpMu.Unlock()
			return nil
		},
	}
	if len(clientCert.Certificate) > 0 {
		cliTLS.Certificates = []tls.Certificate{clientCert}
	}

	h3Base := &http3.Transport{DisableCompression: true}

	// Abrir las N conexiones QUIC en paralelo sobre el mismo túnel UDP (multiplexadas por Connection ID).
	conns := make([]*quic.Conn, poolSize)
	h3Conns := make([]*http3.ClientConn, poolSize)
	errs := make([]error, poolSize)
	var wg sync.WaitGroup
	for i := 0; i < poolSize; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			qc, derr := qTr.Dial(dialCtx, remoteAddr, cliTLS.Clone(), qCfg)
			if derr != nil {
				errs[idx] = derr
				return
			}
			conns[idx] = qc
			h3Conns[idx] = h3Base.NewClientConn(qc)
		}(i)
	}
	wg.Wait()

	var liveQ []*quic.Conn
	var liveH3 []*http3.ClientConn
	var firstErr error
	for i := 0; i < poolSize; i++ {
		if conns[i] != nil {
			liveQ = append(liveQ, conns[i])
			liveH3 = append(liveH3, h3Conns[i])
		} else if firstErr == nil {
			firstErr = errs[i]
		}
	}
	if len(liveQ) == 0 {
		_ = qTr.Close()
		if fec != nil {
			_ = fec.Close()
		}
		_ = iceConn.Close()
		return nil, fmt.Errorf("no pude completar el saludo QUIC con el otro equipo: %v", firstErr)
	}

	qo := &p2pQuicOutbound{
		agent:    agent,
		iceConn:  iceConn,
		fec:      fec,
		qTr:      qTr,
		conns:    liveQ,
		h3Conns:  liveH3,
		peerFP:   peerFP,
		closedCh: make(chan struct{}),
	}
	_ = agent.OnConnectionStateChange(func(state ice.ConnectionState) {
		if state == ice.ConnectionStateFailed || state == ice.ConnectionStateClosed {
			qo.close()
		}
	})
	return qo, nil
}

// plainICEPacketConn adapta *ice.Conn a net.PacketConn sin capa FEC (si un par solicita FEC=false).
type plainICEPacketConn struct {
	conn       *ice.Conn
	localAddr  net.Addr
	remoteAddr net.Addr
}

func newPlainICEPacketConn(c *ice.Conn) *plainICEPacketConn {
	la := c.LocalAddr()
	if la == nil {
		la = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 10001}
	}
	ra := c.RemoteAddr()
	if ra == nil {
		ra = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 10002}
	}
	return &plainICEPacketConn{conn: c, localAddr: la, remoteAddr: ra}
}

func (p *plainICEPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	n, err := p.conn.Read(b)
	return n, p.remoteAddr, err
}
func (p *plainICEPacketConn) WriteTo(b []byte, _ net.Addr) (int, error) { return p.conn.Write(b) }
func (p *plainICEPacketConn) Close() error                              { return p.conn.Close() }
func (p *plainICEPacketConn) LocalAddr() net.Addr                       { return p.localAddr }
func (p *plainICEPacketConn) SetDeadline(t time.Time) error             { return p.conn.SetDeadline(t) }
func (p *plainICEPacketConn) SetReadDeadline(t time.Time) error         { return p.conn.SetReadDeadline(t) }
func (p *plainICEPacketConn) SetWriteDeadline(t time.Time) error        { return p.conn.SetWriteDeadline(t) }
func (p *plainICEPacketConn) SetReadBuffer(int) error                   { return nil }
func (p *plainICEPacketConn) SetWriteBuffer(int) error                  { return nil }
