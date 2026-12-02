package main

import (
	"bytes"
	"encoding/json"
	"errors"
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
var version = "2.6.0"

const defaultUIPort = 47611

var errReplacedPrimary = errors.New("se cerró una versión anterior para actualizar")

func init() { runtime.LockOSThread() } // la ventana nativa debe vivir en el hilo principal

func main() {
	os.Args = filterLaunchArgs(os.Args)
	var (
		dataFlag  = flag.String("data", "", "carpeta donde se guardan los ajustes")
		uiPort    = flag.Int("ui-port", defaultUIPort, "puerto local de la interfaz (0 = cualquiera)")
		peerPort  = flag.Int("port", defaultPeerPort, "puerto TCP para recibir archivos")
		discPort  = flag.Int("disc-port", defaultDiscPort, "puerto UDP para encontrar equipos")
		discExtra = flag.String("disc-targets", "", "destinos UDP extra, separados por coma (host:puerto)")
		doInst    = flag.Bool("install", false, "instalar (menú clic derecho, Enviar a, Inicio) y salir")
		doUninst  = flag.Bool("uninstall", false, "quitar la integración con Windows y salir")
		headless  = flag.Bool("no-window", false, "no abrir ventana (pruebas)")
		showVer   = flag.Bool("version", false, "mostrar la versión")
	)
	flag.Parse()
	if *showVer {
		fmt.Println(version)
		return
	}

	dataDir := dataDirectory(*dataFlag)
	_ = os.MkdirAll(dataDir, 0o755)
	setupLog(dataDir)

	if *doInst || *doUninst {
		var err error
		if *doInst {
			err = doInstall()
		} else {
			stopRunningPrimary(*uiPort, 0)
			err = doUninstall()
			if err == nil {
				finishPendingUninstallCleanup()
			}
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
		// Ya hay otra copia abierta: si es más antigua, la cerramos y abrimos esta nueva versión;
		// si es igual o más reciente, le pasamos los archivos y salimos.
		ferr := forwardToPrimary(*uiPort, paths)
		if ferr == nil {
			return
		}
		if errors.Is(ferr, errReplacedPrimary) && *uiPort > 0 {
			for i := 0; i < 15; i++ {
				ln, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(*uiPort))
				if err == nil {
					break
				}
				time.Sleep(150 * time.Millisecond)
			}
		}
		if err != nil {
			log.Printf("no pude hablar con la otra copia (%v); abro una independiente", ferr)
			if ln, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				log.Fatalf("no pude abrir la interfaz local: %v", err)
			}
		}
	}

	app := newApp(dataDir)
	defer func() {
		setKeepAwake(false)
		app.webShare.stop()
		app.p2p.stop()
		app.remote.stop()
		finishPendingUninstallCleanup()
	}()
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
	if app.cfg.RemoteEnabled {
		_ = app.remote.start()
	}
	app.refreshIntegration()
	if v := app.integration.view(); v.Supported && v.Installed && v.NeedsUpdate {
		if err := app.installIntegration(); err != nil {
			log.Printf("actualización automática pendiente: %v", err)
		} else {
			log.Printf("Pásalo actualizado automáticamente en el sistema a v%s", version)
		}
	}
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
	if !runNativeWindow(app, url, ui.quit) {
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

type pingInfo struct {
	App     string `json:"app"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

func pingPrimary(cl *http.Client, base string) (pingInfo, error) {
	var info pingInfo
	resp, err := cl.Get(base + "/api/ping")
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&info); err != nil {
		return info, err
	}
	return info, nil
}

// stopRunningPrimary cierra limpiamente una instancia de Pásalo abierta en port
// (por /api/replace o terminando su PID en versiones anteriores) y espera a que libere el puerto.
func stopRunningPrimary(port int, knownPID int) bool {
	if port <= 0 {
		return false
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	cl := &http.Client{Timeout: 2 * time.Second}
	pid := knownPID
	if pid <= 0 {
		info, err := pingPrimary(cl, base)
		if err != nil || info.App != "pasalo" {
			return false
		}
		pid = info.PID
	}
	replacedGracefully := false
	if resp, err := cl.Post(base+"/api/replace", "application/json", nil); err == nil {
		resp.Body.Close()
		replacedGracefully = resp.StatusCode == 200
	}
	if !replacedGracefully && pid > 0 {
		terminateProcessByPID(pid)
	}
	deadline := time.Now().Add(3 * time.Second)
	fallbackDone := !replacedGracefully
	for time.Now().Before(deadline) {
		probe, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			probe.Close()
			return true
		}
		if !fallbackDone && time.Until(deadline) < 1500*time.Millisecond && pid > 0 {
			terminateProcessByPID(pid)
			fallbackDone = true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// forwardToPrimary entrega los archivos a la copia que ya está abierta
// (se la encuentra por el puerto fijo de la interfaz local). Si la copia abierta
// es una versión anterior a esta, la cierra y devuelve errReplacedPrimary para que
// arranque directamente la versión nueva.
func forwardToPrimary(port int, paths []string) error {
	if port <= 0 {
		return fmt.Errorf("no hay otra copia")
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	cl := &http.Client{Timeout: 3 * time.Second}
	var last error
	for i := 0; i < 8; i++ { // la otra copia puede estar arrancando
		info, err := pingPrimary(cl, base)
		if err == nil {
			if info.App == "pasalo" {
				if compareSemver(version, info.Version) > 0 {
					log.Printf("versión más nueva (%s > %s): cerrando copia anterior para actualizar", version, info.Version)
					stopRunningPrimary(port, info.PID)
					return errReplacedPrimary
				}
				allowForeground(info.PID)
				body, _ := json.Marshal(map[string]any{"paths": paths})
				resp, err2 := cl.Post(base+"/api/open", "application/json", bytes.NewReader(body))
				if err2 == nil {
					resp.Body.Close()
					if resp.StatusCode == 200 {
						return nil
					}
					err = fmt.Errorf("respuesta %d", resp.StatusCode)
				} else {
					err = err2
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
