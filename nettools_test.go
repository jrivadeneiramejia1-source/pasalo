package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestWifiQRText(t *testing.T) {
	cases := map[[2]string]string{
		{"Pasalo-PC", "abc12345"}:   "WIFI:T:WPA;S:Pasalo-PC;P:abc12345;;",
		{"Mi;red:1", `p,a"s\s`}:     `WIFI:T:WPA;S:Mi\;red\:1;P:p\,a\"s\\s;;`,
		{"Abierta", ""}:             "WIFI:T:nopass;S:Abierta;;",
		{"Café ñandú", "clave ñ 1"}: "WIFI:T:WPA;S:Café ñandú;P:clave ñ 1;;",
	}
	for in, want := range cases {
		if got := wifiQRText(in[0], in[1]); got != want {
			t.Errorf("wifiQRText(%q,%q) = %q, esperaba %q", in[0], in[1], got, want)
		}
	}
}

func TestParseHotspot(t *testing.T) {
	on, ssid, pass, err := parseHotspot("ruido\r\nOK|Pasalo-PC-1234|la|clave\r\n", nil)
	if err != nil || !on || ssid != "Pasalo-PC-1234" || pass != "la|clave" {
		t.Fatalf("OK: %v %v %q %q", err, on, ssid, pass)
	}
	if on, _, _, err := parseHotspot("OFF\r\n", nil); err != nil || on {
		t.Fatalf("OFF: %v %v", err, on)
	}
	if _, _, _, err := parseHotspot("throw SIN_PERFIL ...", errors.New("exit 1")); err == nil || !strings.Contains(err.Error(), "ninguna conexión") {
		t.Fatalf("SIN_PERFIL: %v", err)
	}
	if _, _, _, err := parseHotspot("Exception: ESTADO_3\r\n", errors.New("exit 1")); err == nil || !strings.Contains(err.Error(), "Wi-Fi de este equipo está apagado") {
		t.Fatalf("ESTADO_3: %v", err)
	}
	if _, _, _, err := parseHotspot("algo raro", errors.New("exit 1")); err == nil {
		t.Fatalf("un error desconocido no debía pasar como éxito")
	}
	if _, _, _, err := parseHotspot("OK||x", nil); err == nil {
		t.Fatalf("sin nombre de red no es éxito")
	}
}

// El programa de PowerShell no se puede ejecutar fuera de Windows (usa funciones de Windows),
// pero sí se comprueba que está bien escrito: PowerShell lo "lee" sin errores de sintaxis.
func TestHotspotScriptsParse(t *testing.T) {
	ps := pwshPath()
	if ps == "" {
		t.Skip("no hay PowerShell (pwsh) para revisar la sintaxis")
	}
	for _, action := range []string{"start", "stop", "read"} {
		script := hotspotScript(action)
		cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command",
			"$e = $null; [void][System.Management.Automation.Language.Parser]::ParseInput($env:PS_SCRIPT, [ref]$null, [ref]$e); if ($e.Count) { $e | ForEach-Object { $_.Message }; exit 3 }")
		cmd.Env = append(os.Environ(), "PS_SCRIPT="+script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: errores de sintaxis en el script: %v\n%s", action, err, out)
		}
	}
}

func TestHotspotAndBluetoothFakeFlow(t *testing.T) {
	t.Setenv("PASALO_FAKE_HOTSPOT", "1")
	a := newTestApp(t, "PC")
	if !a.snapshot().Bluetooth {
		t.Fatalf("debía ofrecer Bluetooth/zona Wi-Fi")
	}
	if err := a.hotspotAction("start"); err != nil {
		t.Fatal(err)
	}
	h := a.snapshot().Hotspot
	if !h.On || h.SSID != "Pasalo-PC-1234" || !strings.HasPrefix(h.WifiQR, "WIFI:T:WPA;S:Pasalo-PC-1234;P:") || h.Busy {
		t.Fatalf("zona Wi-Fi inesperada: %+v", h)
	}
	if err := a.hotspotAction("stop"); err != nil {
		t.Fatal(err)
	}
	if h := a.snapshot().Hotspot; h.On || h.WifiQR != "" {
		t.Fatalf("debía quedar apagada: %+v", h)
	}
	if err := a.hotspotAction("borrar"); err == nil {
		t.Fatalf("una acción desconocida debía fallar")
	}
	for _, act := range []string{"send", "receive", "settings"} {
		if err := bluetoothAction(act); err != nil {
			t.Fatalf("bluetooth %s: %v", act, err)
		}
	}
	if err := bluetoothAction("x"); err == nil {
		t.Fatalf("acción de Bluetooth desconocida debía fallar")
	}
}

func TestHotspotAndBluetoothNotOutsideWindows(t *testing.T) {
	t.Setenv("PASALO_FAKE_HOTSPOT", "")
	a := newTestApp(t, "PC")
	if err := a.hotspotAction("start"); err == nil {
		t.Skip("este sistema sí soporta la zona Wi-Fi")
	}
	if a.snapshot().Bluetooth {
		t.Fatalf("no debía ofrecer Bluetooth fuera de Windows")
	}
}
