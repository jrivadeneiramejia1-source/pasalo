//go:build !windows

package main

import (
	"errors"
	"os"
)

// Fuera de Windows no hay zona Wi-Fi ni asistente de Bluetooth de Windows. Para ver cómo se ve la pantalla
// en pruebas y capturas, PASALO_FAKE_HOTSPOT=1 simula una zona Wi-Fi.
func hotspotSupported() bool { return os.Getenv("PASALO_FAKE_HOTSPOT") != "" }

func runHotspot(action string) (string, error) {
	switch action {
	case "start", "read":
		if os.Getenv("PASALO_FAKE_HOTSPOT") == "on" || action == "start" {
			return "OK|Pasalo-PC-1234|clave-de-prueba", nil
		}
	}
	return "OFF", nil
}

func openBluetooth(action string) error {
	if os.Getenv("PASALO_FAKE_HOTSPOT") != "" {
		return nil
	}
	return errors.New("el Bluetooth de Windows solo existe en Windows")
}
