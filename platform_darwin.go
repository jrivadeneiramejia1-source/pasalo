//go:build darwin

package main

import (
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

func knownFolder(key string) string {
	if key == "videos" {
		return filepath.Join(homeDir(), "Movies")
	}
	return fallbackFolder(key)
}

func revealInFileManager(path string) {
	clean := filepath.Clean(path)
	if st, err := os.Stat(clean); err == nil && !st.IsDir() {
		_ = exec.Command("open", "-R", clean).Start()
		return
	}
	_ = exec.Command("open", clean).Start()
}

func integrationSupported() bool         { return false }
func detectIntegration() IntegrationView { return IntegrationView{} }
func doInstall() error                   { return nil }
func doUninstall() error                 { return nil }
func allowForeground(pid int)            {}
func finishPendingUninstallCleanup()     {}

func terminateProcessByPID(pid int) {
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

func openNetworkSettings() {
	_ = exec.Command("open", "x-apple.systempreferences:com.apple.Network-Settings.extension").Start()
}

func openFirewallSettings() {
	_ = exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Firewall").Start()
}

type macBrowser struct {
	appName string
	binPath string
}

var macAppBrowsers = []macBrowser{
	{appName: "Google Chrome", binPath: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
	{appName: "Microsoft Edge", binPath: "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"},
	{appName: "Brave Browser", binPath: "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"},
	{appName: "Chromium", binPath: "/Applications/Chromium.app/Contents/MacOS/Chromium"},
	{appName: "Vivaldi", binPath: "/Applications/Vivaldi.app/Contents/MacOS/Vivaldi"},
}

func findMacAppBrowser() (macBrowser, bool) {
	home := homeDir()
	for _, b := range macAppBrowsers {
		if _, err := os.Stat(b.binPath); err == nil {
			return b, true
		}
		userBin := filepath.Join(home, b.binPath[1:])
		if _, err := os.Stat(userBin); err == nil {
			return macBrowser{appName: b.appName, binPath: userBin}, true
		}
	}
	return macBrowser{}, false
}

type macWindow struct {
	mu         sync.Mutex
	app        *App
	url        string
	browserApp string
}

func (w *macWindow) Handle() uintptr { return 0 }

func (w *macWindow) Focus() {
	w.mu.Lock()
	browser := w.browserApp
	u := w.url
	a := w.app
	w.mu.Unlock()

	if a != nil && a.subscriberCount() == 0 {
		w.launch()
		return
	}
	if browser != "" {
		_ = exec.Command("open", "-a", browser).Start()
		return
	}
	_ = exec.Command("open", u).Start()
}

func (w *macWindow) Attention() {
	// Sin API nativa de rebote de Dock sin CGO; la UI reproduce aviso sonoro y resalta la solicitud.
}

func (w *macWindow) launch() {
	w.mu.Lock()
	a := w.app
	u := w.url
	w.mu.Unlock()

	if b, ok := findMacAppBrowser(); ok {
		cmd := exec.Command(b.binPath,
			"--app="+u,
			"--user-data-dir="+filepath.Join(a.dataDir, "browser"),
			"--no-first-run",
			"--no-default-browser-check",
			"--window-size=1080,740",
		)
		if err := cmd.Start(); err == nil {
			w.mu.Lock()
			w.browserApp = b.appName
			w.mu.Unlock()
			go func() { _ = cmd.Wait() }()
			return
		}
		log.Printf("no pude abrir %s en modo app; uso el navegador predeterminado", b.appName)
	}
	w.mu.Lock()
	w.browserApp = ""
	w.mu.Unlock()
	_ = exec.Command("open", u).Start()
}

// runNativeWindow en macOS abre la interfaz en modo ventana de app (Chrome/Edge/Brave)
// o en Safari, y mantiene vivo Pásalo mientras la ventana siga abierta o haya envíos activos.
func runNativeWindow(a *App, url string, quit <-chan struct{}) bool {
	mw := &macWindow{app: a, url: url}
	a.mu.Lock()
	a.win = mw
	a.mu.Unlock()
	mw.launch()
	waitForMacSession(a, quit)
	return true
}

func waitForMacSession(a *App, quit <-chan struct{}) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	seen := false
	var goneSince time.Time
	start := time.Now()
	t := time.NewTicker(time.Second)
	defer t.Stop()

	for {
		select {
		case <-quit:
			return
		case <-sig:
			return
		case <-t.C:
		}
		if a.subscriberCount() > 0 {
			seen = true
			goneSince = time.Time{}
			continue
		}
		if a.hasActiveTransfer() {
			goneSince = time.Time{}
			continue
		}
		if !seen {
			if time.Since(start) > 90*time.Second {
				return
			}
			continue
		}
		if goneSince.IsZero() {
			goneSince = time.Now()
		} else if time.Since(goneSince) > 12*time.Second {
			return
		}
	}
}

// runFallbackWindow se usa con --no-window (pruebas o modo sin ventana).
func runFallbackWindow(a *App, url string, quit <-chan struct{}) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(ch)
	select {
	case <-ch:
	case <-quit:
	}
}
