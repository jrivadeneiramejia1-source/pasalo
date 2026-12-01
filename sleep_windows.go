//go:build windows

package main

import (
	"os/exec"
	"runtime"
	"sync"

	"golang.org/x/sys/windows"
)

var (
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	pSetThreadExecState    = kernel32.NewProc("SetThreadExecutionState")
	sleepOnce              sync.Once
	sleepCh                chan bool
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

// setKeepAwake evita que Windows entre en suspensión mientras hay transferencias activas.
// Se ejecuta en un hilo fijo del sistema porque SetThreadExecutionState es por hilo.
func setKeepAwake(on bool) {
	sleepOnce.Do(func() {
		sleepCh = make(chan bool, 4)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			active := false
			for want := range sleepCh {
				if want == active {
					continue
				}
				active = want
				flags := uintptr(esContinuous)
				if active {
					flags |= esSystemRequired
				}
				_, _, _ = pSetThreadExecState.Call(flags)
			}
		}()
	})
	select {
	case sleepCh <- on:
	default:
		// reemplazar estado anterior si está lleno
		select {
		case <-sleepCh:
		default:
		}
		select {
		case sleepCh <- on:
		default:
		}
	}
}

func openBrowserURL(u string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}
