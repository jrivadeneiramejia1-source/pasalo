package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Puertos que Pásalo necesita abiertos hacia adentro (TCP para recibir archivos,
// UDP para que los demás equipos lo encuentren).
const (
	fwTCPRule  = "Pasalo-TCP2" // el 2 marca el rango de puertos nuevo (hasta 47644); las reglas «Pasalo-TCP»/«Pasalo-UDP» de antes se borran
	fwUDPRule  = "Pasalo-UDP2"
	fwTCPPorts = "47625-47644" // 47625-47634: equipos y teléfonos (cifrado); 47635-47644: teléfono sin cifrar
	fwUDPPort  = "47625"
)

// FirewallView es lo que la interfaz ve del Firewall de Windows.
//
//	Status: "ok" (permitido), "missing" (nadie lo permitió), "blocked" (hay una
//	regla que lo bloquea, normalmente por haber pulsado «Cancelar» en el aviso
//	de Windows), "unknown" (no se pudo consultar).
type FirewallView struct {
	Supported bool   `json:"supported"`
	Status    string `json:"status"`
	Busy      bool   `json:"busy"`
}

func (a *App) setFirewall(f func(v *FirewallView)) {
	a.mu.Lock()
	f(&a.fw)
	a.mu.Unlock()
	a.touch()
}

// refreshFirewall consulta a Windows (tarda uno o dos segundos) cómo está el permiso.
func (a *App) refreshFirewall() {
	if !firewallSupported() {
		return
	}
	a.setFirewall(func(v *FirewallView) { v.Supported = true })
	st := firewallStatus()
	a.setFirewall(func(v *FirewallView) { v.Status = st })
}

// fixFirewall pide permiso de administrador una vez y deja Pásalo permitido en el Firewall.
func (a *App) fixFirewall() error {
	if !firewallSupported() {
		return errors.New("esto solo hace falta en Windows")
	}
	a.mu.Lock()
	if a.fw.Busy {
		a.mu.Unlock()
		return errors.New("ya se está arreglando; espera un momento")
	}
	a.mu.Unlock()
	a.setFirewall(func(v *FirewallView) { v.Supported, v.Busy = true, true })
	defer a.setFirewall(func(v *FirewallView) { v.Busy = false })

	if err := runFirewallFixElevated(); err != nil {
		a.refreshFirewall()
		return err
	}
	// el permiso se aplica en otro proceso: se espera a verlo reflejado
	deadline := time.Now().Add(60 * time.Second)
	st := "unknown"
	for time.Now().Before(deadline) {
		if st = firewallStatus(); st == "ok" {
			break
		}
		time.Sleep(700 * time.Millisecond)
	}
	a.setFirewall(func(v *FirewallView) { v.Status = st })
	if st != "ok" {
		return fmt.Errorf("Windows no aplicó el permiso. Si usas un equipo de la empresa, pide a quien lo administra que permita Pásalo (puertos TCP %s y UDP %s)", fwTCPPorts, fwUDPPort)
	}
	return nil
}

// firewallScript es la consulta de PowerShell que cuenta, para este programa:
// reglas de entrada que lo bloquean, reglas de entrada que lo permiten, y las
// reglas por puerto que crea el botón «Arreglar conexión».
//
// Una regla solo cuenta si cubre el tipo de red a la que estás conectado ahora
// (Privada, Pública o de Dominio): un permiso dado solo para «Privada» no sirve
// en una red marcada como «Pública».
func firewallScript(exe string) string {
	q := "'" + strings.ReplaceAll(exe, "'", "''") + "'"
	return "$exe = " + q + "; " +
		"$cats = @(Get-NetConnectionProfile -ErrorAction SilentlyContinue | ForEach-Object { $_.NetworkCategory.ToString().Replace('DomainAuthenticated','Domain') }); " +
		"function Covers($rule) { $p = $rule.Profile.ToString(); if ($p -match 'Any' -or $cats.Count -eq 0) { return $true }; foreach ($c in $cats) { if ($p -match $c) { return $true } }; return $false }; " +
		"$r = @(Get-NetFirewallApplicationFilter -Program $exe -ErrorAction SilentlyContinue | Get-NetFirewallRule -ErrorAction SilentlyContinue | Where-Object { $_.Direction -eq 'Inbound' -and $_.Enabled -eq 'True' -and (Covers $_) }); " +
		"$blk = @($r | Where-Object { $_.Action -eq 'Block' }).Count; " +
		"$alw = @($r | Where-Object { $_.Action -eq 'Allow' }).Count; " +
		"$our = @(Get-NetFirewallRule -DisplayName '" + fwTCPRule + "','" + fwUDPRule + "' -ErrorAction SilentlyContinue | Where-Object { $_.Enabled -eq 'True' -and $_.Action -eq 'Allow' -and (Covers $_) }).Count; " +
		"'' + $blk + ';' + $alw + ';' + $our"
}

// firewallVerdict convierte la salida de firewallScript ("bloqueos;permisos;nuestras") en un estado.
func firewallVerdict(out string) string {
	lines := strings.Split(strings.ReplaceAll(out, "\r", ""), "\n")
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			last = l
			break
		}
	}
	parts := strings.Split(last, ";")
	if len(parts) != 3 {
		return "unknown"
	}
	blk, e1 := strconv.Atoi(parts[0])
	alw, e2 := strconv.Atoi(parts[1])
	our, e3 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || e3 != nil {
		return "unknown"
	}
	switch {
	case blk > 0:
		return "blocked"
	case our >= 2, alw > 0:
		return "ok"
	}
	return "missing"
}
