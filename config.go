package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// TrustedPeer representa un equipo de confianza identificado por su huella TLS SHA-256.
type TrustedPeer struct {
	FP      string `json:"fp"`
	Name    string `json:"name"`
	AddedAt int64  `json:"addedAt"`
}

// Config se guarda en la carpeta de datos del usuario (%AppData%\Pasalo o Application Support/Pasalo).
type Config struct {
	DeviceID      string        `json:"deviceId"`
	DeviceName    string        `json:"deviceName"`
	DestDir       string        `json:"destDir"`
	AskConfirm    bool          `json:"askConfirm"`
	RemoteEnabled bool          `json:"remoteEnabled,omitempty"`
	MaxSpeedMBps  int           `json:"maxSpeedMBps,omitempty"`
	MuteSound     bool          `json:"muteSound,omitempty"`
	TrustedPeers  []TrustedPeer `json:"trustedPeers,omitempty"`
}

func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func defaultDeviceName() string {
	h, err := os.Hostname()
	if err != nil {
		return "Mi equipo"
	}
	return cleanDeviceHostname(h)
}

func loadConfig(dir string) Config {
	cfg := Config{AskConfirm: true}
	if b, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	if cfg.DeviceID == "" {
		cfg.DeviceID = randomID(8)
	}
	if strings.TrimSpace(cfg.DeviceName) == "" {
		cfg.DeviceName = defaultDeviceName()
	}
	if cfg.DestDir == "" {
		cfg.DestDir = knownFolder("downloads")
	}
	return cfg
}

func saveConfig(dir string, cfg Config) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	tmp := filepath.Join(dir, "config.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "config.json"))
}

func dataDirectory(override string) string {
	if override != "" {
		return override
	}
	if v := os.Getenv("PASALO_DATA"); v != "" {
		return v
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "Pasalo")
}

// FolderOption es un acceso rápido a una carpeta de destino.
type FolderOption struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

func destOptions() []FolderOption {
	list := []struct{ key, label string }{
		{"downloads", "Descargas"},
		{"desktop", "Escritorio"},
		{"documents", "Documentos"},
		{"videos", "Videos"},
		{"pictures", "Imágenes"},
	}
	out := make([]FolderOption, 0, len(list))
	for _, it := range list {
		p := knownFolder(it.key)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out = append(out, FolderOption{Key: it.key, Label: it.label, Path: p})
		}
	}
	return out
}

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return os.TempDir()
	}
	return h
}

func fallbackFolder(key string) string {
	names := map[string]string{
		"downloads": "Downloads",
		"desktop":   "Desktop",
		"documents": "Documents",
		"videos":    "Videos",
		"pictures":  "Pictures",
	}
	if n, ok := names[key]; ok {
		return filepath.Join(homeDir(), n)
	}
	return homeDir()
}
