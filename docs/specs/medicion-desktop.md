# Spec: medición de Claude Desktop 19 en modo gateway (Milestone 2)

Fecha: 29-dic-2026. Prepara la medición que pide `docs/DESKTOP-EMULATION.md`. No la ejecuta: la
corre Sebastián desde su propia consola, porque cerrar Desktop corta las sesiones que viven adentro.

## Qué tiene que responder

1. Qué funciona y qué no en Chat, tareas, Code, modelos, conectores y ajustes con la entrada actual
   de cuatro claves.
2. Qué cabeceras `anthropic-beta` manda Desktop 19 y qué campos agrega `per-turn-control-2026-07-01`.
3. Un pedido real del modo Auto, con su campo `safeguards`.
4. Con qué `Origin` y con qué `Host` llega cada pedido. El control `guardLocal` no tiene que rechazar
   ninguno de Desktop ni de la máquina virtual de Cowork.
5. Las líneas `[custom-3p]` del log de Desktop.

## Hechos de esta máquina

- Desktop es el paquete `Claude_pzs8sxrjxfjjc`, aplicación `Claude`. Se abre con
  `shell:AppsFolder\Claude_pzs8sxrjxfjjc!Claude`. Su proceso es `claude.exe` bajo
  `C:\Program Files\WindowsApps\Claude_*`. Claude Code también se llama `claude.exe`: hay que
  distinguirlos por la ruta.
- El selector es `C:\Users\Sebastian\.local\bin\claude-perfil.exe`. `--status` imprime el modo, el
  perfil activo y si Desktop está abierto. `--switch <id>` cambia de perfil solo con Desktop cerrado,
  y para un perfil `kiro` levanta el proxy en su puerto si no responde. Nunca cierra Desktop.
- Perfiles: `trabajo` (1p, el de todos los días) y `kiro-default` (3p, puerto 8080).
- Logs de Desktop en 3p: `%LOCALAPPDATA%\Claude-3p\logs\main.log`. Logs del proxy:
  `%USERPROFILE%\.claude2kiro\logs\<fecha>.log`, con el cuerpo de cada pedido.
- El proxy no registra hoy ninguna cabecera del pedido.

## Cambios

### A. El proxy registra las cabeceras que hacen falta

En la línea de log de cada pedido a `/v1/messages` y a `/v1/messages/count_tokens`, cuatro campos
nuevos, en este orden: `beta=` con el valor de `anthropic-beta`, `origin=`, `host=` y `ua=` con
`User-Agent`. Vacíos se omiten. `beta=` se recorta a 2000 bytes, porque la lista de Claude Code es
larga y el valor buscado puede ser el último; los otros tres, a 300. Todos se citan con `%q`, como
hace `quoteRefused` en `origin.go`.

El proxy declara la capacidad `request-log-headers` para que el script sepa de antemano si la tiene:
en el campo `capabilities` de `doctor --json` la del binario, y en la cabecera
`X-Claude2Kiro-Capabilities` de `/health` la del proxy que está corriendo.

No se registra ninguna cabecera de autenticación (`authorization`, `x-api-key`).

### B. Script `scripts/medir-desktop-gateway.ps1`

PowerShell 7, lo corre una persona en su consola. No recibe credenciales y no toca el registro.

Parámetros: `-PerfilKiro` (por defecto `kiro-default`), `-PerfilVuelta` (por defecto el perfil activo
que informa `--status` al empezar), `-Salida` (por defecto
`%USERPROFILE%\.claude2kiro\mediciones\<aaaa-mm-dd-hhmm>`), `-SoloVerificar`.

Pasos:

1. Verificar antes de tocar nada: PowerShell 7, que existan el selector y el proxy, que `--status`
   diga "Política: ninguna", que el perfil Kiro exista y tenga token, y que el perfil de vuelta
   exista. También que el proxy instalado declare `request-log-headers`, y que lo declare el que ya
   responda en el puerto del perfil, si hay uno, porque el selector usaría ese. Con `-SoloVerificar` termina acá con el resultado. Si algo falla, dice qué y cómo se
   arregla, y termina sin cambios.
2. Pedir que se cierre Desktop con Quit desde la bandeja y esperar a que no quede ningún
   `claude.exe` bajo `WindowsApps\Claude_`. El script nunca cierra ni mata procesos. Mientras espera,
   muestra cuántos quedan. `Ctrl+C` termina sin cambios.
3. `claude-perfil.exe --switch <PerfilKiro>`. Si devuelve error, mostrar su salida y terminar sin
   cambios: el perfil sigue siendo el de antes.
4. Anotar la hora, el tamaño de `main.log` de 3p y el del log del proxy del día. Abrir Desktop.
5. Recorrer la lista de comprobaciones de abajo, una por vez. En cada una muestra qué hacer en
   Desktop y lee una respuesta: `s` (funciona), `n` (no funciona), `p` (parcial) o `x` (no se pudo
   probar), y una nota libre opcional.
6. Pedir que se cierre Desktop con Quit y esperar igual que en el paso 2.
7. Guardar en la carpeta de salida:
   - `resultado.md`: versión de Desktop, versión del proxy, perfil usado, hora de inicio y fin, y la
     tabla de comprobaciones con respuesta y nota.
   - `desktop-main.log`: lo que `main.log` de 3p creció desde el paso 4.
   - `desktop-custom3p.txt`: las líneas de ese tramo que contienen `[custom-3p]` o `[managedConfig]`.
   - `proxy.log`: lo que el log del proxy creció desde el paso 4. Si cambió el día en el medio, los
     dos archivos.
   - `proxy-resumen.txt`: de ese tramo, los valores distintos de `beta=`, `origin=`, `host=` y `ua=`
     con su cantidad, las líneas de pedidos rechazados por `guardLocal`, y cuántos pedidos traen
     `"safeguards"` en el cuerpo.
   - `status-antes.txt` y `status-despues.txt`: la salida de `--status`.
8. `claude-perfil.exe --switch <PerfilVuelta>` y abrir Desktop.

El paso 8 corre siempre que el paso 3 haya cambiado el perfil, también si algo falla o se interrumpe
entre el 4 y el 7 (`try`/`finally`). Si el paso 8 falla, el script lo dice en rojo con el comando
exacto para repetirlo a mano.

El proxy que levantó el selector queda corriendo: es el comportamiento normal del selector y lo usan
las sesiones de Kiro.

Los archivos guardados tienen pedidos completos, con contenido de conversaciones. Quedan en la
carpeta del usuario y no se suben a ningún lado. `resultado.md` lo dice en su primera línea.

### Lista de comprobaciones

| Id | Qué hacer en Desktop |
|---|---|
| arranque | La ventana abre sin pedir inicio de sesión y sin pantalla de error |
| modelos | Abrir el selector de modelos del chat y ver que lista modelos de Kiro |
| chat | Mandar "Decime la hora en una línea" en un chat nuevo y recibir respuesta |
| chat-adjunto | Adjuntar una imagen chica a un chat y preguntar qué muestra |
| chat-largo | Pedir un texto de 800 palabras y ver que llega completo, sin corte |
| artifacts | Pedir "un artifact HTML con un botón" y ver que se dibuja |
| proyectos | Ver si existe la sección de proyectos y crear uno |
| busqueda-web | Preguntar por una noticia de hoy y ver si busca en la web |
| conectores | Abrir Ajustes y ver la lista de conectores y de servidores MCP |
| code-sesion | Abrir la pestaña Code, crear una sesión en una carpeta de prueba y pedir "listá los archivos" |
| code-auto | En esa sesión, activar el modo Auto y pedir "creá un archivo prueba.txt con la palabra hola" |
| code-manual-shell | En modo Manual, pedir que corra `git status` |
| code-compactar | Correr `/compact` en esa sesión |
| code-plugins | Ver si aparecen los plugins y skills instalados |
| tareas | Abrir Cowork o tareas y lanzar una tarea corta |
| navegador | Pedir en Code que abra una página en el navegador integrado |
| ajustes | Recorrer Ajustes y anotar qué secciones faltan respecto del perfil normal |
| uso | Ver si muestra consumo o créditos |

## Tests

- A: test de la línea de log con las cuatro cabeceras, con valores largos recortados, con caracteres de
  control citados, sin cabeceras, y que una cabecera de autenticación no aparece.
- B: el script separa la lógica en funciones y trae un modo de prueba, `-Simulado`, que usa
  funciones falsas para el selector, para abrir Desktop, para saber si está abierto y para leer
  respuestas, y carpetas temporales para los logs. `scripts/medir-desktop-gateway.Tests.ps1` (Pester
  si está instalado; si no, un script que termina con código distinto de cero al fallar) cubre: la
  verificación que falla, el `--switch` que falla sin cambios, el recorrido completo con sus siete
  archivos, la vuelta al perfil cuando una comprobación lanza error, y el resumen del proxy contra un
  log de ejemplo.
- `go test ./... -count=1`, `go vet ./...` y `gofmt -l .` limpios.

## Documentación

- `docs/USAGE.md`: los cuatro campos nuevos de la línea de log y cómo correr la medición.
- `docs/DESKTOP-EMULATION.md`: el Milestone 2 apunta a esta spec y al script. Lo actualiza la sesión
  que coordina.
