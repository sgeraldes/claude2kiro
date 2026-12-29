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
hace `quoteRefused` en `origin.go`, y sin barra vertical, que en esa línea separa el cuerpo.

El modelo y la sesión también los elige el cliente y están en la misma línea, así que se citan igual,
recortados a 300 bytes. El visor de la TUI lee las líneas nuevas y las de logs anteriores.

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
   exista. También que declare `request-log-headers` el proxy que levantaría el selector, y el que ya
   responda en el puerto del perfil, si hay uno, porque el selector usaría ese. El binario se busca
   con las reglas del selector: `CLAUDE2KIRO_EXE` si es un archivo, `%USERPROFILE%\.local\bin` y las
   carpetas absolutas del `PATH`, con o sin comillas. El mensaje dice cuál se revisó.
   Si el proxy es viejo o falta, da un comando que compila `main` en un clon nuevo dentro de la
   carpeta temporal y cambia el binario en una sola operación, con el anterior guardado al lado. No
   toca el repositorio de quien lo corre. Si el proxy no contesta, pide volver a correr el script. Con
   `-SoloVerificar` termina acá con el resultado. Si algo falla, dice qué y cómo se arregla, y
   termina sin cambios.
2. Pedir que se cierre Desktop con Quit desde la bandeja y esperar a que no quede ningún
   `claude.exe` bajo `WindowsApps\Claude_`. El script nunca cierra ni mata procesos. Mientras espera,
   muestra cuántos quedan. `Ctrl+C` termina sin cambios. Si hay procesos `claude` cuya ruta no se
   puede leer, dice cuántos: el selector los cuenta como abiertos (`desktopAbiertoReal`, en su
   `src/sistema.c`) y con Desktop abierto no cambia de perfil.
3. Mostrar el comando exacto para volver a mano, por si la consola se cierra, y correr
   `claude-perfil.exe --switch <PerfilKiro>`. Si devuelve error, mostrar su salida y leer `--status`:
   si el perfil sigue siendo el de antes, terminar sin cambios; si no, seguir en el paso 8.
4. Anotar la hora, el tamaño de `main.log` de 3p y el del log del proxy del día. Abrir Desktop.
5. Recorrer la lista de comprobaciones de abajo, una por vez. En cada una muestra qué hacer en
   Desktop y lee una respuesta: `s` (funciona), `n` (no funciona), `p` (parcial) o `x` (no se pudo
   probar), y una nota libre opcional.
6. Pedir que se cierre Desktop con Quit y esperar igual que en el paso 2.
7. Guardar en la carpeta de salida:
   - `resultado.md`: versión de Desktop, versión del proxy, perfil usado, hora de inicio y fin, y la
     tabla de comprobaciones con respuesta y nota. Si se perdió el principio de un log porque el
     programa reemplazó el archivo, lo dice.
   - `desktop-main.log`: lo que `main.log` de 3p creció desde el paso 4.
   - `desktop-custom3p.txt`: las líneas de ese tramo que contienen `[custom-3p]` o `[managedConfig]`.
   - `proxy.log`: lo que el log del proxy creció desde el paso 4. Si cambió el día en el medio, los
     dos archivos.
   - `proxy-resumen.txt`: de ese tramo, los valores distintos de `beta=`, `origin=`, `host=` y `ua=`
     con su cantidad, las líneas de pedidos rechazados por `guardLocal`, y cuántos pedidos traen el
     campo `safeguards` en el primer nivel del cuerpo, separados por `ua=`.
   - `status-antes.txt` y `status-despues.txt`: la salida de `--status`.
8. `claude-perfil.exe --switch <PerfilVuelta>` y abrir Desktop.

El paso 8 corre siempre que el paso 3 haya cambiado el perfil, también si algo falla o se interrumpe
entre el 4 y el 7 (`try`/`finally`). Si el paso 8 falla, el script lo dice en rojo con el comando
exacto para repetirlo a mano. Mientras el selector vuelve al perfil, `Ctrl+C` no hace nada, y el
script lo avisa.

Cada llamada a un programa tiene un plazo, que se ve correr en pantalla: 180 s para `--switch` y 30 s
para `--status` y para `doctor`. Al vencer, el script deja de esperar y no detiene nada. Si venció un
`--switch`, dice que el perfil puede ser cualquiera de los dos, muestra el comando que lee el estado y
el que vuelve, y no lanza otro cambio encima del que puede seguir corriendo. Si el selector no arranca
en el paso 3, el script lo dice y termina sin cambios.

El proxy que levantó el selector queda corriendo: es el comportamiento normal del selector y lo usan
las sesiones de Kiro.

Los archivos guardados tienen conversaciones completas, también las de otras sesiones que usaron Kiro
en ese rato. No se filtran por `ua=` porque la pestaña Code de Desktop también corre Claude Code y ese
valor no alcanza para separarlas. Quedan en la carpeta del usuario y no se suben a ningún lado. Lo
dicen la primera línea de `resultado.md` y el mensaje final. En los dos archivos que salen del log de
Desktop se ocultan, antes de escribirlos, los valores de los campos de claves, los de las listas de
cabeceras, el usuario y la clave de una URL y lo que tenga forma de token.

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
  respuestas, y carpetas temporales para los logs. `scripts/medir-desktop-gateway.Tests.ps1`, un
  script con sus propias comprobaciones que termina con código 1 si alguna falla, cubre: la
  verificación que falla, el `--switch` que falla sin cambios, el recorrido completo con sus siete
  archivos, la vuelta al perfil cuando una comprobación lanza error, y el resumen del proxy contra un
  log de ejemplo. También un `--switch` que falla con el perfil ya cambiado, uno que no contesta, uno
  interrumpido con `Ctrl+C`, la búsqueda del binario, los comandos que muestra con comillas y otros
  signos en la ruta, y las credenciales ocultas. CI las corre en Windows.
- `go test ./... -count=1`, `go vet ./...` y `gofmt -l .` limpios.

## Documentación

- `docs/USAGE.md`: los cuatro campos nuevos de la línea de log y cómo correr la medición.
- `docs/DESKTOP-EMULATION.md`: el Milestone 2 apunta a esta spec y al script. Lo actualiza la sesión
  que coordina.
