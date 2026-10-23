package main

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
)

// sharePkg es el paquete mínimo que registra a Pásalo como destino del botón
// «Compartir» de Windows (manifiesto + programa receptor + iconos).
//
//go:embed sharepkg
var sharePkg embed.FS

// shareExeEmbedded dice si el receptor (PasaloShare.exe) quedó dentro del programa.
// Si se compiló sin .NET y sin el .exe ya hecho, el botón «Compartir» no se ofrece
// (en vez de ofrecerlo y fallar al activarlo).
func shareExeEmbedded() bool {
	st, err := fs.Stat(sharePkg, "sharepkg/PasaloShare.exe")
	return err == nil && !st.IsDir() && st.Size() > 0
}

func extractSharePkg(dir string) error {
	return fs.WalkDir(sharePkg, "sharepkg", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel("sharepkg", filepath.FromSlash(p))
		target := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := sharePkg.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}
