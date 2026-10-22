//go:build !windows

package main

import "github.com/ncruces/zenity"

func parentOptions(uintptr) []zenity.Option { return nil }
