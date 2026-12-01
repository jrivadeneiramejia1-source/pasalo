//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32            = windows.NewLazySystemDLL("user32.dll")
	dwmapi            = windows.NewLazySystemDLL("dwmapi.dll")
	pShowWindow       = user32.NewProc("ShowWindow")
	pSetForeground    = user32.NewProc("SetForegroundWindow")
	pIsIconic         = user32.NewProc("IsIconic")
	pAllowForeground  = user32.NewProc("AllowSetForegroundWindow")
	pFlashWindowEx    = user32.NewProc("FlashWindowEx")
	pGetDpiForSystem  = user32.NewProc("GetDpiForSystem")
	pGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	pSendMessage      = user32.NewProc("SendMessageW")
	pLoadImage        = user32.NewProc("LoadImageW")
	pDwmSetAttribute  = dwmapi.NewProc("DwmSetWindowAttribute")
)

func knownFolder(key string) string {
	ids := map[string]*windows.KNOWNFOLDERID{
		"downloads": windows.FOLDERID_Downloads,
		"desktop":   windows.FOLDERID_Desktop,
		"documents": windows.FOLDERID_Documents,
		"videos":    windows.FOLDERID_Videos,
		"pictures":  windows.FOLDERID_Pictures,
	}
	if id, ok := ids[key]; ok {
		if p, err := windows.KnownFolderPath(id, windows.KF_FLAG_DEFAULT); err == nil && p != "" {
			return p
		}
	}
	return fallbackFolder(key)
}

func revealInFileManager(path string) {
	st, err := os.Stat(path)
	var cmd *exec.Cmd
	if err == nil && !st.IsDir() {
		cmd = exec.Command("explorer.exe", "/select,", filepath.Clean(path))
	} else {
		cmd = exec.Command("explorer.exe", filepath.Clean(path))
	}
	_ = cmd.Start() // explorer devuelve código 1 aunque funcione
}

func allowForeground(pid int) {
	_, _, _ = pAllowForeground.Call(uintptr(pid))
}

func dpiScale() float64 {
	if pGetDpiForSystem.Find() != nil {
		return 1
	}
	dpi, _, _ := pGetDpiForSystem.Call()
	if dpi < 96 {
		return 1
	}
	return float64(dpi) / 96.0
}

func systemMetric(n int) int {
	v, _, _ := pGetSystemMetrics.Call(uintptr(n))
	return int(v)
}

func systemUsesDarkTheme() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

func setDarkTitleBar(hwnd uintptr) {
	if pDwmSetAttribute.Find() != nil {
		return
	}
	on := int32(1)
	_, _, _ = pDwmSetAttribute.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4)
}

// setWindowIcons pone el icono del .exe (recurso "APP") en la ventana y la barra de tareas.
func setWindowIcons(hwnd uintptr) {
	var hinst windows.Handle
	_ = windows.GetModuleHandleEx(0, nil, &hinst)
	name, _ := windows.UTF16PtrFromString("APP")
	load := func(metricW, metricH int) uintptr {
		h, _, _ := pLoadImage.Call(uintptr(hinst), uintptr(unsafe.Pointer(name)), 1 /*IMAGE_ICON*/, uintptr(systemMetric(metricW)), uintptr(systemMetric(metricH)), 0)
		return h
	}
	const wmSetIcon = 0x0080
	if big := load(11 /*SM_CXICON*/, 12 /*SM_CYICON*/); big != 0 {
		_, _, _ = pSendMessage.Call(hwnd, wmSetIcon, 1 /*ICON_BIG*/, big)
	}
	if small := load(49 /*SM_CXSMICON*/, 50 /*SM_CYSMICON*/); small != 0 {
		_, _, _ = pSendMessage.Call(hwnd, wmSetIcon, 0 /*ICON_SMALL*/, small)
	}
}

type flashInfo struct {
	cbSize    uint32
	hwnd      uintptr
	dwFlags   uint32
	uCount    uint32
	dwTimeout uint32
}

type winHandle struct{ hwnd uintptr }

func (w *winHandle) Handle() uintptr { return w.hwnd }

func (w *winHandle) Focus() {
	if w.hwnd == 0 {
		return
	}
	if r, _, _ := pIsIconic.Call(w.hwnd); r != 0 {
		_, _, _ = pShowWindow.Call(w.hwnd, 9 /*SW_RESTORE*/)
	}
	_, _, _ = pSetForeground.Call(w.hwnd)
}

// Attention hace parpadear el botón de la barra de tareas hasta que la ventana se active.
func (w *winHandle) Attention() {
	if w.hwnd == 0 {
		return
	}
	fi := flashInfo{hwnd: w.hwnd, dwFlags: 0x3 | 0xC /*FLASHW_ALL | FLASHW_TIMERNOFG*/, uCount: 5}
	fi.cbSize = uint32(unsafe.Sizeof(fi))
	_, _, _ = pFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
}

func hideWindowAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func terminateProcessByPID(pid int) {
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 0)
}

func openNetworkSettings() {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", "ms-settings:network-wifi").Start()
}

func openFirewallSettings() {
	_ = exec.Command("control.exe", "/name", "Microsoft.WindowsFirewall", "/page", "pageAllowApps").Start()
}

