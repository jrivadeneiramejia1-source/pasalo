//go:build windows

package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32         = windows.NewLazySystemDLL("shell32.dll")
	pOpenClipboard  = user32.NewProc("OpenClipboard")
	pCloseClipboard = user32.NewProc("CloseClipboard")
	pGetClipboard   = user32.NewProc("GetClipboardData")
	pDragQueryFileW = shell32.NewProc("DragQueryFileW")
)

const cfHDrop = 15

// clipboardFilePaths lee las rutas de archivos/carpetas copiadas con Ctrl+C en
// el Explorador de Windows (CF_HDROP) sin copiar ningún byte del disco.
func clipboardFilePaths() ([]string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var opened bool
	for try := 0; try < 5; try++ {
		if r, _, _ := pOpenClipboard.Call(0); r != 0 {
			opened = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !opened {
		return nil, nil
	}
	defer pCloseClipboard.Call()

	hDrop, _, _ := pGetClipboard.Call(cfHDrop)
	if hDrop == 0 {
		return nil, nil
	}
	cnt, _, _ := pDragQueryFileW.Call(hDrop, 0xFFFFFFFF, 0, 0)
	if cnt == 0 {
		return nil, nil
	}
	if cnt > 5000 {
		cnt = 5000
	}
	out := make([]string, 0, cnt)
	for i := uintptr(0); i < cnt; i++ {
		n, _, _ := pDragQueryFileW.Call(hDrop, i, 0, 0)
		if n == 0 {
			continue
		}
		buf := make([]uint16, n+1)
		pDragQueryFileW.Call(hDrop, i, uintptr(unsafe.Pointer(&buf[0])), n+1)
		if p := syscall.UTF16ToString(buf); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func openFolder(path string) {
	_ = exec.Command("explorer.exe", filepath.Clean(path)).Start()
}
