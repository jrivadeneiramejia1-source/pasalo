//go:build windows

package main

import "github.com/ncruces/zenity"

func parentOptions(parent uintptr) []zenity.Option {
	if parent == 0 {
		return nil
	}
	return []zenity.Option{zenity.Attach(parent), zenity.Modal()}
}
