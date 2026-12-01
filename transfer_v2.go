package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	protocolVersion     = 2
	defaultChunkSize    = 8 << 20 // 8 MiB por bloque (2 TB = 262,144 bloques → bitset de 32 KB)
	minChunkSize        = 64 << 10
	maxChunkSize        = 32 << 20
	defaultChunkWorkers = 4
	diskReserveMargin   = 64 << 20
	resumeMaxAge        = 14 * 24 * time.Hour
)

// Variables ajustables en pruebas para simular bloques pequeños y reconexiones rápidas.
var (
	transferChunkSize     int64 = defaultChunkSize
	transferChunkWorkers        = defaultChunkWorkers
	reconnectMaxWait            = 30 * time.Minute
	reconnectInitialDelay       = 2 * time.Second
	reconnectMaxDelay           = 30 * time.Second
)

// ---------------------------------------------------------------- bitset compacto

type chunkBitset struct {
	b []byte
}

func newChunkBitset(n int) *chunkBitset {
	if n <= 0 {
		return &chunkBitset{}
	}
	return &chunkBitset{b: make([]byte, (n+7)/8)}
}

func decodeChunkBitset(s string, n int) *chunkBitset {
	bs := newChunkBitset(n)
	if s == "" || n <= 0 {
		return bs
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return bs
	}
	copy(bs.b, raw)
	// limpiar bits sobrantes fuera de n
	if rem := n % 8; rem != 0 && len(bs.b) > 0 {
		bs.b[len(bs.b)-1] &= (1 << rem) - 1
	}
	return bs
}

func (bs *chunkBitset) encode() string {
	if bs == nil || len(bs.b) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(bs.b)
}

func (bs *chunkBitset) has(i int) bool {
	if bs == nil || i < 0 || i/8 >= len(bs.b) {
		return false
	}
	return bs.b[i/8]&(1<<(uint(i)%8)) != 0
}

func (bs *chunkBitset) set(i int) bool {
	if bs == nil || i < 0 || i/8 >= len(bs.b) {
		return false
	}
	mask := byte(1 << (uint(i) % 8))
	if bs.b[i/8]&mask != 0 {
		return false
	}
	bs.b[i/8] |= mask
	return true
}

func (bs *chunkBitset) count() int {
	if bs == nil {
		return 0
	}
	total := 0
	for _, x := range bs.b {
		total += bits.OnesCount8(x)
	}
	return total
}

func (bs *chunkBitset) complete(n int) bool {
	if n <= 0 {
		return true
	}
	return bs.count() == n
}

func numChunks(fileSize, chunkSize int64) int {
	if fileSize <= 0 || chunkSize <= 0 {
		return 0
	}
	return int((fileSize + chunkSize - 1) / chunkSize)
}

func chunkLength(fileSize, chunkSize int64, cidx int) int64 {
	off := int64(cidx) * chunkSize
	if off >= fileSize {
		return 0
	}
	rem := fileSize - off
	if rem > chunkSize {
		return chunkSize
	}
	return rem
}

func (bs *chunkBitset) receivedBytes(fileSize, chunkSize int64) int64 {
	n := numChunks(fileSize, chunkSize)
	if n == 0 || bs == nil {
		return 0
	}
	cnt := bs.count()
	if cnt == 0 {
		return 0
	}
	bytes := int64(cnt) * chunkSize
	if bs.has(n - 1) {
		lastLen := chunkLength(fileSize, chunkSize, n-1)
		bytes -= (chunkSize - lastLen)
	}
	return bytes
}

// ---------------------------------------------------------------- clave determinista y persistencia

func computeTransferKey(senderID string, files []offerFile) string {
	h := sha256.New()
	_, _ = io.WriteString(h, senderID)
	_, _ = io.WriteString(h, "\n")
	for _, f := range files {
		_, _ = io.WriteString(h, f.Name)
		_, _ = io.WriteString(h, "\x00")
		_, _ = io.WriteString(h, strconv.FormatInt(f.Size, 10))
		_, _ = io.WriteString(h, "\x00")
		_, _ = io.WriteString(h, strconv.FormatInt(f.MTime, 10))
		_, _ = io.WriteString(h, "\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

type resumeFileState struct {
	PartPath  string `json:"partPath,omitempty"`
	FinalPath string `json:"finalPath,omitempty"`
	Done      bool   `json:"done"`
	Bits      string `json:"bits,omitempty"`
}

type resumeRecord struct {
	Key       string                  `json:"key"`
	SenderID  string                  `json:"senderId"`
	Dest      string                  `json:"dest"`
	ChunkSize int64                   `json:"chunkSize"`
	Approved  bool                    `json:"approved"`
	Top       map[string]string       `json:"top,omitempty"`
	Files     map[int]resumeFileState `json:"files"`
	UpdatedAt int64                   `json:"updatedAt"`
}

func (a *App) resumePath(key string) string {
	if len(key) < 16 {
		return ""
	}
	return filepath.Join(a.dataDir, "resume", key[:16]+".json")
}

func (a *App) loadResume(key string) *resumeRecord {
	p := a.resumePath(key)
	if p == "" {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var rec resumeRecord
	if json.Unmarshal(raw, &rec) != nil || rec.Key != key {
		return nil
	}
	if time.Since(time.Unix(rec.UpdatedAt, 0)) > resumeMaxAge {
		_ = os.Remove(p)
		return nil
	}
	if rec.Files == nil {
		rec.Files = map[int]resumeFileState{}
	}
	// Si algún .part fue borrado a mano por el usuario, limpiar su bitset.
	for idx, fs := range rec.Files {
		if !fs.Done && fs.PartPath != "" {
			if _, err := os.Stat(fs.PartPath); err != nil {
				fs.Bits = ""
				rec.Files[idx] = fs
			}
		}
	}
	return &rec
}

func (a *App) saveResume(rec *resumeRecord) {
	if rec == nil || rec.Key == "" {
		return
	}
	p := a.resumePath(rec.Key)
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	rec.UpdatedAt = time.Now().Unix()
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, p)
	}
}

func (a *App) deleteResume(key string) {
	if p := a.resumePath(key); p != "" {
		_ = os.Remove(p)
	}
}

func (a *App) pruneOldResumes() {
	dir := filepath.Join(a.dataDir, "resume")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > resumeMaxAge {
			_ = os.Remove(p)
		}
	}
}

// ---------------------------------------------------------------- manejo de archivos .part concurrentes

type partHandle struct {
	mu     sync.RWMutex
	f      *os.File
	path   string
	closed bool
}

func (s *recvSession) partPath(idx int) (string, error) {
	final, err := s.targetPath(idx)
	if err != nil {
		return "", err
	}
	tag := s.id[:6]
	if len(s.transferKey) >= 8 {
		tag = s.transferKey[:8]
	}
	return final + ".pasalo-" + tag + ".part", nil
}

func (s *recvSession) getPartHandle(idx int) (*partHandle, error) {
	s.mu.Lock()
	if h, ok := s.parts[idx]; ok {
		s.mu.Unlock()
		return h, nil
	}
	s.mu.Unlock()

	p, err := s.partPath(idx)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.parts[idx]; ok {
		return h, nil
	}
	if s.finished || s.t.canceled.Load() {
		return nil, errCanceled
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return nil, err
	}
	h := &partHandle{f: f, path: p}
	s.parts[idx] = h
	return h, nil
}

func (s *recvSession) closePart(idx int) (string, error) {
	s.mu.Lock()
	h, ok := s.parts[idx]
	if ok {
		delete(s.parts, idx)
	}
	s.mu.Unlock()
	if !ok {
		p, err := s.partPath(idx)
		return p, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return h.path, nil
	}
	h.closed = true
	err := h.f.Close()
	return h.path, err
}

func (s *recvSession) closeAllParts(remove bool) {
	s.mu.Lock()
	handles := make([]*partHandle, 0, len(s.parts))
	for k, h := range s.parts {
		handles = append(handles, h)
		delete(s.parts, k)
	}
	s.mu.Unlock()
	for _, h := range handles {
		h.mu.Lock()
		if !h.closed {
			h.closed = true
			_ = h.f.Close()
		}
		if remove {
			_ = os.Remove(h.path)
		}
		h.mu.Unlock()
	}
	if remove {
		for idx := range s.files {
			if _, ok := s.saved[idx]; ok {
				continue
			}
			if p, err := s.partPath(idx); err == nil {
				_ = os.Remove(p)
			}
		}
	}
}

func (s *recvSession) buildResumeRecordLocked() *resumeRecord {
	if s.transferKey == "" || s.chunkSize <= 0 {
		return nil
	}
	topCopy := make(map[string]string, len(s.top))
	for k, v := range s.top {
		topCopy[k] = v
	}
	files := make(map[int]resumeFileState, len(s.files))
	for idx := range s.files {
		if fp, ok := s.saved[idx]; ok {
			files[idx] = resumeFileState{FinalPath: fp, Done: true}
			continue
		}
		if bs, ok := s.bits[idx]; ok && bs.count() > 0 {
			pp, _ := s.partPath(idx)
			files[idx] = resumeFileState{PartPath: pp, Bits: bs.encode()}
		}
	}
	return &resumeRecord{
		Key:       s.transferKey,
		SenderID:  s.senderID,
		Dest:      s.dest,
		ChunkSize: s.chunkSize,
		Approved:  true,
		Top:       topCopy,
		Files:     files,
	}
}

func (s *recvSession) statusSnapshot() (completed []int, chunkBits map[int]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	chunkBits = map[int]string{}
	for idx := range s.files {
		if _, ok := s.saved[idx]; ok {
			completed = append(completed, idx)
			continue
		}
		if bs, ok := s.bits[idx]; ok && bs.count() > 0 {
			chunkBits[idx] = bs.encode()
		}
	}
	return completed, chunkBits
}

func (s *recvSession) confirmedBytesLocked() int64 {
	var sum int64
	for idx, f := range s.files {
		if _, ok := s.saved[idx]; ok {
			sum += f.Size
			continue
		}
		if bs, ok := s.bits[idx]; ok {
			sum += bs.receivedBytes(f.Size, s.chunkSize)
		}
	}
	return sum
}

// ---------------------------------------------------------------- endpoints servidor v2

func (a *App) handleChunk(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("sid")
	s := a.session(sid)
	if s == nil {
		if a.isCanceledSession(sid) {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		writeJSON(w, 404, errResp{"sesión desconocida"})
		return
	}
	if s.chunkSize <= 0 {
		writeJSON(w, 400, errResp{"sesión no soporta bloques"})
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx < 0 || idx >= len(s.files) {
		writeJSON(w, 400, errResp{"archivo inválido"})
		return
	}
	cidx, err := strconv.Atoi(r.PathValue("cidx"))
	totalChunks := numChunks(s.files[idx].Size, s.chunkSize)
	if err != nil || cidx < 0 || cidx >= totalChunks {
		writeJSON(w, 400, errResp{"bloque inválido"})
		return
	}
	wantLen := chunkLength(s.files[idx].Size, s.chunkSize, cidx)
	if r.ContentLength != wantLen {
		writeJSON(w, 400, errResp{"tamaño de bloque inesperado"})
		return
	}
	wantHash := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Chunk-SHA256")))
	if len(wantHash) != 64 {
		writeJSON(w, 400, errResp{"falta suma de verificación del bloque"})
		return
	}

	s.mu.Lock()
	if s.t.canceled.Load() {
		s.mu.Unlock()
		writeJSON(w, 410, errResp{"cancelado"})
		return
	}
	if s.finished {
		s.mu.Unlock()
		writeJSON(w, 404, errResp{"sesión expirada"})
		return
	}
	if _, done := s.saved[idx]; done {
		s.mu.Unlock()
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	s.mu.Unlock()
	s.bump()

	a.mu.Lock()
	s.t.Current = s.files[idx].Name
	a.mu.Unlock()

	rc := http.NewResponseController(w)
	ar := &activityReader{r: r.Body, s: s, rc: rc, t: s.t, a: a}
	buf := make([]byte, wantLen)
	_, rerr := io.ReadFull(ar, buf)
	if rerr != nil {
		s.t.done.Add(-ar.written)
		if s.t.canceled.Load() {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		writeJSON(w, 499, errResp{describeRecvError(rerr)})
		return
	}
	sum := sha256.Sum256(buf)
	if hex.EncodeToString(sum[:]) != wantHash {
		s.t.done.Add(-ar.written)
		writeJSON(w, 422, errResp{"bloque dañado en el tránsito"})
		return
	}
	if s.t.canceled.Load() {
		s.t.done.Add(-ar.written)
		writeJSON(w, 410, errResp{"cancelado"})
		return
	}

	h, err := s.getPartHandle(idx)
	if err != nil {
		s.t.done.Add(-ar.written)
		if s.t.canceled.Load() {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		if errors.Is(err, errCanceled) {
			writeJSON(w, 404, errResp{"sesión expirada"})
			return
		}
		writeJSON(w, 500, errResp{"No pude abrir el archivo temporal: " + err.Error()})
		return
	}
	off := int64(cidx) * s.chunkSize
	h.mu.RLock()
	var werr error
	if s.t.canceled.Load() {
		werr = errCanceled
	} else if h.closed {
		werr = os.ErrClosed
	} else {
		_, werr = h.f.WriteAt(buf, off)
	}
	h.mu.RUnlock()
	if werr != nil {
		s.t.done.Add(-ar.written)
		if s.t.canceled.Load() || errors.Is(werr, errCanceled) {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		if errors.Is(werr, os.ErrClosed) {
			writeJSON(w, 404, errResp{"sesión expirada"})
			return
		}
		writeJSON(w, 507, errResp{"No pude escribir en el disco: " + werr.Error()})
		return
	}

	var toSave *resumeRecord
	s.mu.Lock()
	bs := s.bits[idx]
	if bs == nil {
		bs = newChunkBitset(totalChunks)
		s.bits[idx] = bs
	}
	if !bs.set(cidx) {
		// bloque ya había llegado en otro intento: no contar dos veces
		s.t.done.Add(-ar.written)
	}
	if time.Since(s.lastPersist) >= 2*time.Second {
		s.lastPersist = time.Now()
		toSave = s.buildResumeRecordLocked()
	}
	s.mu.Unlock()
	if toSave != nil {
		a.saveResume(toSave)
	}
	a.touch()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) handleFileDone(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("sid")
	s := a.session(sid)
	if s == nil {
		if a.isCanceledSession(sid) {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		writeJSON(w, 404, errResp{"sesión desconocida"})
		return
	}
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err != nil || idx < 0 || idx >= len(s.files) {
		writeJSON(w, 400, errResp{"archivo inválido"})
		return
	}
	s.mu.Lock()
	if s.t.canceled.Load() {
		s.mu.Unlock()
		writeJSON(w, 410, errResp{"cancelado"})
		return
	}
	if s.finished {
		s.mu.Unlock()
		writeJSON(w, 404, errResp{"sesión expirada"})
		return
	}
	if _, already := s.saved[idx]; already {
		s.mu.Unlock()
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	totalChunks := numChunks(s.files[idx].Size, s.chunkSize)
	if totalChunks > 0 {
		bs := s.bits[idx]
		if bs == nil || !bs.complete(totalChunks) {
			s.mu.Unlock()
			writeJSON(w, 409, errResp{"faltan bloques de este archivo"})
			return
		}
	}
	s.mu.Unlock()
	s.bump()

	final, err := s.targetPath(idx)
	if err != nil {
		writeJSON(w, 400, errResp{err.Error()})
		return
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		writeJSON(w, 500, errResp{"No pude crear la carpeta: " + err.Error()})
		return
	}

	var part string
	if totalChunks == 0 {
		part, err = s.partPath(idx)
		if err != nil {
			writeJSON(w, 400, errResp{err.Error()})
			return
		}
		if err := os.WriteFile(part, nil, 0o644); err != nil {
			writeJSON(w, 500, errResp{"No pude crear el archivo vacío: " + err.Error()})
			return
		}
	} else {
		part, err = s.closePart(idx)
		if err != nil {
			writeJSON(w, 500, errResp{"No pude cerrar el archivo temporal: " + err.Error()})
			return
		}
	}

	if s.t.canceled.Load() {
		_ = os.Remove(part)
		writeJSON(w, 410, errResp{"cancelado"})
		return
	}

	final, err = moveUnique(part, final)
	if err != nil {
		writeJSON(w, 500, errResp{"No pude terminar de guardar el archivo: " + err.Error()})
		return
	}
	if mt := s.files[idx].MTime; mt > 0 {
		tm := time.Unix(mt, 0)
		_ = os.Chtimes(final, tm, tm)
	}

	s.mu.Lock()
	s.saved[idx] = final
	delete(s.bits, idx)
	rec := s.buildResumeRecordLocked()
	s.lastPersist = time.Now()
	s.mu.Unlock()
	if rec != nil {
		a.saveResume(rec)
	}

	s.t.filesDone.Add(1)
	a.mu.Lock()
	if s.t.Reveal == "" {
		s.t.Reveal = final
	}
	a.mu.Unlock()
	a.touch()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("sid")
	s := a.session(sid)
	if s == nil {
		if a.isCanceledSession(sid) {
			writeJSON(w, 410, errResp{"cancelado"})
			return
		}
		writeJSON(w, 404, errResp{"sesión desconocida"})
		return
	}
	s.mu.Lock()
	canceled := s.t.canceled.Load()
	finished := s.finished
	s.mu.Unlock()
	if canceled {
		writeJSON(w, 410, errResp{"cancelado"})
		return
	}
	if finished {
		writeJSON(w, 404, errResp{"sesión expirada"})
		return
	}
	s.bump()
	completed, chunkBits := s.statusSnapshot()
	writeJSON(w, 200, offerResp{
		Session:   s.id,
		ChunkSize: s.chunkSize,
		Completed: completed,
		ChunkBits: chunkBits,
	})
}

// ---------------------------------------------------------------- cliente v2 (bloques paralelos + reconexión automática)

type chunkProgressReader struct {
	ctx  context.Context
	r    io.Reader
	t    *Transfer
	a    *App
	sent atomic.Int64
}

func (p *chunkProgressReader) Read(b []byte) (int, error) {
	if slowKBps > 0 {
		if max := slowKBps * 1024 / 20; len(b) > max {
			b = b[:max]
		}
		time.Sleep(50 * time.Millisecond)
	}
	n, err := p.r.Read(b)
	if n > 0 {
		p.sent.Add(int64(n))
		p.t.done.Add(int64(n))
		p.a.touch()
		if p.ctx != nil {
			p.a.throttle(p.ctx, n)
		}
	}
	return n, err
}

var (
	errFatalSend = errors.New("error fatal de envío")
	errCorrupt   = errors.New("bloque dañado")
)

type fatalSendError struct {
	msg string
}

func (e fatalSendError) Error() string { return e.msg }
func (e fatalSendError) Unwrap() error { return errFatalSend }

func (a *App) runSendV2(ctx context.Context, client *http.Client, base string, offer offerReq, initial offerResp, files []sendFile, t *Transfer) error {
	sid := initial.Session
	chunkSize := initial.ChunkSize
	doneSet := map[int]bool{}
	bitsMap := map[int]*chunkBitset{}

	applySync := func(resp offerResp) {
		sid = resp.Session
		if resp.ChunkSize > 0 {
			chunkSize = resp.ChunkSize
		}
		doneSet = map[int]bool{}
		for _, idx := range resp.Completed {
			doneSet[idx] = true
		}
		bitsMap = map[int]*chunkBitset{}
		var confirmed int64
		for i, f := range files {
			if doneSet[i] {
				confirmed += f.size
				continue
			}
			n := numChunks(f.size, chunkSize)
			bs := decodeChunkBitset(resp.ChunkBits[i], n)
			bitsMap[i] = bs
			confirmed += bs.receivedBytes(f.size, chunkSize)
		}
		t.done.Store(confirmed)
		t.filesDone.Store(int32(len(doneSet)))
		curSID := sid
		a.mu.Lock()
		t.cancelHook = func() { postCancel(client, base, curSID) }
		a.mu.Unlock()
		a.touch()
	}
	applySync(initial)

	// Reconecta automáticamente ante cortes temporales de red sin perder progreso.
	reconnect := func(lastErr error) error {
		deadline := time.Now().Add(reconnectMaxWait)
		delay := reconnectInitialDelay
		a.mu.Lock()
		t.Status = "reconnecting"
		t.Err = "Conexión interrumpida; reconectando automáticamente…"
		a.mu.Unlock()
		a.touch()

		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			if t.canceled.Load() || t.paused.Load() {
				return context.Canceled
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("no se pudo reconectar tras %d min (%v). El progreso quedó guardado: vuelve a intentar cuando regrese el internet", int(reconnectMaxWait.Minutes()), describeSendError(lastErr))
			}

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			if delay < reconnectMaxDelay {
				delay *= 2
				if delay > reconnectMaxDelay {
					delay = reconnectMaxDelay
				}
			}

			// 1. Intentar retomar la sesión actual (si el receptor sigue abierto)
			req, _ := http.NewRequestWithContext(ctx, "GET", base+"/v1/status/"+sid, nil)
			resp, err := client.Do(req)
			if err == nil {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
				resp.Body.Close()
				switch resp.StatusCode {
				case 200:
					var st offerResp
					if json.Unmarshal(raw, &st) == nil && st.Session != "" {
						applySync(st)
						a.mu.Lock()
						t.Status = "active"
						t.Err = ""
						a.mu.Unlock()
						a.touch()
						return nil
					}
				case 410:
					return errPeerCanceled
				case 404:
					// El receptor reinició o la sesión venció: re-ofertar con la misma TransferKey
					or, oerr := a.sendOfferRequest(ctx, client, base, offer)
					if oerr == nil {
						applySync(or)
						a.mu.Lock()
						t.Status = "active"
						t.Err = ""
						a.mu.Unlock()
						a.touch()
						return nil
					}
					if errors.Is(oerr, errFatalSend) || errors.Is(oerr, errPeerCanceled) {
						return oerr
					}
					lastErr = oerr
					continue
				}
			} else {
				lastErr = err
			}
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := a.uploadRemainingV2(ctx, client, base, sid, chunkSize, files, doneSet, bitsMap, t)
		if err == nil {
			// Todos los archivos completados: cerrar sesión
			req, _ := http.NewRequestWithContext(ctx, "POST", base+"/v1/finish/"+sid, nil)
			resp, ferr := client.Do(req)
			if ferr != nil {
				if rerr := reconnect(ferr); rerr != nil {
					return rerr
				}
				continue
			}
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return nil
			}
			if resp.StatusCode == 410 {
				return errPeerCanceled
			}
			if rerr := reconnect(fmt.Errorf("finish %d", resp.StatusCode)); rerr != nil {
				return rerr
			}
			continue
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, errPeerCanceled) || errors.Is(err, errFatalSend) {
			return err
		}
		if rerr := reconnect(err); rerr != nil {
			return rerr
		}
	}
}

func (a *App) sendOfferRequest(ctx context.Context, client *http.Client, base string, offer offerReq) (offerResp, error) {
	body, _ := json.Marshal(offer)
	req, _ := http.NewRequestWithContext(ctx, "POST", base+"/v1/offer", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return offerResp{}, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		var or offerResp
		if err := json.Unmarshal(raw, &or); err != nil || or.Session == "" {
			return offerResp{}, fatalSendError{"Respuesta inesperada del otro equipo"}
		}
		return or, nil
	case 403:
		return offerResp{}, fatalSendError{"rejected"}
	case 409:
		return offerResp{}, fatalSendError{"not_receiving"}
	case 507:
		var er errResp
		_ = json.Unmarshal(raw, &er)
		if er.Error != "" {
			return offerResp{}, fatalSendError{er.Error}
		}
		return offerResp{}, fatalSendError{"No hay suficiente espacio en el disco del otro equipo"}
	default:
		var er errResp
		_ = json.Unmarshal(raw, &er)
		msg := er.Error
		if msg == "" {
			msg = resp.Status
		}
		return offerResp{}, fmt.Errorf("el otro equipo respondió: %s", msg)
	}
}

func (a *App) uploadRemainingV2(ctx context.Context, client *http.Client, base, sid string, chunkSize int64, files []sendFile, doneSet map[int]bool, bitsMap map[int]*chunkBitset, t *Transfer) error {
	workers := transferChunkWorkers
	if workers < 1 {
		workers = 1
	}

	// Separar archivos grandes (> 1 bloque) y pequeños (<= 1 bloque) para paralelizar ambos casos
	// sin abrir más de `workers` descriptores de archivo a la vez.
	var smallIdx []int
	for i, f := range files {
		if doneSet[i] {
			continue
		}
		if numChunks(f.size, chunkSize) <= 1 {
			smallIdx = append(smallIdx, i)
			continue
		}
		if err := a.uploadLargeFileV2(ctx, client, base, sid, chunkSize, i, f, bitsMap[i], workers, t); err != nil {
			return err
		}
		doneSet[i] = true
		t.filesDone.Add(1)
		a.touch()
	}

	if len(smallIdx) == 0 {
		return nil
	}
	return a.uploadSmallBatchV2(ctx, client, base, sid, chunkSize, files, smallIdx, doneSet, bitsMap, workers, t)
}

func (a *App) uploadLargeFileV2(ctx context.Context, client *http.Client, base, sid string, chunkSize int64, idx int, f sendFile, bs *chunkBitset, workers int, t *Transfer) error {
	fh, err := os.Open(f.abs)
	if err != nil {
		return fatalSendError{fmt.Sprintf("No pude leer «%s»: %v", filepath.Base(f.abs), err)}
	}
	defer fh.Close()

	a.mu.Lock()
	t.Current = f.rel
	a.mu.Unlock()
	a.touch()

	totalChunks := numChunks(f.size, chunkSize)
	if bs == nil {
		bs = newChunkBitset(totalChunks)
	}

	var missing []int
	for c := 0; c < totalChunks; c++ {
		if !bs.has(c) {
			missing = append(missing, c)
		}
	}

	if len(missing) > 0 {
		runCtx, cancelRun := context.WithCancel(ctx)
		defer cancelRun()

		jobs := make(chan int, workers*2)
		var firstErr error
		var errOnce sync.Once
		setErr := func(e error) {
			errOnce.Do(func() {
				firstErr = e
				cancelRun()
			})
		}

		wCount := workers
		if len(missing) < wCount {
			wCount = len(missing)
		}

		var wg sync.WaitGroup
		for w := 0; w < wCount; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				buf := make([]byte, chunkSize)
				for cidx := range jobs {
					if runCtx.Err() != nil {
						return
					}
					clen := chunkLength(f.size, chunkSize, cidx)
					slice := buf[:clen]
					off := int64(cidx) * chunkSize
					if _, rerr := fh.ReadAt(slice, off); rerr != nil && !errors.Is(rerr, io.EOF) {
						setErr(fatalSendError{fmt.Sprintf("No pude leer «%s»: %v", filepath.Base(f.abs), rerr)})
						return
					}
					var uerr error
					for attempt := 0; attempt < 3; attempt++ {
						uerr = a.uploadOneChunk(runCtx, client, base, sid, idx, cidx, slice, t)
						if !errors.Is(uerr, errCorrupt) {
							break
						}
					}
					if uerr != nil {
						setErr(uerr)
						return
					}
				}
			}()
		}

	feed:
		for _, cidx := range missing {
			select {
			case jobs <- cidx:
			case <-runCtx.Done():
				break feed
			}
		}
		close(jobs)
		wg.Wait()
		if firstErr != nil {
			return firstErr
		}
	}

	return a.sendFileDone(ctx, client, base, sid, idx)
}

func (a *App) uploadSmallBatchV2(ctx context.Context, client *http.Client, base, sid string, chunkSize int64, files []sendFile, indices []int, doneSet map[int]bool, bitsMap map[int]*chunkBitset, workers int, t *Transfer) error {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	jobs := make(chan int, workers*2)
	var mu sync.Mutex
	var firstErr error
	var errOnce sync.Once
	setErr := func(e error) {
		errOnce.Do(func() {
			firstErr = e
			cancelRun()
		})
	}

	wCount := workers
	if len(indices) < wCount {
		wCount = len(indices)
	}

	var wg sync.WaitGroup
	for w := 0; w < wCount; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if runCtx.Err() != nil {
					return
				}
				f := files[idx]
				a.mu.Lock()
				t.Current = f.rel
				a.mu.Unlock()
				a.touch()

				if f.size > 0 {
					bs := bitsMap[idx]
					if bs == nil || !bs.has(0) {
						data, rerr := os.ReadFile(f.abs)
						if rerr != nil {
							setErr(fatalSendError{fmt.Sprintf("No pude leer «%s»: %v", filepath.Base(f.abs), rerr)})
							return
						}
						if int64(len(data)) != f.size {
							setErr(fatalSendError{fmt.Sprintf("El archivo «%s» cambió mientras se enviaba", filepath.Base(f.abs))})
							return
						}
						var uerr error
						for attempt := 0; attempt < 3; attempt++ {
							uerr = a.uploadOneChunk(runCtx, client, base, sid, idx, 0, data, t)
							if !errors.Is(uerr, errCorrupt) {
								break
							}
						}
						if uerr != nil {
							setErr(uerr)
							return
						}
					}
				}
				if derr := a.sendFileDone(runCtx, client, base, sid, idx); derr != nil {
					setErr(derr)
					return
				}
				mu.Lock()
				doneSet[idx] = true
				mu.Unlock()
				t.filesDone.Add(1)
				a.touch()
			}
		}()
	}

feed:
	for _, idx := range indices {
		select {
		case jobs <- idx:
		case <-runCtx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	return firstErr
}

func (a *App) uploadOneChunk(ctx context.Context, client *http.Client, base, sid string, idx, cidx int, data []byte, t *Transfer) error {
	sum := sha256.Sum256(data)
	pr := &chunkProgressReader{ctx: ctx, r: bytes.NewReader(data), t: t, a: a}
	req, err := http.NewRequestWithContext(ctx, "PUT", fmt.Sprintf("%s/v1/chunk/%s/%d/%d", base, sid, idx, cidx), pr)
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Chunk-SHA256", hex.EncodeToString(sum[:]))

	resp, err := client.Do(req)
	if err != nil {
		t.done.Add(-pr.sent.Swap(0))
		return err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()

	switch resp.StatusCode {
	case 200:
		return nil
	case 410:
		t.done.Add(-pr.sent.Swap(0))
		return errPeerCanceled
	case 422:
		t.done.Add(-pr.sent.Swap(0))
		return errCorrupt
	case 507:
		t.done.Add(-pr.sent.Swap(0))
		var er errResp
		_ = json.Unmarshal(raw, &er)
		if er.Error != "" {
			return fatalSendError{er.Error}
		}
		return fatalSendError{"El disco del otro equipo se quedó sin espacio"}
	default:
		t.done.Add(-pr.sent.Swap(0))
		return fmt.Errorf("error subiendo bloque %d (%d)", cidx, resp.StatusCode)
	}
}

func (a *App) sendFileDone(ctx context.Context, client *http.Client, base, sid string, idx int) error {
	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/v1/file-done/%s/%d", base, sid, idx), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		return nil
	case 410:
		return errPeerCanceled
	default:
		var er errResp
		_ = json.Unmarshal(raw, &er)
		if er.Error != "" {
			return fmt.Errorf("%s (%d)", er.Error, resp.StatusCode)
		}
		return fmt.Errorf("no se pudo cerrar el archivo %d (%d)", idx, resp.StatusCode)
	}
}

func formatBytesShort(n uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
