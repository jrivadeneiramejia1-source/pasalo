package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

// version se reemplaza al compilar (-ldflags "-X main.version=...").
var version = "1.3.0"

const defaultUIPort = 47611

func init() { runtime.LockOSThread() } // la ventana de Windows debe vivir en el hilo principal

func main() {
	var (
		dataFlag  = flag.String("data", "", "carpeta donde se guardan los ajustes")
		uiPort    = flag.Int("ui-port", defaultUIPort, "puerto local de la interfaz (0 = cualquiera)")
		peerPort  = flag.Int("port", defaultPeerPort, "puerto TCP para recibir archivos")
		discPort  = flag.Int("disc-port", defaultDiscPort, "puerto UDP para encontrar equipos")
		discExtra = flag.String("disc-targets", "", "destinos UDP extra, separados por coma (host:puerto)")
		doInst    = flag.Bool("install", false, "instalar (menú clic derecho, Enviar a, Inicio) y salir")
		doUninst  = flag.Bool("uninstall", false, "quitar la integración con Windows y salir")
		fixFW     = flag.Bool("fix-firewall", false, "permitir Pásalo en el Firewall de Windows (pide administrador) y salir")
		headless  = flag.Bool("no-window", false, "no abrir ventana (pruebas)")
		showVer   = flag.Bool("version", false, "mostrar la versión")
	)
	flag.Parse()
	if *showVer {
		fmt.Println(version)
		return
	}

	if *fixFW {
		os.Exit(runFirewallFixAsAdmin())
	}

	dataDir := dataDirectory(*dataFlag)
	_ = os.MkdirAll(dataDir, 0o755)
	setupLog(dataDir)

	if *doInst || *doUninst {
		var err error
		if *doInst {
			err = doInstall()
		} else {
			err = doUninstall()
		}
		if err != nil {
			log.Printf("error: %v", err)
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	var paths []string
	for _, p := range flag.Args() {
		if abs, err := filepath.Abs(p); err == nil {
			paths = append(paths, abs)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(*uiPort))
	if err != nil {
		// ya hay otra copia abierta: le pasamos los archivos y salimos
		ferr := forwardToPrimary(*uiPort, paths)
		if ferr == nil {
			return
		}
		log.Printf("no pude hablar con la otra copia (%v); abro una independiente", ferr)
		if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
			log.Fatalf("no pude abrir la interfaz local: %v", err)
		}
	}

	app := newApp(dataDir)
	cert, fp, err := loadOrCreateCert(dataDir)
	if err != nil {
		log.Fatalf("no pude crear el certificado: %v", err)
	}
	app.cert, app.fp = cert, fp
	if err := app.startPeerServer(*peerPort); err != nil {
		log.Printf("%v (se puede enviar, pero no recibir)", err)
	}
	app.discPort = *discPort
	app.startDiscovery(*discPort, *discExtra)
	app.refreshIntegration()
	go app.refreshFirewall()
	go app.hotspotRefresh()
	if len(paths) > 0 {
		app.addPaths(paths)
		app.openSeq, app.openMode = 1, "send"
	}

	ui := newUIServer(app, randomID(16))
	ui.serve(ln)
	url := fmt.Sprintf("http://127.0.0.1:%d/", ui.port)
	log.Printf("Pásalo %s listo en %s (recibir en el puerto %d)", version, url, app.peerPort)
	if *headless {
		fmt.Println(url)
		fmt.Println(ui.token)
		runFallbackWindow(app, url, ui.quit)
		return
	}
	if !runNativeWindow(app, url) {
		runFallbackWindow(app, url, ui.quit)
	}
}

func setupLog(dir string) {
	p := filepath.Join(dir, "pasalo.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 512<<10 {
		_ = os.Remove(p)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	if runtime.GOOS == "windows" {
		log.SetOutput(f)
	} else {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	}
}

// forwardToPrimary entrega los archivos a la copia que ya está abierta
// (se la encuentra por el puerto fijo de la interfaz local).
func forwardToPrimary(port int, paths []string) error {
	if port <= 0 {
		return fmt.Errorf("no hay otra copia")
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	cl := &http.Client{Timeout: 3 * time.Second}
	var last error
	for i := 0; i < 8; i++ { // la otra copia puede estar arrancando
		resp, err := cl.Get(base + "/api/ping")
		if err == nil {
			var info struct {
				App string `json:"app"`
				PID int    `json:"pid"`
			}
			_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&info)
			resp.Body.Close()
			if info.App == "pasalo" {
				allowForeground(info.PID)
				body, _ := json.Marshal(map[string]any{"paths": paths})
				resp, err = cl.Post(base+"/api/open", "application/json", bytes.NewReader(body))
				if err == nil {
					resp.Body.Close()
					if resp.StatusCode == 200 {
						return nil
					}
					err = fmt.Errorf("respuesta %d", resp.StatusCode)
				}
			} else {
				err = fmt.Errorf("el puerto lo usa otro programa")
			}
		}
		last = err
		time.Sleep(250 * time.Millisecond)
	}
	return last
}
