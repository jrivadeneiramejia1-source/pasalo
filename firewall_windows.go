//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func firewallSupported() bool { return true }

// firewallStatus mira las reglas del Firewall de Windows (no pide permisos).
// Cuenta, para este programa: reglas de entrada que lo bloquean, reglas de
// entrada que lo permiten, y las reglas por puerto que crea el botón «Arreglar».
func firewallStatus() string {
	exe, err := os.Executable()
	if err != nil {
		return "unknown"
	}
	script := firewallScript(exe)
	out, err := runPowerShell(script, 20*time.Second)
	if err != nil {
		return "unknown"
	}
	return firewallVerdict(out)
}

// runFirewallFixElevated vuelve a abrir este mismo programa con el parámetro
// -fix-firewall pidiendo permiso de administrador (la ventana azul de Windows).
func runFirewallFixElevated() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	args, _ := windows.UTF16PtrFromString("-fix-firewall")
	if err := windows.ShellExecute(0, verb, file, args, nil, windows.SW_HIDE); err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return errors.New("Cancelaste el permiso de Windows. Pulsa «Arreglar conexión» otra vez y elige «Sí».")
		}
		return fmt.Errorf("no pude pedir el permiso de administrador: %w", err)
	}
	return nil
}

// netsh ejecuta netsh con la línea de comandos tal cual (los espacios de las
// rutas van entre comillas, y así no depende de cómo Go las escape).
func netsh(args string) error {
	cmd := exec.Command("netsh.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       "netsh.exe " + args,
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
	return cmd.Run()
}

// runFirewallFixAsAdmin es lo que hace la copia con permisos de administrador:
//  1. borra las reglas de este programa (incluidas las de «Bloquear» que Windows
//     crea cuando alguien pulsa «Cancelar» en el aviso del Firewall),
//  2. crea reglas por puerto, solo para la red local, en todos los perfiles
//     (así sirven aunque la red esté marcada como «Pública» o se mueva el .exe).
func runFirewallFixAsAdmin() int {
	progs := map[string]bool{}
	if exe, err := os.Executable(); err == nil {
		progs[exe] = true
	}
	progs[installedExe()] = true
	for p := range progs {
		_ = netsh(`advfirewall firewall delete rule name=all program="` + p + `"`)
	}
	_ = netsh("advfirewall firewall delete rule name=Pasalo-TCP") // nombres de la versión 1.2
	_ = netsh("advfirewall firewall delete rule name=Pasalo-UDP")
	_ = netsh("advfirewall firewall delete rule name=" + fwTCPRule)
	_ = netsh("advfirewall firewall delete rule name=" + fwUDPRule)
	code := 0
	if err := netsh("advfirewall firewall add rule name=" + fwTCPRule + " dir=in action=allow protocol=TCP localport=" + fwTCPPorts + " profile=any remoteip=localsubnet"); err != nil {
		code = 1
	}
	if err := netsh("advfirewall firewall add rule name=" + fwUDPRule + " dir=in action=allow protocol=UDP localport=" + fwUDPPort + " profile=any remoteip=localsubnet"); err != nil {
		code = 1
	}
	return code
}
