# Spec: errores del gateway, cabecera de 1M y modo Auto

Fecha: 28-dic-2026. Continúa `gateway-conformidad.md` y cierra las filas de la tabla 1.5 de
`docs/DESKTOP-EMULATION.md` que quedaron "a revisar".

## Qué se midió

Fuentes: el código de `main` (`86b9fa0`), la documentación de Anthropic para gateways de Claude
Desktop (requisitos, ventana de contexto y modo Auto, leídas el 28-dic-2026) y las cadenas del
binario de Claude Code 2.1.358 que Desktop 19 trae en
`%APPDATA%\Claude\claude-code\2.1.358\30b9c0b19dc4\claude.exe`.

| Tema | Qué pide el cliente | Qué hace el proxy hoy | Resultado |
|---|---|---|---|
| Contexto excedido, texto | Claude Code compara el mensaje con `^prompt is too long: \d+ tokens > \d+ maximum$` y con `prompt is too long\W{0,3}\d+ tokens? > \d+`, y lee los dos números para saber cuánto recortar | Manda `prompt is too long: this conversation exceeds Kiro's input-size limit. Run /clear…` | No cumple. Defecto de la sección D de `gateway-conformidad.md`: el mensaje empieza bien y no trae los números |
| Contexto excedido, estado HTTP | La documentación pide el estado y el cuerpo del proveedor. Anthropic responde 400 antes de abrir el stream | En streaming responde 200 y manda el error como evento SSE | No cumple en streaming. Sin streaming ya responde 400 |
| Otros errores que no se reintentan | Igual: estado de error, no un 200 con el error adentro | Igual que arriba | No cumple en streaming |
| Cabecera `anthropic-beta: context-1m-2025-08-07` | Aceptarla | El proxy no lee cabeceras del pedido, así que no la rechaza. El límite sale del catálogo de Kiro | Cumple. Falta un test que lo fije |
| Thinking preservado | Mandar `system`, `tools` y `messages` sin cambios al proveedor, o recuperarse del rechazo | Kiro no habla la API de Anthropic: el proxy traduce y guarda el razonamiento en `reasoning_history.go`. Ante `THINKING_SIGNATURE_INVALID` reenvía una vez sin razonamiento | Cumple por camino propio. Sin cambios |
| Modo Auto | Pasar la cabecera `dangerous-tool-use-2026-09-03`, el campo `safeguards` del pedido y `safeguard_results` de la respuesta | Ignora la cabecera y el campo. La respuesta sale sin `safeguard_results` | Claude Code lo detecta y clasifica localmente por el resto de la sesión. Falta un test que fije que el pedido no se rechaza |

Sobre el modo Auto: la revisión la corre el proveedor y Kiro no la corre. Según la documentación, la
comprobación local de Claude Code deja de estar disponible el 16-feb-2027; desde ese día las acciones
que necesitan revisión esperan aprobación o se rechazan. Dar un veredicto desde el proxy exige
conocer el formato de `safeguards` y de `safeguard_results`, que no está documentado y cambia entre
versiones. Esta spec no lo implementa: fabricar veredictos sin una revisión real sería quitar un
control de seguridad. Queda para el Milestone 6, con un pedido real capturado en el Milestone 2 y una
decisión de Sebastián.

## Cambios

### A. Texto del contexto excedido

`contextTooLongMessage` pasa de constante a función:

```go
func contextTooLongMessage(requestBytes, inputLimit int) string
```

Devuelve exactamente `prompt is too long: N tokens > M maximum`, sin nada antes ni después.

- `M` es `inputLimit` cuando es mayor que cero. Si no se conoce el límite, `M` es la estimación
  menos uno, con piso en 1.
- `N` es `estimatedInputTokens(requestBytes)`, con piso en `M + 1`. Kiro rechazó el pedido, así que
  `N` siempre es mayor que `M`.

Los cuatro lugares que hoy usan la constante pasan los bytes del pedido que Kiro rechazó y el límite
del modelo de ese pedido: el primer pedido y el pedido de recuperación, con y sin streaming.

La explicación para una persona (usar `/compact` o `/clear`, quitar servidores MCP) sale del mensaje
al cliente y va a la línea de log del error, que hoy ya registra el rechazo.

### B. Estado HTTP real cuando todavía no se escribió nada

Hoy `handleStreamRequestCtx` prepara las cabeceras SSE y cualquier escritura confirma un 200. Un
error terminal que llega antes del primer byte puede salir con su estado real.

- `keepaliveWriter` registra si ya escribió algo al cliente: un evento, un ping o un `WriteHeader`.
- Un método nuevo del writer, bajo su mutex, hace las tres cosas juntas si todavía no se escribió
  nada: cambia `Content-Type` a `application/json`, quita las cabeceras propias de SSE, escribe el
  estado y el cuerpo, y deja el writer en un estado en el que el ping ya no escribe. Devuelve si lo
  hizo. El mutex evita la carrera con el ping.
- `sendNonRetryableErrorEvent` usa ese método con estado 400 y el mismo sobre
  `{"type":"error","error":{"type":"invalid_request_error","message":…}}`. Si el stream ya empezó,
  manda el evento SSE como hoy.
- El estado que el servidor registra para el pedido tiene que ser el que salió. Hay que revisar cómo
  lo registra el despachador de `/v1/messages` y corregirlo si asume 200.

Fuera de alcance, con su motivo: `sendErrorEvent` (`overloaded_error`) sigue como evento SSE. Pasarlo
a 529 cambia la política de reintentos del SDK y del propio Claude Code, y eso se mide aparte con
Kiro saturado.

### C. Tests que fijan lo que ya cumple

Un pedido por el mux de `/v1/messages` con
`anthropic-beta: context-1m-2025-08-07,dangerous-tool-use-2026-09-03,per-turn-control-2026-07-01` y
un cuerpo con un objeto `safeguards` de claves desconocidas se atiende igual que uno sin ellos: 200,
la respuesta de siempre y sin `safeguard_results`. Con y sin streaming.

## Tests

Contra el backend simulado que ya usan los tests, sin llamar a Kiro.

- A: el mensaje cumple `^prompt is too long: \d+ tokens > \d+ maximum$` en los cuatro caminos, con
  `N > M`, con `M` igual al límite del catálogo cuando se conoce y con el caso de límite desconocido.
  `context_too_long_test.go` hoy exige que el mensaje contenga `/compact`: cambia a la expresión de
  arriba.
- B: el rechazo de contexto en el primer pedido en streaming sale con estado 400,
  `Content-Type: application/json` y el sobre de error, sin ningún evento SSE. El mismo rechazo en el
  pedido de recuperación, con el stream ya empezado, sigue saliendo como evento SSE. Un test con el
  ping corriendo comprueba que no hay escritura después del error. Los demás errores que no se
  reintentan (modelo inexistente, cuerpo inválido, 403 de acceso) salen con 400 cuando son lo primero.
- C: el test descrito en la sección C.
- `go test ./... -count=1`, `go vet ./...` y `gofmt -l .` limpios.

## Documentación

- `docs/PROTOCOL_TRANSLATION.md` y `docs/USAGE.md`: el texto exacto del contexto excedido, el estado
  400 en streaming antes del primer byte, y qué pasa con el modo Auto.
- `docs/specs/gateway-conformidad.md`, sección D: una línea que remite a esta spec.
- `docs/DESKTOP-EMULATION.md`: tabla 1.5, "Qué falta comprobar" y el Milestone 6. Lo actualiza la
  sesión que coordina, no el agente.
