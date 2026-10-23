//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

const sharePackageName = "Pasalo.Compartir"

func shareSupported() bool { return shareExeEmbedded() }

func shareDir() string { return filepath.Join(installDir(), "Compartir") }

// devModeEnabled indica si Windows tiene activado el «Modo de programador»,
// que es lo que permite registrar un paquete sin firmar.
func devModeEnabled() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\AppModelUnlock`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AllowDevelopmentWithoutDevLicense")
	return err == nil && v == 1
}

func runPowerShell(script string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	full := "$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[System.Text.Encoding]::UTF8; " + script
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", full)
	cmd.SysProcAttr = hideWindowAttr()
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func shareRegistered() bool {
	out, err := runPowerShell("(Get-AppxPackage -Name "+sharePackageName+" | Measure-Object).Count", 25*time.Second)
	out = strings.TrimSpace(out)
	return err == nil && out != "" && out != "0"
}

func doShareInstall() error {
	// el programa receptor abre el Pásalo instalado, así que primero debe estar instalado
	if _, err := os.Stat(installedExe()); err != nil {
		if err := doInstall(); err != nil {
			return err
		}
	}
	if !devModeEnabled() {
		return errDevMode
	}
	dir := shareDir()
	if err := extractSharePkg(dir); err != nil {
		return fmt.Errorf("no pude preparar los archivos del paquete: %w", err)
	}
	manifest := filepath.Join(dir, "AppxManifest.xml")
	script := "Get-AppxPackage -Name " + sharePackageName + " | Remove-AppxPackage -ErrorAction SilentlyContinue; " +
		"Add-AppxPackage -Register " + psQuote(manifest) + " -ForceApplicationShutdown"
	out, err := runPowerShell(script, 120*time.Second)
	if err != nil {
		low := strings.ToLower(out)
		if strings.Contains(low, "80073cff") || strings.Contains(low, "developer license") || strings.Contains(low, "licencia de desarrollador") || strings.Contains(low, "sideload") {
			return errDevMode
		}
		return fmt.Errorf("Windows no pudo activar el botón Compartir:\n%s", firstLines(out, 8))
	}
	return nil
}

func doShareUninstall() error {
	out, err := runPowerShell("Get-AppxPackage -Name "+sharePackageName+" | Remove-AppxPackage", 90*time.Second)
	if err != nil {
		return fmt.Errorf("no pude quitarlo del botón Compartir:\n%s", firstLines(out, 6))
	}
	_ = os.RemoveAll(shareDir())
	return nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	var keep []string
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			keep = append(keep, l)
		}
		if len(keep) == n {
			break
		}
	}
	return strings.Join(keep, "\n")
}

func openDevSettings() {
	_ = exec.Command("explorer.exe", "ms-settings:developers").Start()
}
