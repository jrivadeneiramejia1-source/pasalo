package main

import "fmt"

// IntegrationView describe si Pásalo está instalado en este equipo
// (acceso directo, "Enviar a" y clic derecho).
type IntegrationView struct {
	Supported bool   `json:"supported"`
	Installed bool   `json:"installed"`
	Dir       string `json:"dir"`
	Exe       string `json:"exe"`
	Running   string `json:"running"`
}

type Integration struct{ cached IntegrationView }

func (i *Integration) view() IntegrationView { return i.cached }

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
	err := doUninstall()
	a.refreshIntegration()
	a.touch()
	return err
}
