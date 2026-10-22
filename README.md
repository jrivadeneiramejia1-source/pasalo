# Pásalo

Pasa archivos y carpetas de un computador Windows a otro por la misma red (Wi-Fi o cable).
Sin Bluetooth, sin cuentas, sin internet y sin servidor: los archivos van directo de un equipo al otro
y se guardan en la carpeta que elijas. La app no guarda copias.

## Cómo se usa

**Equipo que recibe:** abrir Pásalo → **Recibir** → (elegir la carpeta si no es la de siempre) → esperar.
**Equipo que envía:** abrir Pásalo → **Enviar** → elegir archivos o carpetas → tocar el equipo en la lista.
El que recibe pulsa **Aceptar** (se puede quitar en *Preguntarme antes de recibir*).

**Desde el Explorador de archivos:** en **Ajustes → Instalar en este equipo** (o el botón del inicio). Después:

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
(se ve en la pantalla Recibir del otro equipo).

## Primer uso en Windows

- **SmartScreen** ("Windows protegió su PC"): el programa no está firmado digitalmente. *Más información → Ejecutar de todas formas*.
- **Firewall**: la primera vez Windows pide permiso de red. Marcar **Redes privadas** y *Permitir acceso*;
  sin eso este equipo puede enviar, pero no recibir.
- Usa **WebView2** (viene con Windows 10/11 actualizado). Si falta, abre la interfaz con Edge o Chrome.

## Cómo funciona

| Qué | Detalle |
|---|---|
| Búsqueda de equipos | UDP en la red local, puerto 47625. Solo anuncia el equipo mientras está en modo **Recibir**; solo busca mientras la pantalla **Enviar** está abierta. |
| Transferencia | HTTPS (TLS 1.2+) en el puerto TCP 47625 (o el siguiente libre hasta 47634), certificado propio por equipo. Se compara la huella anunciada en la búsqueda. |
| Seguridad al recibir | Solo acepta si está en modo **Recibir**; por defecto pide confirmación; ignora rutas con `..`, nombres reservados de Windows y nunca pisa archivos (agrega ` (1)`). |
| Interfaz | Página local en `127.0.0.1:47611` con token; la ventana es WebView2. Nada de la interfaz sale del equipo. |
| Una sola ventana | Si ya está abierto, el clic derecho y *Compartir* le mandan los archivos a esa ventana (`/api/open` en el puerto local, sin token pero sin aceptar peticiones de páginas web). |
| Datos | `%AppData%\Pasalo` (nombre del equipo, carpeta de destino, certificado, registro `pasalo.log`). |

## Compilar

Necesita [Go](https://go.dev/dl/) (la versión de `go.mod`). El receptor de Compartir ya viene compilado en `sharepkg/`;
si tienes el SDK de .NET, `build` lo recompila. Desde PowerShell 7: `pwsh -File .\build.ps1`
o, en Linux/macOS/WSL: `./build.sh`. Resultado: `dist/Pasalo.exe` (un solo archivo, sin instalador).

```bash
go test -race ./...          # pruebas de envío, recepción, cancelación, descubrimiento y seguridad
go run . --no-window         # modo prueba: imprime la dirección y el token de la interfaz
```

Si cambias el icono o los datos de versión: edita `assets/icon.svg` / `winres/winres.json`,
regenera `winres/icon.ico` y ejecuta `go run github.com/tc-hib/go-winres@latest make --arch amd64`.

## Estructura

```
main.go          arranque, una sola copia, puertos
share.go, share_*.go  registro del botón Compartir de Windows
share/           receptor de Compartir (C#, .NET Framework 4.8, un archivo de 9 KB)
sharepkg/        manifiesto y receptor ya compilado que se instalan al activar Compartir
app.go           estado de la aplicación y lo que ve la interfaz
peer.go          protocolo entre equipos (recibir y enviar)
discovery.go     búsqueda de equipos por UDP y por dirección IP
ui.go            servidor local de la interfaz (API + eventos)
window_windows.go, platform_windows.go, integration_windows.go
                 ventana WebView2, plan B con Edge, instalación en Windows
web/             interfaz (HTML, CSS, JS, tipografía e iconos, sin internet)
```

## Límites conocidos

- Arrastrar archivos a la ventana todavía no está; se eligen con los botones o con el clic derecho.
- Si se corta la conexión, el archivo se vuelve a enviar desde el principio (no reanuda).
- El botón *Compartir* necesita el Modo de programador de Windows (paquete sin firmar) y que Pásalo esté instalado en este equipo.
