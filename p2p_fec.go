package main

import (
	"encoding/binary"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/reedsolomon"
)

// Capa adaptativa de corrección de errores Reed-Solomon (RS-FEC) sobre *ice.Conn
// para QUIC HTTP/3.
//
// Por qué existe: en enlaces WAN/Wi-Fi con 0.5%–2% de pérdida aleatoria de paquetes,
// tanto SCTP como QUIC NewReno recortan drásticamente la ventana de congestión ante
// cada paquete perdido. Esta capa recupera pérdidas aisladas en 0 RTT reconstruyendo
// los paquetes perdidos con paridad Reed-Solomon (SIMD en Go puro), mientras que
// automáticamente se apaga (0% sobrecarga) en redes limpias (0% pérdida) y deja pasar
// ráfagas largas de congestión (>=4 paquetes consecutivos) para no interferir con el
// control de congestión real de routers.
//
// Formato de cabecera en red (12 bytes):
//   [0]     tipo: 0x90 = paquete sin FEC, 0x91 = shard de datos, 0x92 = shard de paridad
//           (los bits altos '10' garantizan que nunca colisiona con STUN 0x00/0x01)
//   [1..4]  wireSeq (uint32 BE) — secuencia monotónica para medir pérdida real del enlace
//   [5..6]  groupID (uint16 BE)
//   [7]     dataShards (D)
//   [8]     parityShards (P)
//   [9]     shardIdx (0..D+P-1)
//   [10..11] feedbackLossPermille (uint16 BE): bit 15 = evaluado, bits 0..14 = pérdida (0..1000‰)

const (
	fecHeaderLen     = 12
	fecTypeRaw       = 0x90
	fecTypeData      = 0x91
	fecTypePar       = 0x92
	fecMaxPayload    = 2048
	fecMaxDataShards = 32
	fecMaxParShards  = 8
	fecMaxRxGroups   = 48
	fecDefaultHold   = 4 * time.Millisecond
)

var (
	rsEncCacheMu sync.Mutex
	rsEncCache   = map[[2]int]reedsolomon.Encoder{}
)

func getRSEncoder(d, p int) (reedsolomon.Encoder, error) {
	k := [2]int{d, p}
	rsEncCacheMu.Lock()
	if enc, ok := rsEncCache[k]; ok {
		rsEncCacheMu.Unlock()
		return enc, nil
	}
	rsEncCacheMu.Unlock()

	enc, err := reedsolomon.New(d, p)
	if err != nil {
		return nil, err
	}
	rsEncCacheMu.Lock()
	rsEncCache[k] = enc
	rsEncCacheMu.Unlock()
	return enc, nil
}

type fecStats struct {
	Active    bool
	Recovered uint64
	LossPct   float64
}

type fecRxGroup struct {
	id        uint16
	d, p      int
	shards    [][]byte
	gotData   []bool
	delivered []bool
	held      [][]byte
	totalGot  int
	maxLen    int
	hasGap    bool
	gapSince  time.Time
	repaired  bool
}

type fecPacketConn struct {
	conn       net.Conn
	localAddr  net.Addr
	remoteAddr net.Addr
	reorderMax time.Duration

	// Estado de transmisión (protegido por txMu)
	txMu      sync.Mutex
	txSeq     uint32
	txGroupID uint16
	txD, txP  int
	txShards  [][]byte
	txMaxLen  int

	// Retroalimentación de pérdida (en milésimas: 10 = 1.0%)
	peerLossPM  atomic.Uint32
	gotPeerFB   atomic.Bool
	rxLossPM    atomic.Uint32
	rxEvaluated atomic.Bool

	// Ventana de seguimiento de pérdida en recepción (solo usada por readLoop)
	rxWinCount uint32
	rxWinLost  uint32
	rxMaxSeq   uint32
	rxHasSeq   bool

	// Cola de entrega hacia quic-go
	readyCh   chan []byte
	closedCh  chan struct{}
	closeOnce sync.Once
	rxErrMu   sync.Mutex
	rxErr     error

	rdDeadMu sync.Mutex
	rdDead   time.Time
	rdWake   chan struct{}

	// Estadísticas en vivo
	recovered  atomic.Uint64
	paritySent atomic.Uint64
}

func newFECPacketConn(c net.Conn, reorderMax time.Duration) *fecPacketConn {
	la := c.LocalAddr()
	if la == nil {
		la = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 10001}
	}
	ra := c.RemoteAddr()
	if ra == nil {
		ra = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 10002}
	}
	f := &fecPacketConn{
		conn:       c,
		localAddr:  la,
		remoteAddr: ra,
		reorderMax: reorderMax,
		readyCh:    make(chan []byte, 1024),
		closedCh:   make(chan struct{}),
		rdWake:     make(chan struct{}, 1),
	}
	go f.readLoop()
	return f
}

func (f *fecPacketConn) stats() fecStats {
	peerPM := f.peerLossPM.Load()
	rxPM := f.rxLossPM.Load()
	maxPM := peerPM
	if rxPM > maxPM {
		maxPM = rxPM
	}
	return fecStats{
		Active:    peerPM >= 2 || rxPM >= 2 || f.recovered.Load() > 0,
		Recovered: f.recovered.Load(),
		LossPct:   float64(maxPM) / 10.0,
	}
}

func (f *fecPacketConn) chooseFECLocked() (int, int) {
	// Sonda inicial: protege el slow-start de QUIC durante los primeros ~240 paquetes (~300 KB)
	// antes de recibir la primera ventana evaluada del receptor; luego se apaga solo si no hay pérdida.
	if f.txSeq < 240 && !f.gotPeerFB.Load() {
		return 10, 2
	}
	pm := f.peerLossPM.Load()
	switch {
	case pm < 2: // < 0.2% → FEC desactivado (0% sobrecarga de paridad)
		return 0, 0
	case pm <= 8: // 0.2%..0.8%
		return 16, 2
	case pm <= 18: // 0.8%..1.8%
		return 12, 2
	default: // > 1.8%
		return 10, 3
	}
}

func (f *fecPacketConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	if len(b) > fecMaxPayload {
		return 0, net.InvalidAddrError("paquete demasiado grande")
	}

	f.txMu.Lock()
	defer f.txMu.Unlock()

	fb := uint16(f.rxLossPM.Load())
	if f.rxEvaluated.Load() {
		fb |= 0x8000
	}

	if len(f.txShards) == 0 {
		f.txD, f.txP = f.chooseFECLocked()
	}

	if f.txD <= 0 || f.txP <= 0 {
		f.txSeq++
		pkt := make([]byte, fecHeaderLen+len(b))
		pkt[0] = fecTypeRaw
		binary.BigEndian.PutUint32(pkt[1:5], f.txSeq)
		binary.BigEndian.PutUint16(pkt[10:12], fb)
		copy(pkt[fecHeaderLen:], b)
		if _, err := f.conn.Write(pkt); err != nil {
			return 0, err
		}
		return len(b), nil
	}

	idx := len(f.txShards)
	f.txSeq++

	shard := make([]byte, 2+len(b))
	binary.BigEndian.PutUint16(shard[0:2], uint16(len(b)))
	copy(shard[2:], b)
	if len(shard) > f.txMaxLen {
		f.txMaxLen = len(shard)
	}
	f.txShards = append(f.txShards, shard)

	// Enviar el paquete de datos de inmediato (0 ms de retardo en emisión).
	pkt := make([]byte, fecHeaderLen+len(b))
	pkt[0] = fecTypeData
	binary.BigEndian.PutUint32(pkt[1:5], f.txSeq)
	binary.BigEndian.PutUint16(pkt[5:7], f.txGroupID)
	pkt[7] = byte(f.txD)
	pkt[8] = byte(f.txP)
	pkt[9] = byte(idx)
	binary.BigEndian.PutUint16(pkt[10:12], fb)
	copy(pkt[fecHeaderLen:], b)
	if _, err := f.conn.Write(pkt); err != nil {
		return 0, err
	}

	// Al completar D paquetes de datos, generar y emitir P paquetes de paridad Reed-Solomon.
	if len(f.txShards) == f.txD {
		d, p := f.txD, f.txP
		gid := f.txGroupID
		maxL := f.txMaxLen
		shards := make([][]byte, d+p)
		for i := 0; i < d; i++ {
			if len(f.txShards[i]) == maxL {
				shards[i] = f.txShards[i]
			} else {
				padded := make([]byte, maxL)
				copy(padded, f.txShards[i])
				shards[i] = padded
			}
		}
		for i := d; i < d+p; i++ {
			shards[i] = make([]byte, maxL)
		}
		if enc, err := getRSEncoder(d, p); err == nil && enc.Encode(shards) == nil {
			for i := 0; i < p; i++ {
				f.txSeq++
				ppkt := make([]byte, fecHeaderLen+maxL)
				ppkt[0] = fecTypePar
				binary.BigEndian.PutUint32(ppkt[1:5], f.txSeq)
				binary.BigEndian.PutUint16(ppkt[5:7], gid)
				ppkt[7] = byte(d)
				ppkt[8] = byte(p)
				ppkt[9] = byte(d + i)
				binary.BigEndian.PutUint16(ppkt[10:12], fb)
				copy(ppkt[fecHeaderLen:], shards[d+i])
				_, _ = f.conn.Write(ppkt)
				f.paritySent.Add(1)
			}
		}
		f.txGroupID++
		f.txShards = f.txShards[:0]
		f.txMaxLen = 0
	}

	return len(b), nil
}

func (f *fecPacketConn) recordWireSeq(seq uint32) {
	if !f.rxHasSeq {
		f.rxHasSeq = true
		f.rxMaxSeq = seq
		f.rxWinCount = 1
		return
	}
	diff := int32(seq - f.rxMaxSeq)
	if diff > 0 {
		if diff > 1 {
			gap := uint32(diff - 1)
			// Ráfagas de >=4 paquetes perdidos seguidos suelen ser congestión de router:
			// no inflar la pérdida aleatoria para permitir que QUIC reduzca su ventana.
			if gap < 4 {
				f.rxWinLost += gap
			}
		}
		f.rxMaxSeq = seq
		f.rxWinCount += uint32(diff)
	} else if diff < 0 && f.rxWinLost > 0 {
		f.rxWinLost--
	}

	if f.rxWinCount >= 64 {
		pm := (f.rxWinLost * 1000) / f.rxWinCount
		if pm > 1000 {
			pm = 1000
		}
		prev := f.rxLossPM.Load()
		var next uint32
		if !f.rxEvaluated.Load() {
			next = pm
		} else if pm > prev {
			next = (prev + pm*3) / 4
			if next == prev {
				next = pm
			}
		} else {
			next = (prev*3 + pm) / 4
		}
		f.rxLossPM.Store(next)
		f.rxEvaluated.Store(true)
		f.rxWinCount = 0
		f.rxWinLost = 0
	}
}

func (f *fecPacketConn) enqueue(pkt []byte) {
	select {
	case f.readyCh <- pkt:
	case <-f.closedCh:
	default:
	}
}

func (f *fecPacketConn) flushGroup(g *fecRxGroup) {
	for i := 0; i < g.d; i++ {
		if !g.delivered[i] && g.held[i] != nil {
			g.delivered[i] = true
			f.enqueue(g.held[i])
			g.held[i] = nil
		}
	}
}

func (f *fecPacketConn) readLoop() {
	rawBuf := make([]byte, fecHeaderLen+fecMaxPayload+64)
	groups := map[uint16]*fecRxGroup{}
	var groupOrder []uint16
	var groupsMu sync.Mutex

	flushExpired := func(now time.Time) {
		for _, gid := range groupOrder {
			g := groups[gid]
			if g == nil {
				continue
			}
			if g.hasGap && f.reorderMax > 0 && now.Sub(g.gapSince) >= f.reorderMax {
				f.flushGroup(g)
				g.hasGap = false
			}
		}
		for len(groupOrder) > fecMaxRxGroups {
			old := groupOrder[0]
			groupOrder = groupOrder[1:]
			if g, ok := groups[old]; ok {
				f.flushGroup(g)
				delete(groups, old)
			}
		}
	}

	doneTick := make(chan struct{})
	defer close(doneTick)
	if f.reorderMax > 0 {
		go func() {
			t := time.NewTicker(2 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-doneTick:
					return
				case now := <-t.C:
					groupsMu.Lock()
					flushExpired(now)
					groupsMu.Unlock()
				}
			}
		}()
	}

	for {
		n, err := f.conn.Read(rawBuf)
		if err != nil {
			f.rxErrMu.Lock()
			f.rxErr = err
			f.rxErrMu.Unlock()
			f.closeOnce.Do(func() { close(f.closedCh) })
			return
		}
		if n < fecHeaderLen {
			continue
		}
		typ := rawBuf[0]
		seq := binary.BigEndian.Uint32(rawBuf[1:5])
		gid := binary.BigEndian.Uint16(rawBuf[5:7])
		d := int(rawBuf[7])
		p := int(rawBuf[8])
		idx := int(rawBuf[9])
		fb := binary.BigEndian.Uint16(rawBuf[10:12])

		if fb&0x8000 != 0 {
			f.gotPeerFB.Store(true)
			f.peerLossPM.Store(uint32(fb & 0x7fff))
		}
		f.recordWireSeq(seq)

		payload := rawBuf[fecHeaderLen:n]
		if typ == fecTypeRaw {
			cp := make([]byte, len(payload))
			copy(cp, payload)
			f.enqueue(cp)
			continue
		}
		if (typ != fecTypeData && typ != fecTypePar) ||
			d < 2 || d > fecMaxDataShards ||
			p < 1 || p > fecMaxParShards ||
			idx < 0 || idx >= d+p {
			continue
		}

		groupsMu.Lock()
		now := time.Now()
		g, ok := groups[gid]
		if !ok || g.d != d || g.p != p {
			if ok {
				f.flushGroup(g)
			}
			g = &fecRxGroup{
				id:        gid,
				d:         d,
				p:         p,
				shards:    make([][]byte, d+p),
				gotData:   make([]bool, d),
				delivered: make([]bool, d),
				held:      make([][]byte, d),
			}
			groups[gid] = g
			groupOrder = append(groupOrder, gid)
		}

		if typ == fecTypeData && idx < g.d {
			cp := make([]byte, len(payload))
			copy(cp, payload)

			if g.shards[idx] == nil {
				shard := make([]byte, 2+len(payload))
				binary.BigEndian.PutUint16(shard[0:2], uint16(len(payload)))
				copy(shard[2:], payload)
				g.shards[idx] = shard
				g.gotData[idx] = true
				g.totalGot++
				if len(shard) > g.maxLen {
					g.maxLen = len(shard)
				}
			}

			missingEarlier := false
			for j := 0; j < idx; j++ {
				if !g.delivered[j] {
					missingEarlier = true
					break
				}
			}
			if !missingEarlier || f.reorderMax == 0 || g.repaired {
				if !g.delivered[idx] {
					g.delivered[idx] = true
					f.enqueue(cp)
				}
				for j := idx + 1; j < g.d; j++ {
					if g.held[j] != nil {
						g.delivered[j] = true
						f.enqueue(g.held[j])
						g.held[j] = nil
					} else if !g.delivered[j] {
						break
					}
				}
			} else {
				if !g.delivered[idx] && g.held[idx] == nil {
					g.held[idx] = cp
				}
				if !g.hasGap {
					g.hasGap = true
					g.gapSince = now
				}
			}
		} else if typ == fecTypePar && idx >= g.d && idx < g.d+g.p {
			if g.shards[idx] == nil {
				shard := make([]byte, len(payload))
				copy(shard, payload)
				g.shards[idx] = shard
				g.totalGot++
				if len(shard) > g.maxLen {
					g.maxLen = len(shard)
				}
			}
		}

		if !g.repaired && g.totalGot >= g.d {
			missing := 0
			for i := 0; i < g.d; i++ {
				if !g.gotData[i] {
					missing++
				}
			}
			if missing > 0 {
				work := make([][]byte, g.d+g.p)
				for i := 0; i < g.d+g.p; i++ {
					if g.shards[i] != nil {
						if len(g.shards[i]) == g.maxLen {
							work[i] = g.shards[i]
						} else {
							pad := make([]byte, g.maxLen)
							copy(pad, g.shards[i])
							work[i] = pad
						}
					}
				}
				if enc, err := getRSEncoder(g.d, g.p); err == nil && enc.ReconstructData(work) == nil {
					g.repaired = true
					for i := 0; i < g.d; i++ {
						if !g.gotData[i] && len(work[i]) >= 2 {
							origLen := int(binary.BigEndian.Uint16(work[i][0:2]))
							if origLen > 0 && 2+origLen <= len(work[i]) {
								rec := make([]byte, origLen)
								copy(rec, work[i][2:2+origLen])
								g.gotData[i] = true
								g.held[i] = rec
								f.recovered.Add(1)
							}
						}
					}
					f.flushGroup(g)
					g.hasGap = false
				}
			} else {
				f.flushGroup(g)
				g.hasGap = false
			}
		}

		flushExpired(now)
		groupsMu.Unlock()
	}
}

func (f *fecPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		select {
		case pkt := <-f.readyCh:
			return copy(b, pkt), f.remoteAddr, nil
		default:
		}

		f.rdDeadMu.Lock()
		dl := f.rdDead
		f.rdDeadMu.Unlock()

		var timerCh <-chan time.Time
		var timer *time.Timer
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return 0, nil, fecTimeoutErr{}
			}
			timer = time.NewTimer(rem)
			timerCh = timer.C
		}

		select {
		case pkt := <-f.readyCh:
			if timer != nil {
				timer.Stop()
			}
			return copy(b, pkt), f.remoteAddr, nil
		case <-f.closedCh:
			if timer != nil {
				timer.Stop()
			}
			f.rxErrMu.Lock()
			err := f.rxErr
			f.rxErrMu.Unlock()
			if err == nil {
				err = net.ErrClosed
			}
			return 0, nil, err
		case <-timerCh:
			return 0, nil, fecTimeoutErr{}
		case <-f.rdWake:
			if timer != nil {
				timer.Stop()
			}
		}
	}
}

type fecTimeoutErr struct{}

func (fecTimeoutErr) Error() string   { return "i/o timeout" }
func (fecTimeoutErr) Timeout() bool   { return true }
func (fecTimeoutErr) Temporary() bool { return true }

func (f *fecPacketConn) Close() error {
	f.closeOnce.Do(func() { close(f.closedCh) })
	return f.conn.Close()
}

func (f *fecPacketConn) LocalAddr() net.Addr { return f.localAddr }

func (f *fecPacketConn) SetDeadline(t time.Time) error {
	_ = f.SetReadDeadline(t)
	return f.SetWriteDeadline(t)
}

func (f *fecPacketConn) SetReadDeadline(t time.Time) error {
	f.rdDeadMu.Lock()
	f.rdDead = t
	f.rdDeadMu.Unlock()
	select {
	case f.rdWake <- struct{}{}:
	default:
	}
	return nil
}

func (f *fecPacketConn) SetWriteDeadline(t time.Time) error { return f.conn.SetWriteDeadline(t) }

// SetReadBuffer/SetWriteBuffer son no-op aquí porque bufferedTransportNet ya
// ajusta los búferes UDP del SO (hasta 7 MiB) en los sockets reales subyacentes.
func (f *fecPacketConn) SetReadBuffer(int) error  { return nil }
func (f *fecPacketConn) SetWriteBuffer(int) error { return nil }
