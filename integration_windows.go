//go:build windows

package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows/registry"
)

const (
	appTitle     = "Pásalo"
	menuText     = "Enviar con Pásalo"
	uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Pasalo`
)

var verbKeys = []string{
	`Software\Classes\*\shell\Pasalo`,
	`Software\Classes\Directory\shell\Pasalo`,
}

func integrationSupported() bool { return true }

func installDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = filepath.Join(homeDir(), "AppData", "Local")
	}
	return filepath.Join(base, "Programs", "Pasalo")
}

func installedExe() string { return filepath.Join(installDir(), "Pasalo.exe") }

func roamingAppData() string {
	if base := os.Getenv("APPDATA"); base != "" {
		return base
	}
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return base
	}
	return filepath.Join(homeDir(), "AppData", "Roaming")
}

func sendToLink() string {
	return filepath.Join(roamingAppData(), `Microsoft\Windows\SendTo`, appTitle+".lnk")
}

func startMenuLink() string {
	return filepath.Join(roamingAppData(), `Microsoft\Windows\Start Menu\Programs`, appTitle+".lnk")
}

func registeredExe() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, verbKeys[0]+`\command`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("")
	if err != nil {
		return ""
	}
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, `"`) {
		if end := strings.Index(v[1:], `"`); end >= 0 {
			return v[1 : 1+end]
		}
	}
	return v
}

func registeredVersion() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, uninstallKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("DisplayVersion")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func detectIntegration() IntegrationView {
	running, _ := os.Executable()
	v := IntegrationView{Supported: true, Dir: installDir(), Exe: installedExe(), Running: running}
	if exe := registeredExe(); exe != "" {
		if _, err := os.Stat(exe); err == nil {
			if _, err := os.Stat(sendToLink()); err == nil {
				v.Installed = true
				v.Exe = exe
				v.Dir = filepath.Dir(exe)
				v.InstalledVersion = registeredVersion()
				// Si estamos corriendo desde otro .exe (ej. Descargas\Pasalo.exe) y la versión
				// instalada es más antigua o no tenía clave de desinstalación, marcar actualización.
				if !sameFile(running, exe) {
					if v.InstalledVersion == "" || compareSemver(version, v.InstalledVersion) > 0 {
						v.NeedsUpdate = true
					}
				} else if v.InstalledVersion == "" || v.InstalledVersion != version {
					// Corriendo desde la copia instalada sin registro de Aplicaciones instaladas: registrar al vuelo.
					_ = writeUninstallEntry(exe)
					v.InstalledVersion = version
				}
			}
		}
	}
	return v
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

func copyExe(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	// un .exe en uso no se puede sobrescribir, pero sí renombrar
	old := dst + ".old"
	_ = os.Remove(old)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, old); err != nil {
			os.Remove(tmp)
			return fmt.Errorf("no pude reemplazar la versión instalada (¿está abierta?): %w", err)
		}
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Rename(old, dst)
		return err
	}
	_ = os.Remove(old)
	return nil
}

// writeUninstallEntry registra Pásalo en Configuración → Aplicaciones instaladas de Windows
// (HKCU, sin pedir permisos de administrador) para que Desinstalar funcione desde Windows.
func writeUninstallEntry(exePath string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	dir := filepath.Dir(exePath)
	_ = k.SetStringValue("DisplayName", appTitle)
	_ = k.SetStringValue("DisplayVersion", version)
	_ = k.SetStringValue("Publisher", appTitle)
	_ = k.SetStringValue("DisplayIcon", exePath+",0")
	_ = k.SetStringValue("InstallLocation", dir)
	_ = k.SetStringValue("UninstallString", `"`+exePath+`" --uninstall`)
	_ = k.SetStringValue("QuietUninstallString", `"`+exePath+`" --uninstall`)
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	if st, err := os.Stat(exePath); err == nil {
		_ = k.SetDWordValue("EstimatedSize", uint32(st.Size()/1024))
	}
	return nil
}

var pendingDirCleanup string

func finishPendingUninstallCleanup() {
	if pendingDirCleanup != "" {
		dir := pendingDirCleanup
		pendingDirCleanup = ""
		scheduleDirCleanup(dir)
	}
}

func doInstall() error {
	pendingDirCleanup = ""
	src, err := os.Executable()
	if err != nil {
		return err
	}
	dst := installedExe()
	if !sameFile(src, dst) {
		if err := copyExe(src, dst); err != nil {
			return fmt.Errorf("no pude copiar el programa: %w", err)
		}
	}
	for _, key := range verbKeys {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("no pude agregar el menú de clic derecho: %w", err)
		}
		_ = k.SetStringValue("", menuText)
		_ = k.SetStringValue("Icon", `"`+dst+`",0`)
		k.Close()
		c, _, err := registry.CreateKey(registry.CURRENT_USER, key+`\command`, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("no pude agregar el menú de clic derecho: %w", err)
		}
		_ = c.SetStringValue("", `"`+dst+`" "%1"`)
		c.Close()
	}
	dir := filepath.Dir(dst)
	if err := createShortcut(sendToLink(), dst, dir); err != nil {
		return fmt.Errorf("no pude crear el acceso en «Enviar a»: %w", err)
	}
	if err := createShortcut(startMenuLink(), dst, dir); err != nil {
		return fmt.Errorf("no pude crear el acceso en el menú Inicio: %w", err)
	}
	if err := writeUninstallEntry(dst); err != nil {
		return fmt.Errorf("no pude registrar Pásalo en Aplicaciones instaladas: %w", err)
	}
	return nil
}

func doUninstall() error {
	// Quitar también el paquete del botón «Compartir» si estaba registrado.
	if shareSupported() {
		_ = doShareUninstall()
	}
	for _, key := range verbKeys {
		_ = registry.DeleteKey(registry.CURRENT_USER, key+`\command`)
		_ = registry.DeleteKey(registry.CURRENT_USER, key)
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstallKey)
	_ = os.Remove(sendToLink())
	_ = os.Remove(startMenuLink())

	dir := installDir()
	run, err := os.Executable()
	if err == nil && sameFile(run, installedExe()) {
		// Si estamos corriendo desde el .exe instalado (p. ej. desde Aplicaciones instaladas o Ajustes),
		// programar el borrado silencioso de la carpeta al terminar este proceso.
		pendingDirCleanup = dir
	} else {
		_ = os.RemoveAll(dir)
	}
	return nil
}

// scheduleDirCleanup lanza un proceso cmd silencioso que borra la carpeta de instalación
// cuando este ejecutable termina (estándar en desinstaladores sin privilegios en Windows).
func scheduleDirCleanup(dir string) {
	clean := filepath.Clean(dir)
	if clean == "" || clean == "." || len(clean) < 10 || !strings.HasSuffix(strings.ToLower(clean), `\pasalo`) {
		return
	}
	cmd := exec.Command("cmd.exe", "/C", fmt.Sprintf(`ping 127.0.0.1 -n 3 >nul & rmdir /s /q "%s"`, clean))
	cmd.SysProcAttr = hideWindowAttr()
	_ = cmd.Start()
}

func createShortcut(lnk, target, workDir string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err == nil {
		defer ole.CoUninitialize()
	}
	if err := os.MkdirAll(filepath.Dir(lnk), 0o755); err != nil {
		return err
	}
	unk, err := oleutil.CreateObject("WScript.Shell")
	if err != nil {
		return err
	}
	defer unk.Release()
	sh, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return err
	}
	defer sh.Release()
	res, err := oleutil.CallMethod(sh, "CreateShortcut", lnk)
	if err != nil {
		return err
	}
	sc := res.ToIDispatch()
	defer sc.Release()
	for k, v := range map[string]string{
		"TargetPath":       target,
		"WorkingDirectory": workDir,
		"IconLocation":     target + ",0",
		"Description":      "Pásalo: pasa archivos entre computadores en Wi-Fi o por Internet",
	} {
		if _, err := oleutil.PutProperty(sc, k, v); err != nil {
			return err
		}
	}
	_, err = oleutil.CallMethod(sc, "Save")
	return err
}
