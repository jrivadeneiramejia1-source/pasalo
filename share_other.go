//go:build !windows

package main

func shareSupported() bool    { return false }
func shareRegistered() bool   { return false }
func devModeEnabled() bool    { return false }
func doShareInstall() error   { return nil }
func doShareUninstall() error { return nil }
func openDevSettings()        {}
