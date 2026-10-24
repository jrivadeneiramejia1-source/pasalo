# Pásalo

Pasa archivos y carpetas de un computador Windows a otro por la misma red (Wi-Fi o cable), y también
desde y hacia un teléfono. Sin cuentas, sin internet y sin servidor: los archivos van directo de un equipo
al otro y se guardan en la carpeta que elijas. La app no guarda copias. No hay límite de tamaño.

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

## Si el otro equipo no aparece o no llega nada

1. **En el equipo que recibe**, abre Pásalo → **Ajustes → Conexión → Arreglar conexión**. Casi siempre el problema es el
   Firewall de Windows: Pásalo lo detecta, lo muestra en la pantalla *Recibir* y este botón lo arregla (pide confirmar
   una vez con la ventana azul de Windows; con cuenta sin permisos pide la clave de un administrador).
2. En *Enviar* aparece **Buscar a fondo**, que revisa toda la red por si el router no deja pasar los anuncios.
3. Si ves el equipo con un aviso naranja, el mensaje dice exactamente qué pasa (Firewall, Pásalo cerrado, otra red).
   Si el equipo tiene un **antivirus con firewall propio** (ESET, Kaspersky, Avast…), «Arreglar conexión» no lo controla: hay que
   permitir Pásalo (o los puertos TCP 47625-47644 y UDP 47625) en ese programa.
4. Último recurso: escribir su dirección en *¿No aparece? Conéctalo con su dirección* (se ve en la pantalla Recibir del otro equipo).

### Si no están en la misma Wi-Fi (como ShareIt)

Pásalo necesita que los dos equipos estén en la misma red, pero uno puede **crear la red** y el otro unirse (*Recibir* o *Enviar* →
**Sin Wi-Fi en común**):
- **Crear Wi-Fi** (Windows): prende la zona Wi-Fi del computador, muestra su nombre y clave y dos códigos QR: el primero hace que el
  teléfono se una a esa Wi-Fi y el segundo abre Pásalo. Windows necesita tener alguna conexión (Wi-Fi o cable, aunque no haya internet)
  para poder compartirla; si no se puede, la app lo dice y se activa a mano en *Configuración → Red e Internet → Zona con cobertura
  inalámbrica móvil*. Los equipos conectados a ella aparecen solos en «Enviar» (la dirección del computador es 192.168.137.1).
- **Zona Wi-Fi del teléfono:** se activa en el teléfono y el computador se une a ella; funciona igual.
- **Cable de red directo** entre los dos computadores (el más rápido; Pásalo reconoce las direcciones automáticas 169.254.x.x).
- **Bluetooth:** botones *Emparejar*, *Enviar por Bluetooth* y *Recibir por Bluetooth* que abren el asistente de Bluetooth de Windows
  (`fsquirt`). Es el de Windows, no uno propio de Pásalo: ahí se eligen el teléfono y los archivos. Es muy lento (unos 100 a 300 KB/s):
  sirve para fotos y documentos; una película de 1,5 GB tardaría horas. No funciona con iPhone.

## Teléfonos

No hay que instalar nada en el teléfono: usa una página web de Pásalo (Android y iPhone). Un navegador no puede «esperar visitas»
como el programa del computador, por eso hay tres formas de usarla, de la más cómoda a la más independiente:

### 1. Con un computador que tenga Pásalo (la más cómoda)

- **Recibir desde el teléfono:** pantalla *Recibir* → **Recibir desde un teléfono** → escanear el código QR con la cámara.
- **Pasar archivos al teléfono:** pantalla *Enviar* → elegir archivos → **Enviar a un teléfono** → escanear el código.
  Las carpetas se bajan como un solo `.zip`.
- **De teléfono a teléfono:** abrir ese mismo código QR en **los dos** teléfonos. Cada uno ve al otro en la lista; tocar su nombre y
  elegir archivos. El otro teléfono acepta o rechaza.
  - **Directo (por defecto):** los dos teléfonos se conectan entre sí (WebRTC) y los archivos NO pasan por el computador;
    él solo ayuda a que se encuentren.
  - **Por el computador (buzón):** si la conexión directa no se puede (algunas redes no dejan que dos teléfonos se hablen) pasa solo
    a este modo, o se puede elegir a mano («Mandar por el computador») para archivos muy pesados: el computador los guarda aparte
    (en su carpeta de datos, **nunca** en la de recibidos), el otro teléfono los baja, y al terminar se borran. Se borran también a las
    6 horas o al cerrar Pásalo. El computador debe estar en modo **Recibir**.

### 2. Sin computador: teléfono con teléfono usando códigos QR

Los dos teléfonos abren la página «sin computador» (ver abajo cómo ponerla en un sitio web), en la misma Wi-Fi. Un teléfono pulsa
**Conectar con un código → mostrar mi código**; el otro **escanearlo** y muestra su propio código; el primero lo escanea y quedan
conectados. Se hace una vez por conexión. Si la cámara no sirve, se puede **copiar el código y pegarlo** (por WhatsApp, por ejemplo).
La página se guarda para usarla sin internet (service worker): hace falta internet solo la primera vez que se abre.

Para poner esa página en un sitio web (necesita HTTPS por la cámara y WebRTC): `tools/build-pages.sh` arma la carpeta `dist/pages`;
sirve cualquier hosting estático (Cloudflare Pages, GitHub Pages…). El flujo `.github/workflows/pages.yml` la publica en GitHub
Pages, pero **solo si se ejecuta a mano** (la página queda pública; en repositorios privados Pages exige un plan de pago).

### 3. Una app de teléfono de verdad

No existe todavía. Haría falta para recibir archivos pesadísimos sin límites de memoria del navegador (ver abajo) y para que el
teléfono pueda «esperar visitas» como el computador. No se puede hacer para iPhone sin cuenta de desarrollador de Apple.

### Cosas que conviene saber

- El teléfono debe estar en la **misma Wi-Fi** que el computador (o que el otro teléfono). La primera vez el navegador avisa
  «La conexión no es privada»: es normal, Pásalo usa un certificado propio (los datos van cifrados y no salen a internet).
  Tocar **Avanzado → Continuar**. El código QR del computador lleva una clave (fija, se guarda; se cambia con «Cambiar la clave»); sin
  ella el servidor responde «no existe».
- **Si al teléfono le sale un aviso rojo y no deja seguir:** en el código del teléfono, tocar «Usar el código sin aviso». Usa un puerto
  sin cifrar (TCP 47635-47644) que solo sirve la página del teléfono: abre sin avisos, pero otros conectados a esa Wi-Fi podrían espiar.
  Es opcional; el código normal sigue siendo el cifrado.
- **Dejarlo como icono en el teléfono:** la página trae las instrucciones al final («Dejar Pásalo como icono»). Como la clave es fija,
  el icono sigue sirviendo mientras el computador tenga Pásalo abierto y la misma dirección.
- **Enviar al computador y bajar del computador** no tienen límite de tamaño (van directo al disco, y si se corta se continúa).
- **Recibir directo en un teléfono** guarda el archivo en la memoria de la página hasta que se pulsa **Guardar**: archivos de más de
  ~1,5 GB pueden fallar según el teléfono (la app avisa). Para esos, usar «Por el computador».
- El teléfono debe tener la página abierta y la pantalla encendida mientras envía o recibe (la app pide que no se apague la pantalla).
- Si dos teléfonos no logran conectarse directo, casi siempre es la red (algunas redes de oficina o públicas aíslan a los equipos):
  usar «Por el computador» o el Wi-Fi del teléfono.

## Primer uso en Windows

- **SmartScreen** ("Windows protegió su PC"): el programa no está firmado digitalmente. *Más información → Ejecutar de todas formas*.
- **Firewall**: la primera vez Windows pide permiso de red. Marcar **Redes privadas** y *Permitir acceso*;
  sin eso este equipo puede enviar, pero no recibir. Si se pulsó *Cancelar*, o el programa se movió de carpeta
  (por ejemplo al instalarlo), usa **Ajustes → Conexión → Arreglar conexión**: crea reglas por puerto
  (TCP 47625-47644 y UDP 47625, solo para la red local, en todos los perfiles) y borra las de «Bloquear».
- Usa **WebView2** (viene con Windows 10/11 actualizado). Si falta, abre la interfaz con Edge o Chrome.

## Cómo funciona

| Qué | Detalle |
|---|---|
| Búsqueda de equipos | UDP en la red local, puerto 47625. Solo anuncia el equipo mientras está en modo **Recibir**; solo busca mientras la pantalla **Enviar** está abierta. El anuncio lleva **todas** las direcciones del equipo; antes de mostrarlo, Pásalo comprueba por TCP cuál de ellas responde de verdad, y si ninguna, lo marca «sin acceso» y explica por qué. Si en 6 segundos no aparece nadie, revisa la red directamente (**búsqueda a fondo**: solo redes locales, máximo un /24, puertos 47625-47629). |
| Transferencia | HTTPS (TLS 1.2+) en el puerto TCP 47625 (o el siguiente libre hasta 47634), certificado propio por equipo. Se compara la huella anunciada en la búsqueda. Se suben **4 archivos a la vez**. |
| Si se corta la conexión | El que recibe conserva lo ya guardado (archivo `.part`); el que envía pregunta hasta dónde llegó y **continúa desde ahí**, durante 2 minutos. Una conexión que se queda muda 30 s se corta y se reintenta. |
| Seguridad al recibir | Solo acepta si está en modo **Recibir**; por defecto pide confirmación; revisa que **quepa en el disco** antes de empezar; ignora rutas con `..`, nombres reservados de Windows y nunca pisa archivos (agrega ` (1)`). |
| Teléfono | Página web en el mismo puerto HTTPS, bajo `/m/<clave>/` (la clave va en el código QR). Reusa el mismo protocolo (incluida la reanudación); las descargas aceptan continuar un archivo cortado. Entre teléfonos: «sala» en el computador (mensajes de conexión) + WebRTC directo, o buzón de paso (`room.go`). Sin computador: WebRTC con códigos QR (`phoneweb/p2p.js`). |
| Interfaz | Página local en `127.0.0.1:47611` con token; la ventana es WebView2. Nada de la interfaz sale del equipo. |
| Una sola ventana | Si ya está abierto, el clic derecho y *Compartir* le mandan los archivos a esa ventana (`/api/open` en el puerto local, sin token pero sin aceptar peticiones de páginas web). |
| Datos | `%AppData%\Pasalo` (nombre del equipo, carpeta de destino, certificado, registro `pasalo.log`). |

## Compilar

Necesita [Go](https://go.dev/dl/) (la versión de `go.mod`). El receptor de Compartir (C#) no se guarda en git: lo compila
GitHub al hacer push (el `.exe` que baja de *Actions* ya lo trae) o `build` si tienes el SDK de .NET. Sin él, el programa
funciona igual y simplemente no ofrece el botón *Compartir*. Desde PowerShell 7: `pwsh -File .\build.ps1`
o, en Linux/macOS/WSL: `./build.sh`. Resultado: `dist/Pasalo.exe` (un solo archivo, sin instalador).

```bash
go test -race ./...          # envío, recepción, reanudar, cancelar, descubrimiento, Firewall, teléfono, sala y seguridad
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
reach.go         comprobar por TCP a qué direcciones se puede entrar, búsqueda a fondo, errores explicados
firewall*.go     detectar el Firewall de Windows y «Arreglar conexión» (reglas por puerto, pide administrador)
diskspace*.go    espacio libre del destino
phone.go, phoneweb/  versión para teléfono: página, descargas, código QR
nettools*.go     zona Wi-Fi de Windows (crear red propia, código QR de Wi-Fi) y asistente de Bluetooth de Windows
room.go          sala de teléfonos (mensajes de conexión) y buzón de paso por el computador
phoneweb/p2p.js  conexión directa entre teléfonos (WebRTC), códigos de conexión
tools/build-pages.sh   arma la página «sin computador» como sitio web estático
tools/e2e/       pruebas de punta a punta con navegadores de verdad (ver los comentarios de cada archivo)
ui.go            servidor local de la interfaz (API + eventos)
window_windows.go, platform_windows.go, integration_windows.go
                 ventana WebView2, plan B con Edge, instalación en Windows
web/             interfaz (HTML, CSS, JS, tipografía e iconos, sin internet)
```

## Límites conocidos

- Arrastrar archivos a la ventana todavía no está; se eligen con los botones o con el clic derecho.
- Si se cierra Pásalo en el equipo que recibe a mitad de una transferencia, esa sesión se pierde (los `.part` quedan en la carpeta de destino y se pueden borrar).
- El botón *Compartir* necesita el Modo de programador de Windows (paquete sin firmar) y que Pásalo esté instalado en este equipo.
- Fuera de la misma red no funciona (no hay servidor intermedio, a propósito). Ver «Si no están en la misma Wi-Fi».
- «Arreglar conexión» no puede saltarse una política de empresa que desactive las reglas locales del Firewall: ahí hay que pedírselo a quien administra el equipo.
- La parte de Windows (Firewall, zona Wi-Fi, Bluetooth, ventana, instalación) solo se puede probar en Windows; las pruebas automáticas la compilan y revisan, pero no la ejecutan.
