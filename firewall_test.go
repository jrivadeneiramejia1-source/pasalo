package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func pwshPath() string {
	if p := os.Getenv("PASALO_PWSH"); p != "" {
		return p
	}
	if p, err := exec.LookPath("pwsh"); err == nil {
		return p
	}
	return ""
}

func TestFirewallVerdict(t *testing.T) {
	cases := map[string]string{
		"0;0;0":                  "missing",
		"0;0;2":                  "ok",
		"0;1;0":                  "ok",
		"1;1;2":                  "blocked",
		"1;0;0":                  "blocked",
		"0;0;1":                  "missing",
		"":                       "unknown",
		"error raro":             "unknown",
		"a;b;c":                  "unknown",
		"ruido\r\n0;0;2\r\n":     "ok",
		"ruido\n\n1;0;0\n\n  \n": "blocked",
	}
	for in, want := range cases {
		if got := firewallVerdict(in); got != want {
			t.Errorf("firewallVerdict(%q) = %q, esperaba %q", in, got, want)
		}
	}
}

// La consulta de PowerShell se ejecuta de verdad (con PowerShell 7) contra
// reglas inventadas, para comprobar que la sintaxis está bien y que cuenta lo
// que debe: solo reglas de entrada, activas y que cubran el tipo de red actual.
func TestFirewallScriptCountsRulesLikeWindowsWould(t *testing.T) {
	ps := pwshPath()
	if ps == "" {
		t.Skip("no hay PowerShell (pwsh) para probar la consulta")
	}
	rule := func(dir, action, profile, enabled string) string {
		return "[pscustomobject]@{Direction='" + dir + "';Action='" + action + "';Profile='" + profile + "';Enabled='" + enabled + "'}"
	}
	cases := []struct {
		name    string
		network string
		app     []string
		ours    []string
		want    string
	}{
		{"sin reglas", "Public", nil, nil, "missing"},
		{"bloqueo de entrada en la red actual", "Public", []string{rule("Inbound", "Block", "Public", "True")}, nil, "blocked"},
		{"bloqueo de entrada con 'Any'", "Private", []string{rule("Inbound", "Block", "Any", "True")}, nil, "blocked"},
		{"bloqueo solo en otra red no molesta", "Public", []string{rule("Inbound", "Block", "Domain", "True")}, nil, "missing"},
		{"bloqueo apagado no cuenta", "Public", []string{rule("Inbound", "Block", "Public", "False")}, nil, "missing"},
		{"bloqueo de salida no cuenta", "Public", []string{rule("Outbound", "Block", "Public", "True")}, nil, "missing"},
		{"permiso solo para Privada en red Pública no sirve", "Public", []string{rule("Inbound", "Allow", "Private", "True")}, nil, "missing"},
		{"permiso para Privada y Pública sirve", "Public", []string{rule("Inbound", "Allow", "Private, Public", "True")}, nil, "ok"},
		{"permiso para Privada en red Privada sirve", "Private", []string{rule("Inbound", "Allow", "Private", "True")}, nil, "ok"},
		{"red de dominio", "DomainAuthenticated", []string{rule("Inbound", "Allow", "Domain", "True")}, nil, "ok"},
		{"nuestras dos reglas", "Public", nil, []string{rule("Inbound", "Allow", "Any", "True"), rule("Inbound", "Allow", "Any", "True")}, "ok"},
		{"solo una de nuestras reglas", "Public", nil, []string{rule("Inbound", "Allow", "Any", "True")}, "missing"},
		{"un bloqueo gana aunque estén nuestras reglas", "Public", []string{rule("Inbound", "Block", "Any", "True")}, []string{rule("Inbound", "Allow", "Any", "True"), rule("Inbound", "Allow", "Any", "True")}, "blocked"},
	}
	arr := func(l []string) string {
		if len(l) == 0 {
			return "@()"
		}
		return "@(" + strings.Join(l, ",") + ")"
	}
	for _, c := range cases {
		mock := "$global:AppRules = " + arr(c.app) + "; $global:OurRules = " + arr(c.ours) + "; " +
			"function Get-NetConnectionProfile { [CmdletBinding()] param() [pscustomobject]@{NetworkCategory='" + c.network + "'} }; " +
			"function Get-NetFirewallApplicationFilter { [CmdletBinding()] param($Program) $global:AppRules }; " +
			"function Get-NetFirewallRule { [CmdletBinding()] param([Parameter(ValueFromPipeline=$true)]$InputObject, $DisplayName) process { if ($DisplayName) { $global:OurRules } elseif ($InputObject) { $InputObject } } }; "
		out, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference='Stop'; "+mock+firewallScript(`C:\Users\Jeiler Ríos\O'Brien\Pasalo.exe`)).CombinedOutput()
		if err != nil {
			t.Errorf("%s: PowerShell falló: %v\n%s", c.name, err, out)
			continue
		}
		if got := firewallVerdict(string(out)); got != c.want {
			t.Errorf("%s: veredicto %q (salida %q), esperaba %q", c.name, got, strings.TrimSpace(string(out)), c.want)
		}
	}
}
