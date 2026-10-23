# Pásalo para el teléfono

Pasa archivos y carpetas entre **teléfonos y computadores** por la misma red Wi-Fi, sin cuentas, sin internet y sin servidor.
Habla el **mismo protocolo que Pásalo para Windows** (la carpeta de arriba), así que se entienden entre sí:
teléfono → PC, PC → teléfono y teléfono → teléfono.

Hecho con Flutter (un solo código para Android y iPhone).

## Cómo se usa

- **Recibir:** abrir Pásalo → **Recibir** → esperar. El que envía te ve por tu nombre.
- **Enviar:** abrir Pásalo → **Enviar** → elegir archivos o carpetas → tocar el equipo de la lista.
- Si el otro equipo no aparece: **¿No aparece? Conéctalo con su dirección** y escribir la IP que se ve en su pantalla *Recibir*.

## Qué hace diferente a cada teléfono

| | Android | iPhone |
|---|---|---|
| Elegir qué enviar | Explorador propio: archivos y **carpetas completas**, sin copias (un video de varios GB sale tal cual) | Selector del sistema (archivos, fotos y videos) |
| Dónde se guarda lo recibido | `Descargas/Pásalo` (u otra carpeta), si se da el permiso *Acceso a todos los archivos*. Sin permiso: carpeta interna de la app | Carpeta *Pásalo* visible en la app **Archivos** |
| Permiso especial | *Acceso a todos los archivos* (se pide desde la app) | *Red local* (el sistema lo pregunta la primera vez) |

## Cómo funciona por dentro

```
packages/pasalo_core/   núcleo en Dart puro (sin Flutter): protocolo, búsqueda de equipos, certificado propio
lib/                    la aplicación (pantallas, permisos, explorador de archivos)
test/                   pruebas de pantallas + capturas de referencia (test/goldens)
```

- **Búsqueda:** UDP en el puerto 47625 (difusión + pregunta directa a las 254 direcciones de la red, para que se vean aunque el router bloquee la difusión).
- **Envío:** HTTPS (TLS 1.2+) en el puerto 47625 (o los siguientes hasta 47634), con certificado propio por equipo; se verifica la huella anunciada.
- Si un equipo cambia de huella, **no se envía nada** hasta volver a buscarlo.
- Nombres de archivo y rutas se limpian igual que en Windows: nunca sale de la carpeta de destino y nunca pisa un archivo que ya estaba (agrega ` (1)`).

## Pruebas

```bash
# Núcleo: 32 pruebas, incluidas 10 contra el Pásalo REAL de Go (se compila solo; necesita Go)
cd movil/packages/pasalo_core && dart test

# App: 12 pruebas de pantallas (con capturas en test/goldens)
cd movil && flutter test
# regenerar las capturas después de cambiar el diseño a propósito:
cd movil && flutter test --update-goldens
```

Las pruebas contra Go cubren, en los dos sentidos: archivos y carpetas, nombres con tildes, preguntar/rechazar/aceptar,
búsqueda por UDP, un envío de 200 MB, las cuatro formas de cancelar y la huella equivocada.

## Instalar en Android (APK)

Para armarlo en un computador con Flutter y el SDK de Android: `cd movil && flutter build apk --release` (sale en `build/app/outputs/flutter-apk/app-release.apk`).

El archivo `.apk` sale del flujo **Pásalo móvil** de GitHub Actions (pestaña *Actions → último flujo → Artifacts → Pasalo-android*).

1. Pasar el `.apk` al teléfono.
2. Abrirlo y permitir *Instalar apps de origen desconocido* si el teléfono lo pide.
3. Abrir Pásalo → en Inicio tocar **Permitir** (acceso a archivos).

> Cada compilación de GitHub se firma con una llave distinta. Para instalar una versión nueva encima hay que **desinstalar la anterior** primero (no se pierde nada importante). Se arregla con una llave fija; queda pendiente.

## iPhone

El flujo de GitHub genera `Pasalo-sin-firmar.ipa`. Apple exige firmar la app para instalarla: se puede con una cuenta de desarrollador de Apple, o con herramientas como AltStore/Sideloadly (sin cuenta de pago la app caduca a los 7 días).
**El lado iPhone no se pudo probar en un aparato real** (hace falta un Mac). Lo compartido (protocolo y lógica) sí está probado.

## Límites conocidos

- Si el teléfono se bloquea o la app pasa a segundo plano durante una transferencia larga, el sistema puede cortarla. Dejar Pásalo abierto (la pantalla se mantiene encendida mientras se transfiere).
- Si se corta la conexión, el archivo se vuelve a enviar desde el principio (no reanuda), igual que en Windows.
- En iPhone el sistema no deja anunciar el equipo por difusión sin un permiso especial de Apple: el teléfono *encuentra* a los demás, pero un PC con Windows puede no verlo en la lista; en ese caso se conecta escribiendo la dirección que muestra el teléfono.
