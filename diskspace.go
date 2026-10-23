package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// freeSpace mira el espacio libre donde se va a guardar. Si la carpeta de destino
// todavía no existe, mira la primera carpeta existente hacia arriba.
func (a *App) freeSpace(dir string) (int64, error) {
	if a.freeFn != nil {
		return a.freeFn(dir)
	}
	d := dir
	for i := 0; i < 64; i++ {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return diskFree(d)
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	return 0, fmt.Errorf("no pude revisar el espacio libre de %s", dir)
}

// fmtBytes escribe un tamaño con palabras simples: 1,5 GB.
func fmtBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
