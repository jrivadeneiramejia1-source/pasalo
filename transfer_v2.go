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

	"github.com/klauspost/compress/zstd"
)

const (
	protocolVersion     = 3
	defaultChunkSize    = 8 << 20 // 8 MiB en LAN (2 TB = 262,144 bloques → bitset de 32 KB)
	wanChunkSize        = 1 << 20 // 1 MiB en WAN/P2P: satura las 4 conexiones QUIC desde archivos de 4 MiB y reduce cola final
	minChunkSize        = 64 << 10
	maxChunkSize        = 32 << 20
	defaultChunkWorkers = 4
	wanChunkWorkers     = 8
	wanSmallWorkers     = 12
	zstdMinChunkBytes   = 4 << 10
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

// ---------------------------------------------------------------- compresión Zstd inteligente y pools de búfer

var incompressibleExt = map[string]bool{
	".mp4": true, ".mkv": true, ".mov": true, ".avi": true, ".webm": true,
	".m4v": true, ".wmv": true, ".flv": true, ".3gp": true,
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true,
	".heic": true, ".heif": true, ".avif": true,
	".zip": true, ".rar": true, ".7z": true, ".gz": true, ".tgz": true,
	".bz2": true, ".xz": true, ".zst": true, ".lz4": true,
	".mp3": true, ".aac": true, ".m4a": true, ".ogg": true, ".opus": true,
	".flac": true, ".wma": true,
	".docx": true, ".xlsx": true, ".pptx": true, ".odt": true, ".ods": true,
	".odp": true, ".epub": true,
	".apk": true, ".ipa": true, ".jar": true, ".whl": true, ".deb": true,
	".rpm": true, ".dmg": true, ".pkg": true,
}

func shouldTryCompress(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		return true
	}
	return !incompressibleExt[ext]
}

var zstdEncPool = sync.Pool{
	New: func() any {
		enc, _ := zstd.NewWriter(nil,
			zstd.WithEncoderLevel(zstd.SpeedFastest),
			zstd.WithEncoderConcurrency(1),
		)
		return enc
	},
}

var zstdDecPool = sync.Pool{
	New: func() any {
		dec, _ := zstd.NewReader(nil,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxMemory(64<<20),
		)
		return dec
	},
}

func zstdEncode(src []byte) []byte {
	enc, _ := zstdEncPool.Get().(*zstd.Encoder)
	if enc == nil {
		return nil
	}
	defer zstdEncPool.Put(enc)
	return enc.EncodeAll(src, make([]byte, 0, len(src)/2+64))
}

// zstdDecodeExact descomprime src exactamente en dst (len(dst) == wantLen) sin
// permitir bombas de compresión ni asignaciones mayores a wantLen.
func zstdDecodeExact(src, dst []byte) error {
	dec, _ := zstdDecPool.Get().(*zstd.Decoder)
	if dec == nil {
		return errors.New("decodificador zstd no disponible")
	}
	defer zstdDecPool.Put(dec)
	if err := dec.Reset(bytes.NewReader(src)); err != nil {
		return err
	}
	if _, err := io.ReadFull(dec, dst); err != nil {
		return err
	}
	var extra [1]byte
	if n, err := dec.Read(extra[:]); n != 0 || (err != nil && !errors.Is(err, io.EOF)) {
		return errors.New("tamaño descomprimido excede el bloque esperado")
	}
	return nil
}

var (
	chunkBufWanPool = sync.Pool{New: func() any { b := make([]byte, wanChunkSize); return &b }}
	chunkBuf8MPool  = sync.Pool{New: func() any { b := make([]byte, defaultChunkSize); return &b }}
)

func getChunkBuf(n int64) ([]byte, func()) {
	switch {
	case n > 256<<10 && n <= wanChunkSize:
		p := chunkBufWanPool.Get().(*[]byte)
		return (*p)[:n], func() { chunkBufWanPool.Put(p) }
	case n > wanChunkSize && n <= defaultChunkSize:
		p := chunkBuf8MPool.Get().(*[]byte)
		return (*p)[:n], func() { chunkBuf8MPool.Put(p) }
	default:
		return make([]byte, n), func() {}
	}
}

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

// ---------------------------------------------------------------- endpoints servidor v2/v3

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
	enc := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Chunk-Encoding")))
	switch enc {
	case "":
		if r.ContentLength != wantLen {
			writeJSON(w, 400, errResp{"tamaño de bloque inesperado"})
			return
		}
	case "zstd":
		if r.ContentLength <= 0 || r.ContentLength > wantLen+4096 {
			writeJSON(w, 400, errResp{"tamaño de bloque comprimido inesperado"})
			return
		}
	default:
		writeJSON(w, 400, errResp{"compresión de bloque no soportada"})
		return
	}
	wantHash := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Chunk-SHA256")))
	if len(wantHash) != 64 {
		writeJSON(w, 400, errResp{"falta suma de verificación del bloque"})
		return
	}
	wantFinalize := r.Header.Get("X-Finalize") == "1" && totalChunks == 1 && cidx == 0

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
		writeJSON(w, 200, map[string]bool{"ok": true, "finalized": true})
		return
	}
	s.mu.Unlock()
	s.bump()

	a.mu.Lock()
	s.t.Current = s.files[idx].Name
	a.mu.Unlock()

	rc := http.NewResponseController(w)
	ar := &activityReader{r: r.Body, s: s, rc: rc, t: s.t, a: a}

	buf, putBuf := getChunkBuf(wantLen)
	defer putBuf()

	if enc == "zstd" {
		wireBuf, putWire := getChunkBuf(r.ContentLength)
		_, rerr := io.ReadFull(ar, wireBuf)
		if rerr != nil {
			putWire()
			s.t.done.Add(-ar.written)
			if s.t.canceled.Load() {
				writeJSON(w, 410, errResp{"cancelado"})
				return
			}
			writeJSON(w, 499, errResp{describeRecvError(rerr)})
			return
		}
		derr := zstdDecodeExact(wireBuf, buf)
		putWire()
		if derr != nil {
			s.t.done.Add(-ar.written)
			writeJSON(w, 422, errResp{"bloque comprimido dañado en el tránsito"})
			return
		}
	} else {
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
	} else if diff := wantLen - ar.written; diff != 0 {
		// bloque llegó comprimido: completar conteo hasta el tamaño lógico real
		s.t.done.Add(diff)
	}
	if !wantFinalize && time.Since(s.lastPersist) >= 2*time.Second {
		s.lastPersist = time.Now()
		toSave = s.buildResumeRecordLocked()
	}
	s.mu.Unlock()
	if toSave != nil {
		a.saveResume(toSave)
	}

	if wantFinalize {
		if code, msg := a.finalizeFile(s, idx); code != 200 {
			writeJSON(w, code, errResp{msg})
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true, "finalized": true})
		return
	}

	a.touchProgress()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *App) finalizeFile(s *recvSession, idx int) (int, string) {
	s.mu.Lock()
	if s.t.canceled.Load() {
		s.mu.Unlock()
		return 410, "cancelado"
	}
	if s.finished {
		s.mu.Unlock()
		return 404, "sesión expirada"
	}
	if _, already := s.saved[idx]; already {
		s.mu.Unlock()
		return 200, ""
	}
	if s.inFlight[idx] {
		s.mu.Unlock()
		return 409, "archivo finalizando en otro intento"
	}
	totalChunks := numChunks(s.files[idx].Size, s.chunkSize)
	if totalChunks > 0 {
		bs := s.bits[idx]
		if bs == nil || !bs.complete(totalChunks) {
			s.mu.Unlock()
			return 409, "faltan bloques de este archivo"
		}
	}
	s.inFlight[idx] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inFlight, idx)
		s.mu.Unlock()
	}()
	s.bump()

	final, err := s.targetPath(idx)
	if err != nil {
		return 400, err.Error()
	}
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return 500, "No pude crear la carpeta: " + err.Error()
	}

	var part string
	if totalChunks == 0 {
		part, err = s.partPath(idx)
		if err != nil {
			return 400, err.Error()
		}
		if err := os.WriteFile(part, nil, 0o644); err != nil {
			return 500, "No pude crear el archivo vacío: " + err.Error()
		}
	} else {
		part, err = s.closePart(idx)
		if err != nil {
			return 500, "No pude cerrar el archivo temporal: " + err.Error()
		}
	}

	if s.t.canceled.Load() {
		_ = os.Remove(part)
		return 410, "cancelado"
	}

	final, err = moveUnique(part, final)
	if err != nil {
		return 500, "No pude terminar de guardar el archivo: " + err.Error()
	}
	if mt := s.files[idx].MTime; mt > 0 {
		tm := time.Unix(mt, 0)
		_ = os.Chtimes(final, tm, tm)
	}

	var rec *resumeRecord
	s.mu.Lock()
	s.saved[idx] = final
	delete(s.bits, idx)
	if len(s.files) <= 10 || time.Since(s.lastPersist) >= 500*time.Millisecond {
		rec = s.buildResumeRecordLocked()
		s.lastPersist = time.Now()
	}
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
	if len(s.files) <= 10 {
		a.touch()
	} else {
		a.touchProgress()
	}
	return 200, ""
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
	if code, msg := a.finalizeFile(s, idx); code != 200 {
		writeJSON(w, code, errResp{msg})
		return
	}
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
		Proto:     protocolVersion,
		ChunkSize: s.chunkSize,
		Completed: completed,
		ChunkBits: chunkBits,
	})
}

// ---------------------------------------------------------------- cliente v2/v3 (bloques paralelos + Zstd + 1-RTT + reconexión)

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
		p.a.touchProgress()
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

func (a *App) runSendV2(ctx context.Context, client *http.Client, base string, offer offerReq, initial offerResp, files []sendFile, isWAN bool, t *Transfer) error {
	sid := initial.Session
	chunkSize := initial.ChunkSize
	peerProto := initial.Proto
	doneSet := map[int]bool{}
	bitsMap := map[int]*chunkBitset{}

	applySync := func(resp offerResp) {
		sid = resp.Session
		if resp.ChunkSize > 0 {
			chunkSize = resp.ChunkSize
		}
		if resp.Proto > 0 {
			peerProto = resp.Proto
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
		err := a.uploadRemainingV2(ctx, client, base, sid, chunkSize, files, doneSet, bitsMap, isWAN, peerProto, t)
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

func (a *App) uploadRemainingV2(ctx context.Context, client *http.Client, base, sid string, chunkSize int64, files []sendFile, doneSet map[int]bool, bitsMap map[int]*chunkBitset, isWAN bool, peerProto int, t *Transfer) error {
	largeWorkers := transferChunkWorkers
	smallWorkers := transferChunkWorkers
	if isWAN && transferChunkWorkers == defaultChunkWorkers {
		largeWorkers = wanChunkWorkers
		smallWorkers = wanSmallWorkers
	}
	if largeWorkers < 1 {
		largeWorkers = 1
	}
	if smallWorkers < 1 {
		smallWorkers = 1
	}

	useZstd := isWAN && peerProto >= 3
	singleRTT := peerProto >= 3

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
		if err := a.uploadLargeFileV2(ctx, client, base, sid, chunkSize, i, f, bitsMap[i], largeWorkers, useZstd, t); err != nil {
			return err
		}
		doneSet[i] = true
		t.filesDone.Add(1)
		a.touch()
	}

	if len(smallIdx) == 0 {
		return nil
	}
	return a.uploadSmallBatchV2(ctx, client, base, sid, chunkSize, files, smallIdx, doneSet, bitsMap, smallWorkers, useZstd, singleRTT, t)
}

func (a *App) uploadLargeFileV2(ctx context.Context, client *http.Client, base, sid string, chunkSize int64, idx int, f sendFile, bs *chunkBitset, workers int, useZstd bool, t *Transfer) error {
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

		fileCompressible := useZstd && shouldTryCompress(f.rel)
		var incompressible atomic.Bool

		wCount := workers
		if len(missing) < wCount {
			wCount = len(missing)
		}

		var wg sync.WaitGroup
		for w := 0; w < wCount; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				buf, putBuf := getChunkBuf(chunkSize)
				defer putBuf()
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
					tryComp := fileCompressible && !incompressible.Load()
					var uerr error
					var shrunk bool
					for attempt := 0; attempt < 3; attempt++ {
						_, shrunk, uerr = a.uploadOneChunkOpts(runCtx, client, base, sid, idx, cidx, slice, tryComp, false, t)
						if !errors.Is(uerr, errCorrupt) {
							break
						}
					}
					if uerr != nil {
						setErr(uerr)
						return
					}
					if tryComp && !shrunk && clen >= zstdMinChunkBytes {
						// Este archivo no comprime bien (<8% ahorro): saltar Zstd en los bloques restantes.
						incompressible.Store(true)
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

func (a *App) uploadSmallBatchV2(ctx context.Context, client *http.Client, base, sid string, chunkSize int64, files []sendFile, indices []int, doneSet map[int]bool, bitsMap map[int]*chunkBitset, workers int, useZstd, singleRTT bool, t *Transfer) error {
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
				a.touchProgress()

				alreadyFinalized := false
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
						tryComp := useZstd && shouldTryCompress(f.rel)
						var uerr error
						for attempt := 0; attempt < 3; attempt++ {
							alreadyFinalized, _, uerr = a.uploadOneChunkOpts(runCtx, client, base, sid, idx, 0, data, tryComp, singleRTT, t)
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
				if !alreadyFinalized {
					if derr := a.sendFileDone(runCtx, client, base, sid, idx); derr != nil {
						setErr(derr)
						return
					}
				}
				mu.Lock()
				doneSet[idx] = true
				mu.Unlock()
				t.filesDone.Add(1)
				a.touchProgress()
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
	a.touch()
	return firstErr
}

func (a *App) uploadOneChunk(ctx context.Context, client *http.Client, base, sid string, idx, cidx int, data []byte, t *Transfer) error {
	_, _, err := a.uploadOneChunkOpts(ctx, client, base, sid, idx, cidx, data, false, false, t)
	return err
}

func (a *App) uploadOneChunkOpts(ctx context.Context, client *http.Client, base, sid string, idx, cidx int, data []byte, tryCompress, finalize bool, t *Transfer) (finalized bool, compressed bool, err error) {
	sum := sha256.Sum256(data)
	wire := data
	encHdr := ""
	if tryCompress && len(data) >= zstdMinChunkBytes {
		if comp := zstdEncode(data); len(comp) > 0 && len(comp) < (len(data)*92)/100 {
			wire = comp
			encHdr = "zstd"
			compressed = true
		}
	}

	pr := &chunkProgressReader{ctx: ctx, r: bytes.NewReader(wire), t: t, a: a}
	req, err := http.NewRequestWithContext(ctx, "PUT", fmt.Sprintf("%s/v1/chunk/%s/%d/%d", base, sid, idx, cidx), pr)
	if err != nil {
		return false, compressed, err
	}
	req.ContentLength = int64(len(wire))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Chunk-SHA256", hex.EncodeToString(sum[:]))
	if encHdr != "" {
		req.Header.Set("X-Chunk-Encoding", encHdr)
	}
	if finalize {
		req.Header.Set("X-Finalize", "1")
	}

	resp, err := client.Do(req)
	if err != nil {
		t.done.Add(-pr.sent.Swap(0))
		return false, compressed, err
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()

	switch resp.StatusCode {
	case 200:
		if diff := int64(len(data)) - pr.sent.Load(); diff != 0 {
			t.done.Add(diff)
		}
		var cr struct {
			Ok        bool `json:"ok"`
			Finalized bool `json:"finalized"`
		}
		_ = json.Unmarshal(raw, &cr)
		return cr.Finalized, compressed, nil
	case 410:
		t.done.Add(-pr.sent.Swap(0))
		return false, compressed, errPeerCanceled
	case 422:
		t.done.Add(-pr.sent.Swap(0))
		return false, compressed, errCorrupt
	case 507:
		t.done.Add(-pr.sent.Swap(0))
		var er errResp
		_ = json.Unmarshal(raw, &er)
		if er.Error != "" {
			return false, compressed, fatalSendError{er.Error}
		}
		return false, compressed, fatalSendError{"El disco del otro equipo se quedó sin espacio"}
	default:
		t.done.Add(-pr.sent.Swap(0))
		return false, compressed, fmt.Errorf("error subiendo bloque %d (%d)", cidx, resp.StatusCode)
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
