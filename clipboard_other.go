//go:build !windows && !darwin

package main

import (
	"os/exec"
	"runtime"
)

func clipboardFilePaths() ([]string, error) { return nil, nil }

func openFolder(path string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", path).Start()
	default:
		if p, err := exec.LookPath("xdg-open"); err == nil {
			_ = exec.Command(p, path).Start()
		}
	}
}
