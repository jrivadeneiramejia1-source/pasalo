package main

import "fmt"

// IntegrationView describe si Pásalo está instalado en este equipo
// (acceso directo, "Enviar a" y clic derecho).
type IntegrationView struct {
	Supported bool      `json:"supported"`
	Installed bool      `json:"installed"`
	Dir       string    `json:"dir"`
	Exe       string    `json:"exe"`
	Running   string    `json:"running"`
	Share     ShareView `json:"share"`
}

// ShareView describe el estado del botón «Compartir» de Windows.
type ShareView struct {
	Supported  bool `json:"supported"`
	Registered bool `json:"registered"`
	DevMode    bool `json:"devMode"`
	Busy       bool `json:"busy"`
}

type Integration struct {
	cached IntegrationView
	share  ShareView
}

func (i *Integration) view() IntegrationView {
	v := i.cached
	v.Share = i.share
	return v
}

// errDevMode se devuelve cuando Windows necesita el «Modo de programador» para registrar el paquete.
var errDevMode = fmt.Errorf("MODO_PROGRAMADOR")

func (a *App) setShare(f func(s *ShareView)) {
	a.mu.Lock()
	f(&a.integration.share)
	a.mu.Unlock()
	a.touch()
}

// refreshShare consulta a Windows (tarda un par de segundos) si el paquete de Compartir está registrado.
func (a *App) refreshShare() {
	if !shareSupported() {
		return
	}
	a.setShare(func(s *ShareView) { s.Supported, s.Busy = true, true })
	reg, dev := shareRegistered(), devModeEnabled()
	a.setShare(func(s *ShareView) { *s = ShareView{Supported: true, Registered: reg, DevMode: dev} })
}

func (a *App) installShare() error {
	if !shareSupported() {
		return fmt.Errorf("esta función solo existe en Windows")
	}
	a.setShare(func(s *ShareView) { s.Supported, s.Busy = true, true })
	err := doShareInstall()
	a.refreshIntegration()
	a.refreshShare()
	return err
}

func (a *App) uninstallShare() error {
	if !shareSupported() {
		return fmt.Errorf("esta función solo existe en Windows")
	}
	a.setShare(func(s *ShareView) { s.Supported, s.Busy = true, true })
	err := doShareUninstall()
	a.refreshShare()
	return err
}

func (a *App) refreshIntegration() {
	v := detectIntegration()
	a.mu.Lock()
	a.integration.cached = v
	a.mu.Unlock()
}

func (a *App) installIntegration() error {
	if !integrationSupported() {
		return fmt.Errorf("esta función solo existe en Windows")
	}
	if err := doInstall(); err != nil {
		a.refreshIntegration()
		a.touch()
		return err
	}
	a.refreshIntegration()
	a.touch()
	return nil
}

func (a *App) uninstallIntegration() error {
	if !integrationSupported() {
		return fmt.Errorf("esta función solo existe en Windows")
	}
	if shareSupported() {
		_ = doShareUninstall()
	}
	err := doUninstall()
	a.refreshIntegration()
	a.touch()
	return err
}
