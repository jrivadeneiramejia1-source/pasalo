package main

import (
	"encoding/json"
	"strings"
)

// filterLaunchArgs elimina argumentos internos de macOS LaunchServices (-psn_...)
// antes de pasar los argumentos a flag.Parse.
func filterLaunchArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, 0, len(args))
	out = append(out, args[0])
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-psn_") {
			continue
		}
		out = append(out, a)
	}
	return out
}

// parseClipboardPathsJSON decodifica el arreglo JSON de rutas devuelto por JXA/NSPasteboard.
func parseClipboardPathsJSON(raw []byte) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	var items []string
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return nil
	}
	const maxItems = 5000
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, p := range items {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

// cleanDeviceHostname normaliza el nombre del equipo (en macOS quita el sufijo ".local").
func cleanDeviceHostname(host string) string {
	h := strings.TrimSpace(host)
	if len(h) >= 6 && strings.EqualFold(h[len(h)-6:], ".local") {
		h = strings.TrimSpace(h[:len(h)-6])
	}
	if h == "" {
		return "Mi equipo"
	}
	return h
}
