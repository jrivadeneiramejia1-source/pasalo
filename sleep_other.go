//go:build !windows && !darwin

package main

import (
	"os/exec"
	"runtime"
)

func setKeepAwake(on bool) {}

func openBrowserURL(u string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", u).Start()
	default:
		if p, err := exec.LookPath("xdg-open"); err == nil {
			_ = exec.Command(p, u).Start()
		}
	}
}
