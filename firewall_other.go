//go:build !windows

package main

import "os"

// Fuera de Windows no hay Firewall que arreglar. Para poder ver cómo se ve el
// aviso en pruebas y capturas de pantalla, PASALO_FAKE_FW=blocked|missing|ok lo simula.
func firewallSupported() bool { return os.Getenv("PASALO_FAKE_FW") != "" }
func firewallStatus() string {
	if v := os.Getenv("PASALO_FAKE_FW"); v != "" {
		return v
	}
	return "unknown"
}
func runFirewallFixElevated() error { return nil }
func runFirewallFixAsAdmin() int    { return 0 }
