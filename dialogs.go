package main

import (
	"errors"

	"github.com/ncruces/zenity"
)

var errDialogCanceled = errors.New("cancelado")

func dialogErr(err error) error {
	if errors.Is(err, zenity.ErrCanceled) {
		return errDialogCanceled
	}
	return err
}

// pickFiles abre el selector de archivos del sistema (varios a la vez).
func pickFiles(title string, parent uintptr) ([]string, error) {
	opts := append([]zenity.Option{zenity.Title(title)}, parentOptions(parent)...)
	paths, err := zenity.SelectFileMultiple(opts...)
	return paths, dialogErr(err)
}

// pickFolder abre el selector de carpetas del sistema.
func pickFolder(title, start string, parent uintptr) (string, error) {
	opts := append([]zenity.Option{zenity.Title(title), zenity.Directory()}, parentOptions(parent)...)
	if start != "" {
		opts = append(opts, zenity.Filename(start))
	}
	p, err := zenity.SelectFile(opts...)
	return p, dialogErr(err)
}
