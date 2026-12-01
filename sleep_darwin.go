//go:build darwin

package main

import (
	"os"
	"os/exec"
	"strconv"
	"sync"
)

var (
	caffeinateMu  sync.Mutex
	caffeinateCmd *exec.Cmd
)

// setKeepAwake evita que macOS entre en suspensión mientras hay transferencias activas
// usando la herramienta integrada caffeinate vinculada al PID actual.
func setKeepAwake(on bool) {
	caffeinateMu.Lock()
	defer caffeinateMu.Unlock()
	if on {
		if caffeinateCmd != nil {
			return
		}
		cmd := exec.Command("caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
		if err := cmd.Start(); err == nil {
			caffeinateCmd = cmd
			go func(c *exec.Cmd) {
				_ = c.Wait()
				caffeinateMu.Lock()
				if caffeinateCmd == c {
					caffeinateCmd = nil
				}
				caffeinateMu.Unlock()
			}(cmd)
		}
		return
	}
	if caffeinateCmd != nil {
		if caffeinateCmd.Process != nil {
			_ = caffeinateCmd.Process.Kill()
		}
		caffeinateCmd = nil
	}
}

func openBrowserURL(u string) {
	_ = exec.Command("open", u).Start()
}
