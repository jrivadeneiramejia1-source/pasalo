package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	maxNotes     = 25
	maxNoteBytes = 64 << 10 // 64 KiB por mensaje de texto rápido
)

// QuickNote representa un texto o enlace rápido compartido entre equipos o con el celular.
type QuickNote struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	Text    string `json:"text"`
	Dir     string `json:"dir"` // "recv" | "sent" | "mobile"
	Created int64  `json:"created"`
}

type textReq struct {
	From peerInfo `json:"from"`
	Text string   `json:"text"`
}

func (a *App) addNote(from, text, dir string) (QuickNote, error) {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return QuickNote{}, errors.New("escribe o pega un texto antes de enviarlo")
	}
	if len(clean) > maxNoteBytes {
		return QuickNote{}, errors.New("el texto supera el límite de 64 KB")
	}
	note := QuickNote{
		ID:      randomID(6),
		From:    strings.TrimSpace(from),
		Text:    clean,
		Dir:     dir,
		Created: time.Now().UnixMilli(),
	}
	if note.From == "" {
		note.From = "Equipo"
	}
	a.mu.Lock()
	a.notes = append([]QuickNote{note}, a.notes...)
	if len(a.notes) > maxNotes {
		a.notes = a.notes[:maxNotes]
	}
	a.mu.Unlock()
	a.touch()
	return note, nil
}

func (a *App) removeNote(id string) {
	a.mu.Lock()
	out := a.notes[:0]
	for _, n := range a.notes {
		if n.ID != id {
			out = append(out, n)
		}
	}
	a.notes = out
	a.mu.Unlock()
	a.touch()
}

func (a *App) clearNotes() {
	a.mu.Lock()
	a.notes = nil
	a.mu.Unlock()
	a.touch()
}

// handleText recibe un mensaje de texto o enlace rápido desde otro equipo Pásalo.
func (a *App) handleText(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	receiving := a.receiving
	a.mu.Unlock()
	if !receiving {
		writeJSON(w, 409, errResp{"not_receiving"})
		return
	}
	var req textReq
	if err := json.NewDecoder(io.LimitReader(r.Body, maxNoteBytes+4096)).Decode(&req); err != nil {
		writeJSON(w, 400, errResp{"texto inválido"})
		return
	}
	from := strings.TrimSpace(req.From.Name)
	if from == "" {
		from = "Otro equipo"
	}
	if _, err := a.addNote(from, req.Text, "recv"); err != nil {
		writeJSON(w, 400, errResp{err.Error()})
		return
	}
	a.window().Attention()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// sendTextToDevice envía un texto o enlace rápido a un equipo descubierto (LAN, Código P2P o Tailscale).
func (a *App) sendTextToDevice(deviceID, text string) error {
	clean := strings.TrimSpace(text)
	if clean == "" {
		return errors.New("escribe o pega un texto antes de enviarlo")
	}
	if len(clean) > maxNoteBytes {
		return errors.New("el texto supera el límite de 64 KB")
	}
	a.mu.Lock()
	dev := a.devices[deviceID]
	if dev == nil {
		a.mu.Unlock()
		return errors.New("ese equipo ya no aparece; pulsa Recibir en él y vuelve a intentar")
	}
	devCopy := *dev
	a.mu.Unlock()

	cl := a.peerClientFor(devCopy)
	if tr, ok := cl.Transport.(*http.Transport); ok {
		defer tr.CloseIdleConnections()
	}
	base := fmt.Sprintf("https://%s", net.JoinHostPort(devCopy.Addr, strconv.Itoa(devCopy.Port)))
	body, _ := json.Marshal(textReq{From: a.selfInfo(), Text: clean})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/text", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("no pude enviar el texto a %s: %v", devCopy.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 409 {
		return fmt.Errorf("%s no está en modo Recibir", devCopy.Name)
	}
	if resp.StatusCode == 404 {
		return fmt.Errorf("%s tiene una versión anterior de Pásalo que aún no recibe texto rápido (actualízala a v2.5.0+)", devCopy.Name)
	}
	if resp.StatusCode != 200 {
		var er errResp
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&er)
		if er.Error != "" {
			return errors.New(er.Error)
		}
		return fmt.Errorf("error enviando texto (%d)", resp.StatusCode)
	}
	_, _ = a.addNote("Para "+devCopy.Name, clean, "sent")
	return nil
}
