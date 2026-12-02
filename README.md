# Pásalo

Pasa archivos, carpetas (incluso de más de 2 TB) y texto rápido entre computadores **Windows, Mac y celulares (iPhone/Android)**:
- **En distintos Wi-Fi o ciudades SIN CUENTAS (ej. Bogotá ↔ Riohacha):** quien recibe abre **Recibir** y obtiene un código corto (ej. `482-sol-mar`). Se lo pasa por WhatsApp a quien envía, este lo escribe en **Enviar → Conectar** y listo: conexión **P2P directa cifrada (ICE + QUIC HTTP/3 con 4 carriles paralelos + RS-FEC adaptativo + TLS 1.3)** y respaldo automático WebRTC para versiones anteriores, sin crear cuentas ni instalar nada aparte.
- **Con iPhone, Android o PC sin Pásalo (Celular QR):** activa **Celular QR** en el mismo Wi-Fi, escanea el QR con la cámara y sube fotos/videos en calidad original o descarga archivos (o un `.zip` al vuelo) directo desde el navegador.
- **En el mismo Wi-Fi o cable:** aparecen solos automáticamente sin internet ni servidor, con **Equipos de confianza** (auto-aceptar por certificado TLS) y **texto/enlaces rápidos**.
- **Mis propios equipos (Tailscale opcional en Ajustes):** si quieres tener tus propios PCs o Mac vinculados siempre sin escribir código, con diagnóstico en vivo de ruta directa vs relé DERP.

## Cómo se usa

**Entre ciudades o distintos Wi-Fi (sin cuentas, para enviarle a cualquier persona):**
1. **Equipo que recibe:** abrir Pásalo → **Recibir** → copiar el código corto (ej. `482-sol-mar`) y pasarlo por WhatsApp.
2. **Equipo que envía:** abrir Pásalo → **Enviar** → elegir/arrastrar/pegar archivos (`Ctrl+V` en Windows, `⌘V` en Mac) → escribir `482-sol-mar` en **Conectar por código** → tocar el equipo cuando aparezca.
3. El que recibe pulsa **Aceptar** (se puede quitar en *Preguntarme antes de recibir*). Los archivos van cifrados de computador a computador y se pueden pausar y reanudar aunque pesen más de 2 TB.

**En la misma red (Wi-Fi o cable):**
- Abre **Recibir** en un equipo y **Enviar** en el otro: se encuentran automáticamente sin escribir nada.

**Desde el Explorador de archivos (Windows):** en **Ajustes → Instalar en este equipo** (o el botón del inicio). Después:

- Clic derecho en un archivo o carpeta → **Enviar con Pásalo** (en Windows 11: *Mostrar más opciones* primero).
- Con muchos archivos: clic derecho → **Enviar a → Pásalo**.
- Para anclarlo: buscar *Pásalo* en Inicio → clic derecho → *Anclar a la barra de tareas*.

No necesita permisos de administrador. Todo se instala solo para el usuario actual.

### Que salga en el botón «Compartir» de Windows (opcional)

Para que Pásalo aparezca en la lista de *Compartir* (junto a WhatsApp, Outlook, Teams…):

1. **Ajustes → Botón «Compartir» de Windows → Activar en Compartir.**
2. Si Windows lo pide, activar **Modo de programador** (el botón *Abrir ajustes de Windows* lleva directo) y pulsar *Ya lo activé*.
3. Probar: clic derecho en un archivo → **Compartir** (en Windows 11 es el icono de Compartir del menú) → **Pásalo**.

Windows solo muestra ahí programas "empaquetados". Pásalo registra un paquete mínimo (`sharepkg/`) cuyo receptor
(`share/`, C#) toma los archivos que Windows comparte y se los pasa a la ventana de Pásalo.
Registrar un paquete sin firmar exige el Modo de programador; no se instala nada fuera de tu usuario.
Para quitarlo: *Quitar de Compartir* en Ajustes.

Si no aparece el otro equipo: escribir su dirección en *¿No aparece? Conéctalo con su dirección*
(se ve en la pantalla Recibir del otro equipo, tanto LAN `192.168.x.x` como Internet `100.x.y.z`).

## Primer uso en Windows y Mac

**Windows:**
- **SmartScreen** ("Windows protegió su PC"): el programa no está firmado digitalmente. *Más información → Ejecutar de todas formas*.
- **Firewall**: la primera vez Windows pide permiso de red. Marcar **Redes privadas** y *Permitir acceso*;
  sin eso este equipo puede enviar, pero no recibir en red local.
- Usa **WebView2** (viene con Windows 10/11 actualizado). Si falta, abre la interfaz con Edge o Chrome.

**Mac (Apple Silicon M1–M4 e Intel):**
- Descarga **`Pasalo-macos-apple-silicon.zip`** (Mac con chip M1/M2/M3/M4) o **`Pasalo-macos-intel.zip`** (Mac Intel), descomprime y arrastra **`Pasalo.app`** a *Aplicaciones*.
- **Primera apertura (Gatekeeper):** al no llevar firma de pago de Apple Developer, en macOS Sequoia (15+) abre `Pasalo.app` y luego pulsa **Abrir igualmente** en *Ajustes del Sistema → Privacidad y seguridad* (en versiones anteriores: clic derecho en `Pasalo.app` → **Abrir**). Solo se hace una vez.
- **Permiso de red local:** si macOS pregunta si Pásalo puede buscar dispositivos en redes locales, pulsa **Permitir**.
- **Pegar desde Finder:** copia archivos o carpetas con `⌘C` en Finder y pégalos en Pásalo con `⌘V` (sin límite de 100 MB, soporta carpetas de varios TB).

## Cómo funciona

| Qué | Detalle |
|---|---|
| Búsqueda local | UDP en la red local, puerto 47625. Solo anuncia el equipo mientras está en modo **Recibir**; solo busca mientras la pantalla **Enviar** está abierta. |
| Conexión por código P2P | Túnel directo **ICE + QUIC HTTP/3** (4 conexiones paralelas multiplexadas sobre un solo socket UDP con búferes ampliados a 7 MiB y **RS-FEC adaptativo** que recupera pérdidas en redes Wi-Fi/móviles sin penalizar redes limpias). Mantiene respaldo automático WebRTC para equipos con v2.5 o anterior. |
| Conexión por Internet (Mis equipos) | Motor **Tailscale (`tsnet`) embebido** dentro del binario (WireGuard P2P en espacio de usuario, sin permisos de administrador ni programas externos). Detecta en vivo si la ruta es directa o por relé DERP y siempre prefiere Wi-Fi local si están en la misma red. |
| Transferencia (>2 TB) | TLS 1.3 (QUIC HTTP/3 en P2P) o HTTPS (TLS 1.2+ en LAN/Tailscale) con certificado propio verificado por huella SHA-256 y mTLS para Equipos de confianza. Protocolo v3 con **bloques adaptativos (8 MiB / 4 hilos en LAN; 1 MiB / 8 hilos en WAN)**, **compresión inteligente Zstd** al vuelo para archivos compresibles, **finalización en 1 RTT** para archivos pequeños, verificación **SHA-256 por bloque**, **reanudación persistente**, reconexión automática, chequeo de espacio libre y prevención de suspensión. |
| Seguridad al recibir | Solo acepta si está en modo **Recibir**; por defecto pide confirmación (auto-aprueba reanudaciones de transferencias ya aceptadas y Equipos de confianza); ignora rutas con `..`, nombres reservados de Windows y nunca pisa archivos (agrega ` (1)`). |
| Interfaz | Página local en `127.0.0.1:47611` con token; la ventana es WebView2 en Windows o navegador/app nativa en macOS. Nada de la interfaz sale del equipo. |
| Una sola ventana | Si ya está abierto, el clic derecho y *Compartir* le mandan los archivos a esa ventana (`/api/open` en el puerto local, sin token pero sin aceptar peticiones de páginas web). |
| Datos | `%AppData%\Pasalo` en Windows o `~/Library/Application Support/Pasalo` en macOS (ajustes, certificado, registro `pasalo.log`, estado de reanudación `resume/` y estado remoto `remote/`). |

## Compilar

Necesita [Go](https://go.dev/dl/) (la versión de `go.mod`). El receptor de Compartir ya viene compilado en `sharepkg/`;
si tienes el SDK de .NET, `build` lo recompila. Desde PowerShell 7: `pwsh -File .\build.ps1`
o, en Linux/macOS/WSL: `./build.sh`. Resultado: `dist/Pasalo.exe` (un solo archivo, sin instalador).

```bash
go test -race ./...          # pruebas de envío, bloques, QUIC+FEC, reanudación, corrupción, descubrimiento y seguridad
go run . --no-window         # modo prueba: imprime la dirección y el token de la interfaz
```

Si cambias el icono o los datos de versión: edita `assets/icon.svg` / `winres/winres.json`,
regenera `winres/icon.ico` y ejecuta `go run github.com/tc-hib/go-winres@latest make --arch amd64`.

## Estructura

```
main.go            arranque, una sola copia, puertos y ciclo de vida remoto
app.go             estado de la aplicación, espacio libre y control de suspensión
peer.go            protocolo entre equipos (TLS, oferta, recepción/envío v1/v2/v3)
transfer_v2.go     motor >2 TB: bloques paralelos LAN/WAN, Zstd, 1-RTT, SHA-256, reanudación y reconexión
p2p_code.go        código P2P corto sin cuentas, señalización cifrada AES-256-GCM y respaldo WebRTC
p2p_quic.go        túnel directo ICE + QUIC HTTP/3 multi-conexión con TLS 1.3 / mTLS y búferes UDP ampliados
p2p_fec.go         corrección adaptativa Reed-Solomon (RS-FEC) para redes WAN con pérdida de paquetes
remote.go          Tailscale embebido (tsnet), login en navegador, descubrimiento remoto y diagnóstico de ruta
discovery.go       búsqueda de equipos por UDP, IP manual y coordinación remota
ui.go              servidor local de la interfaz (API, drag & drop, portapapeles, pausa/reanudar y eventos SSE)
clipboard_*.go     lectura nativa del portapapeles de Windows (CF_HDROP para Ctrl+V) y apertura de carpetas
disk_*.go, sleep_*.go
                   espacio libre en disco y prevención de suspensión en Windows
share.go, share_*.go  registro del botón Compartir de Windows
share/             receptor de Compartir (C#, .NET Framework 4.8)
sharepkg/          manifiesto y receptor ya compilado que se instalan al activar Compartir
window_windows.go, platform_windows.go, integration_windows.go
                   ventana WebView2, plan B con Edge, instalación en Windows
web/               interfaz (HTML, CSS, JS, tema claro/oscuro, sparkline SVG, tipografía e iconos, sin internet)
```

## Límites conocidos

- Al **arrastrar y soltar** archivos a la ventana se admiten archivos de hasta 100 MB; para archivos más grandes (hasta +2 TB) o carpetas completas, copia en el Explorador con `Ctrl+C` y pega en Pásalo con `Ctrl+V` (o usa los botones *Archivos* / *Carpeta* / clic derecho).
- El botón *Compartir* necesita el Modo de programador de Windows (paquete sin firmar) y que Pásalo esté instalado en este equipo.
- Para el modo **Por Internet**, ambos equipos deben iniciar sesión una sola vez con la misma cuenta gratuita de Tailscale (o compartir el equipo desde el panel de Tailscale).
