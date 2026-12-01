//go:build windows

package main

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

const (
	winW, winH       = 1080, 740
	minWinW, minWinH = 820, 600
)

// preloadLoader escribe WebView2Loader.dll en disco y lo carga desde ahí
// (más limpio para el antivirus que cargarlo desde la memoria).
func preloadLoader(dir string) {
	p := filepath.Join(dir, "WebView2Loader.dll")
	b := webviewloader.WebView2Loader
	if st, err := os.Stat(p); err != nil || st.Size() != int64(len(b)) {
		if err := os.WriteFile(p, b, 0o755); err != nil {
			return
		}
	}
	_, _ = windows.LoadLibrary(p)
}

// runNativeWindow abre la ventana de la app con WebView2 (el motor de Edge que ya
// trae Windows 10/11). Devuelve false si no se pudo, para usar el plan B.
func runNativeWindow(a *App, url string, quit <-chan struct{}) (shown bool) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("ventana: %v", r)
			shown = false
		}
	}()
	runtime.LockOSThread()
	preloadLoader(a.dataDir)
	if v, err := webviewloader.GetInstalledVersion(); err != nil || v == "" {
		log.Printf("WebView2 no disponible (version=%q err=%v)", v, err)
		return false
	}

	scale := dpiScale()
	sw, sh := systemMetric(0), systemMetric(1)
	w, h := int(winW*scale), int(winH*scale)
	if sw > 0 && w > sw*92/100 {
		w = sw * 92 / 100
	}
	if sh > 0 && h > sh*90/100 {
		h = sh * 90 / 100
	}
	wv := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  filepath.Join(a.dataDir, "webview"),
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title: appTitle, Width: uint(w), Height: uint(h), Center: true,
		},
	})
	if wv == nil {
		return false
	}
	defer wv.Destroy()
	hwnd := uintptr(wv.Window())
	wv.SetSize(int(minWinW*scale), int(minWinH*scale), webview2.HintMin)
	setWindowIcons(hwnd)
	if systemUsesDarkTheme() {
		setDarkTitleBar(hwnd)
	}
	a.mu.Lock()
	a.win = &winHandle{hwnd: hwnd}
	a.mu.Unlock()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-quit:
			wv.Terminate()
		case <-done:
		}
	}()
	wv.Navigate(url)
	go uiWatchdog(a, url)
	wv.Run()
	return true
}

// uiWatchdog: si en 15 s la interfaz no se conectó (ventana en blanco), abre
// además una ventana de Edge en modo "app" para que la persona no se quede sin usar el programa.
func uiWatchdog(a *App, url string) {
	time.Sleep(15 * time.Second)
	if a.subscriberCount() > 0 {
		return
	}
	log.Printf("la ventana no cargó la interfaz; abro el plan B")
	openAppBrowser(a, url)
}

// runFallbackWindow: si no hay WebView2, abre Edge/Chrome en modo "app" (ventana
// sin barra de direcciones). Termina cuando la interfaz deja de estar conectada.
func runFallbackWindow(a *App, url string, quit <-chan struct{}) {
	openAppBrowser(a, url)
	waitForUIGone(a, quit)
}

func openAppBrowser(a *App, url string) {
	if exe := findAppBrowser(); exe != "" {
		cmd := exec.Command(exe, "--app="+url, "--user-data-dir="+filepath.Join(a.dataDir, "browser"),
			"--no-first-run", "--no-default-browser-check", "--window-size=1080,740")
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
		} else {
			_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
		}
	} else {
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
}

func findAppBrowser() string {
	var cands []string
	for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
		base := os.Getenv(env)
		if base == "" {
			continue
		}
		cands = append(cands,
			filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(base, `Google\Chrome\Application\chrome.exe`),
		)
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func waitForUIGone(a *App, quit <-chan struct{}) {
	seen := false
	var goneSince time.Time
	t := time.NewTicker(time.Second)
	defer t.Stop()
	start := time.Now()
	for {
		select {
		case <-quit:
			return
		case <-t.C:
		}
		if a.subscriberCount() > 0 {
			seen, goneSince = true, time.Time{}
			continue
		}
		if !seen {
			if time.Since(start) > 45*time.Second {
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
