//go:build !windows && !darwin

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
)

func knownFolder(key string) string { return fallbackFolder(key) }

func revealInFileManager(path string) {
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		path = filepath.Dir(path)
	}
	if p, err := exec.LookPath("xdg-open"); err == nil {
		_ = exec.Command(p, path).Start()
	}
}

func integrationSupported() bool         { return false }
func detectIntegration() IntegrationView { return IntegrationView{} }
func doInstall() error                   { return nil }
func doUninstall() error                 { return nil }
func allowForeground(pid int)            {}
func terminateProcessByPID(pid int)  {}
func finishPendingUninstallCleanup() {}
func openNetworkSettings()           {}
func openFirewallSettings()          {}

// runNativeWindow: fuera de Windows no hay ventana propia (solo desarrollo y pruebas).
func runNativeWindow(a *App, url string, quit <-chan struct{}) bool { return false }

// runFallbackWindow en desarrollo solo muestra la dirección y espera.
func runFallbackWindow(a *App, url string, quit <-chan struct{}) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	select {
	case <-ch:
	case <-quit:
	}
}
