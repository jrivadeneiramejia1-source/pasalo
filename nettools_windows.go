//go:build windows

package main

import (
	"errors"
	"os/exec"
	"time"
)

func hotspotSupported() bool { return true }

// runHotspot corre el script con Windows PowerShell (5.1), que es el que entiende las funciones de Windows 10/11.
func runHotspot(action string) (string, error) {
	return runPowerShell(hotspotScript(action), 60*time.Second)
}

// openBluetooth abre el asistente de Bluetooth de Windows (fsquirt) o los ajustes para emparejar.
// El asistente es de Windows: ahí se eligen los archivos y el teléfono. Por Bluetooth todo es lento
// (del orden de 100 a 300 KB/s): sirve para fotos y documentos, no para películas.
func openBluetooth(action string) error {
	switch action {
	case "settings":
		return exec.Command("explorer.exe", "ms-settings:bluetooth").Start()
	case "send":
		return startBluetoothWizard("-send")
	}
	return startBluetoothWizard("-receive")
}

func startBluetoothWizard(arg string) error {
	p, err := exec.LookPath("fsquirt.exe")
	if err != nil {
		return errors.New("este Windows no trae el asistente de Bluetooth. Usa Configuración → Bluetooth y dispositivos → Enviar o recibir archivos por Bluetooth")
	}
	return exec.Command(p, arg).Start()
}
