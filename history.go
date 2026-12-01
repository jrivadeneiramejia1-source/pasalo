package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var historyMu sync.Mutex

type historyEntry struct {
	ID        string `json:"id"`
	Dir       string `json:"dir"`
	Peer      string `json:"peer"`
	DeviceID  string `json:"deviceId,omitempty"`
	Status    string `json:"status"`
	Err       string `json:"err,omitempty"`
	Total     int64  `json:"total"`
	Done      int64  `json:"done"`
	Files     int    `json:"files"`
	FilesDone int    `json:"filesDone"`
	Dest      string `json:"dest,omitempty"`
	Reveal    string `json:"reveal,omitempty"`
	Started   int64  `json:"started"`
	Ended     int64  `json:"ended"`
}

func historyPath(dir string) string {
	return filepath.Join(dir, "history.json")
}

// loadHistory recupera las transferencias finalizadas guardadas en sesiones anteriores.
func loadHistory(dir string) []*Transfer {
	b, err := os.ReadFile(historyPath(dir))
	if err != nil || len(b) == 0 {
		return nil
	}
	var entries []historyEntry
	if err := json.Unmarshal(b, &entries); err != nil {
		return nil
	}
	out := make([]*Transfer, 0, min(len(entries), maxHistory))
	for _, e := range entries {
		if e.ID == "" || e.Dir == "" || isRunningStatus(e.Status) || e.Status == "paused" {
			continue
		}
		t := &Transfer{
			ID:       e.ID,
			Dir:      e.Dir,
			Peer:     e.Peer,
			DeviceID: e.DeviceID,
			Status:   e.Status,
			Err:      e.Err,
			Total:    e.Total,
			Files:    e.Files,
			Dest:     e.Dest,
			Reveal:   e.Reveal,
		}
		if e.Started > 0 {
			t.Started = time.UnixMilli(e.Started)
		}
		if e.Ended > 0 {
			t.Ended = time.UnixMilli(e.Ended)
		}
		t.done.Store(e.Done)
		t.filesDone.Store(int32(e.FilesDone))
		out = append(out, t)
		if len(out) >= maxHistory {
			break
		}
	}
	return out
}

// saveHistory persiste de forma atómica el historial de transferencias terminadas.
func saveHistory(dir string, transfers []*Transfer) {
	if dir == "" {
		return
	}
	entries := make([]historyEntry, 0, len(transfers))
	for _, t := range transfers {
		if t == nil || isRunningStatus(t.Status) || t.Status == "paused" {
			continue
		}
		var started, ended int64
		if !t.Started.IsZero() {
			started = t.Started.UnixMilli()
		}
		if !t.Ended.IsZero() {
			ended = t.Ended.UnixMilli()
		}
		entries = append(entries, historyEntry{
			ID:        t.ID,
			Dir:       t.Dir,
			Peer:      t.Peer,
			DeviceID:  t.DeviceID,
			Status:    t.Status,
			Err:       t.Err,
			Total:     t.Total,
			Done:      t.done.Load(),
			Files:     t.Files,
			FilesDone: int(t.filesDone.Load()),
			Dest:      t.Dest,
			Reveal:    t.Reveal,
			Started:   started,
			Ended:     ended,
		})
		if len(entries) >= maxHistory {
			break
		}
	}
	b, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return
	}
	historyMu.Lock()
	defer historyMu.Unlock()
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return
	}
	p := historyPath(dir)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, p)
}
