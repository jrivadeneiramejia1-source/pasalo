package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Herramientas para cuando los equipos NO comparten una Wi-Fi: crear una red propia
// (zona Wi-Fi de Windows, como hace ShareIt) y abrir el envío por Bluetooth de Windows.

// HotspotView es lo que la interfaz ve de la zona Wi-Fi de este computador.
type HotspotView struct {
	Supported bool   `json:"supported"`
	Busy      bool   `json:"busy"`
	On        bool   `json:"on"`
	SSID      string `json:"ssid,omitempty"`
	Pass      string `json:"pass,omitempty"`
	WifiQR    string `json:"wifiQr,omitempty"` // texto del código QR que el teléfono lee para entrar a la red
}

// wifiQRText arma el texto estándar de los códigos QR de Wi-Fi (la cámara del teléfono ofrece conectarse).
func wifiQRText(ssid, pass string) string {
	esc := func(s string) string {
		r := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, `:`, `\:`, `"`, `\"`)
		return r.Replace(s)
	}
	if pass == "" {
		return "WIFI:T:nopass;S:" + esc(ssid) + ";;"
	}
	return "WIFI:T:WPA;S:" + esc(ssid) + ";P:" + esc(pass) + ";;"
}

// hotspotScript es el programa de PowerShell que prende, apaga o lee la zona Wi-Fi de Windows.
// Usa la misma función de Windows que el botón «Zona con cobertura inalámbrica móvil».
func hotspotScript(action string) string {
	body := map[string]string{
		"start": "if ($m.TetheringOperationalState -ne 1) { $r = Await ($m.StartTetheringAsync()) ([Windows.Networking.NetworkOperators.NetworkOperatorTetheringOperationResult]); if ([int]$r.Status -ne 0) { throw ('ESTADO_' + [int]$r.Status) } }; " +
			"$c = $m.GetCurrentAccessPointConfiguration(); 'OK|' + $c.Ssid + '|' + $c.Passphrase",
		"stop": "if ($m.TetheringOperationalState -eq 1) { [void](Await ($m.StopTetheringAsync()) ([Windows.Networking.NetworkOperators.NetworkOperatorTetheringOperationResult])) }; 'OFF'",
		"read": "if ($m.TetheringOperationalState -eq 1) { $c = $m.GetCurrentAccessPointConfiguration(); 'OK|' + $c.Ssid + '|' + $c.Passphrase } else { 'OFF' }",
	}[action]
	return "Add-Type -AssemblyName System.Runtime.WindowsRuntime; " +
		"$asTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1' })[0]; " +
		"function Await($op, $type) { $t = $asTask.MakeGenericMethod($type).Invoke($null, @($op)); [void]$t.Wait(-1); $t.Result }; " +
		"[void][Windows.Networking.Connectivity.NetworkInformation, Windows.Networking.Connectivity, ContentType = WindowsRuntime]; " +
		"[void][Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager, Windows.Networking.NetworkOperators, ContentType = WindowsRuntime]; " +
		"$profiles = @(); $p = [Windows.Networking.Connectivity.NetworkInformation]::GetInternetConnectionProfile(); if ($p) { $profiles += $p }; " +
		"foreach ($x in [Windows.Networking.Connectivity.NetworkInformation]::GetConnectionProfiles()) { if ($x.GetNetworkConnectivityLevel() -ne 0) { $profiles += $x } }; " +
		"$m = $null; foreach ($x in $profiles) { try { $m = [Windows.Networking.NetworkOperators.NetworkOperatorTetheringManager]::CreateFromConnectionProfile($x); break } catch { } }; " +
		"if (-not $m) { throw 'SIN_PERFIL' }; " + body
}

// parseHotspot interpreta lo que imprime hotspotScript: "OK|nombre|clave", "OFF" o un error.
func parseHotspot(out string, err error) (on bool, ssid, pass string, rerr error) {
	last := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			last = l
		}
	}
	switch {
	case strings.HasPrefix(last, "OK|"):
		parts := strings.SplitN(last, "|", 3)
		if len(parts) == 3 && parts[1] != "" {
			return true, parts[1], parts[2], nil
		}
	case last == "OFF" && err == nil:
		return false, "", "", nil
	}
	switch {
	case strings.Contains(out, "SIN_PERFIL"):
		return false, "", "", errors.New("Este equipo no tiene ninguna conexión (Wi-Fi o cable) para compartir; Windows lo necesita aunque no haya internet. Conéctalo a algo, o actívala a mano en Configuración → Red e Internet → Zona con cobertura inalámbrica móvil")
	case strings.Contains(out, "ESTADO_"):
		n := 0
		if i := strings.Index(out, "ESTADO_"); i >= 0 {
			n, _ = strconv.Atoi(strings.TrimFunc(out[i+7:min(len(out), i+9)], func(r rune) bool { return r < '0' || r > '9' }))
		}
		return false, "", "", fmt.Errorf("Windows no pudo prender la zona Wi-Fi (%s)", hotspotWhy(n))
	}
	if err != nil {
		return false, "", "", fmt.Errorf("no pude controlar la zona Wi-Fi de Windows: %v", err)
	}
	return false, "", "", errors.New("respuesta inesperada de Windows")
}

func hotspotWhy(n int) string {
	switch n {
	case 3:
		return "el Wi-Fi de este equipo está apagado o no sirve para crear una red"
	case 7:
		return "el Bluetooth de este equipo está apagado"
	case 8:
		return "la conexión actual es muy limitada para compartirla"
	case 6:
		return "Windows está ocupado con otra operación; espera un momento"
	}
	return "código " + strconv.Itoa(n)
}

func (a *App) setHotspot(f func(h *HotspotView)) {
	a.mu.Lock()
	f(&a.hot)
	a.mu.Unlock()
	a.touch()
}

func (a *App) hotspotApply(on bool, ssid, pass string) {
	a.setHotspot(func(h *HotspotView) {
		h.Supported, h.On, h.SSID, h.Pass = true, on, ssid, pass
		h.WifiQR = ""
		if on {
			h.WifiQR = wifiQRText(ssid, pass)
		}
	})
}

// hotspotRefresh mira si la zona Wi-Fi ya está prendida (al abrir el programa).
func (a *App) hotspotRefresh() {
	if !hotspotSupported() {
		return
	}
	on, ssid, pass, err := parseHotspot(runHotspot("read"))
	if err != nil {
		a.setHotspot(func(h *HotspotView) { h.Supported = true })
		return
	}
	a.hotspotApply(on, ssid, pass)
}

// hotspotAction prende o apaga la zona Wi-Fi de este computador.
func (a *App) hotspotAction(action string) error {
	if !hotspotSupported() {
		return errors.New("crear una zona Wi-Fi solo funciona en Windows")
	}
	if action != "start" && action != "stop" {
		return errors.New("acción desconocida")
	}
	a.mu.Lock()
	if a.hot.Busy {
		a.mu.Unlock()
		return errors.New("ya se está haciendo; espera un momento")
	}
	a.mu.Unlock()
	a.setHotspot(func(h *HotspotView) { h.Supported, h.Busy = true, true })
	defer a.setHotspot(func(h *HotspotView) { h.Busy = false })
	on, ssid, pass, err := parseHotspot(runHotspot(action))
	if err != nil {
		return err
	}
	a.hotspotApply(on, ssid, pass)
	return nil
}

// bluetoothAction abre el envío o la recepción por Bluetooth de Windows (o sus ajustes para emparejar).
func bluetoothAction(action string) error {
	switch action {
	case "send", "receive", "settings":
		return openBluetooth(action)
	}
	return errors.New("acción desconocida")
}
