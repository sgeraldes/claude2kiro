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
| Cabecera `anthropic-beta: context-1m-2025-08-07` | Aceptarla | El proxy no lee cabeceras del pedido, así que no la rechaza. El límite sale del catálogo de Kiro | Cumple. Lo fija `gateway_beta_test.go` |
| Thinking preservado | Mandar `system`, `tools` y `messages` sin cambios al proveedor, o recuperarse del rechazo | Kiro no habla la API de Anthropic: el proxy traduce y guarda el razonamiento en `reasoning_history.go`. Ante `THINKING_SIGNATURE_INVALID` reenvía una vez sin razonamiento | Cumple por camino propio. Sin cambios |
| Modo Auto | Pasar la cabecera `dangerous-tool-use-2026-09-03`, el campo `safeguards` del pedido y `safeguard_results` de la respuesta | Ignora la cabecera y el campo. La respuesta sale sin `safeguard_results` | Claude Code lo detecta y clasifica localmente por el resto de la sesión. `gateway_beta_test.go` fija que el pedido no se rechaza |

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
  lo registra el despachador de `/v1/messages` y corregirlo si asume 200. Si la primera escritura o su
  flush falla, el cliente no recibió ningún estado y el pedido se registra como 499.
- Sin streaming, los mismos rechazos de Kiro salen con el mismo error. `classifyKiroError`
  (`kiro_errors.go`) recibe el estado y el cuerpo de Kiro y devuelve el estado, el tipo y el mensaje
  para el cliente, y lo usan los dos caminos. Contexto excedido, modelo inexistente, cuerpo inválido,
  403 con el motivo de Kiro, firma de razonamiento rechazada y créditos agotados salen con 400 e
  `invalid_request_error`.
- Los errores transitorios y el token rechazado siguen como estaban en cada camino: evento SSE en
  streaming, estado de Kiro con `api_error` sin streaming. La interrupción sin recuperación ya salía
  con 400 en los dos.
- Un 403 cuyo cuerpo es un objeto JSON es definitivo, salvo que describa un token rechazado. Si nombra
  `AccessDeniedException` en `__type` o en `reason`, el mensaje dice que el modelo no suele estar
  disponible en la cuenta o el plan. Si no, dice que Kiro rechazó el pedido (`Kiro refused the
  request`). Un 403 vacío, con HTML o con otro contenido sigue siendo reintentable.
- `isInvalidBearerToken` reconoce un token rechazado por un `__type` que contiene `ExpiredToken` o por
  estos textos: `bearer token`, `security token`, `invalid token`, `token is invalid`,
  `token expired`, `token has expired` e `invalid_token`. La palabra token sola no alcanza.
- Un 400 con `THINKING_SIGNATURE_INVALID` se clasifica como firma rechazada aunque además sea un
  `InvalidRequestException`. Cualquier 402 cuenta como créditos agotados, con o sin cuerpo.
- El mensaje al cliente cita hasta 500 bytes de la respuesta de Kiro, cortados entre caracteres y con
  un aviso del corte. Una respuesta que no es un objeto JSON no se cita, porque puede ser la página de un
  firewall con nombres internos. El log guarda la respuesta entera en los dos casos.
- El pedido que recupera una respuesta interrumpida usa el mismo clasificador. `recoverySender`
  (`recovery_sender.go`) devuelve el estado y el cuerpo de Kiro, y un rechazo definitivo da el mismo
  tipo y mensaje que en un primer pedido: 400 sin streaming y evento SSE si el stream ya empezó. Si la
  identidad se queda sin créditos y hay otra disponible, el proxy pasa a esa identidad y el error sigue
  siendo reintentable. Las demás fallas quedan como estaban: `overloaded_error` en streaming y 502
  `api_error` sin streaming.
- `recoverySender` trabaja sobre las variables del handler, así que lo que gastó el primer pedido no se
  gasta de nuevo. El reenvío sin razonamiento ocurre una vez por pedido del cliente, contando el
  primero y todas sus recuperaciones, y después de un rechazo no vuelve a salir razonamiento. Si Kiro
  rechaza el token, el pedido se reenvía con el de la identidad vigente o con uno renovado, y cada
  credencial se renueva una vez por pedido del cliente. Si no queda con qué reenviar, el error sigue
  siendo reintentable y el reenvío del cliente recibe la respuesta de un primer pedido.
- Un pedido con un `Origin` que no es local se rechaza con 403 y `permission_error` antes de que corra
  cualquier ruta (`guardLocal`, en `origin.go`). Una página cualquiera abierta en el navegador puede
  llegar al puerto local y gastar créditos, y un POST simple sale sin preflight. Se aceptan los pedidos
  sin `Origin` (Claude Code, curl, SDK), `app://localhost` (Claude Desktop) y `http` o `https` en
  `localhost`, `127.0.0.1` o `[::1]`, sin puerto o con uno de 1 a 65535. El host se compara entero y
  `null` se rechaza. Si llegan varios `Origin`, todos tienen que ser aceptados.
- El mismo control rechaza un pedido cuyo `Host` no es `localhost`, `127.0.0.1` o `[::1]`, sin
  puerto o con uno de 1 a 65535. Un `Host` vacío también se rechaza. Un sitio puede apuntar su propio dominio a `127.0.0.1`:
  para el navegador esos pedidos son del mismo origen, así que un GET sale sin `Origin` y la página
  podría leer `/credits` o `/agents`. El proxy escucha solo en `127.0.0.1`, así que lo único que queda
  afuera es un nombre propio apuntado a esa dirección. Lo prueba `proxy_host_test.go`.
- El 403 y su línea de log citan el `Origin` o el `Host` rechazado entre comillas, con los caracteres
  de control escapados y cortado a 200 bytes.
- El servidor local que espera al navegador en el login Enterprise (`loginCallbackHandler`) lleva el
  mismo control, para que otro sitio no pueda terminar un login en curso. El navegador vuelve con un
  GET a `127.0.0.1` sin `Origin`, que pasa.
- Un origen aceptado recibe `Access-Control-Allow-Origin` con ese mismo origen y `Vary: Origin` en
  todas las respuestas de `/v1/messages`, también en 405, 413, falta de token y pedidos inválidos, y en
  las demás rutas que antes mandaban `*`. Sin `Origin` no se manda ninguna cabecera CORS. `OPTIONS`
  responde el preflight con 204.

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
  Cada rechazo de Kiro que no se reintenta pasa por los dos caminos, en el primer pedido y en el de
  recuperación, y se comparan estado, tipo y mensaje (`kiro_errors_test.go`). Con una
  conexión rota, el estado registrado es 499 (`stream_broken_connection_test.go`). El reenvío sin razonamiento, los créditos y el token en el
  pedido de recuperación están en `recovery_request_test.go`; la cabecera CORS, en
  `messages_cors_test.go`.
- C: el test descrito en la sección C.
- `go test ./... -count=1`, `go vet ./...` y `gofmt -l .` limpios.

## Documentación

- `docs/PROTOCOL_TRANSLATION.md` y `docs/USAGE.md`: el texto exacto del contexto excedido, el estado
  400 en streaming antes del primer byte, y qué pasa con el modo Auto.
- `docs/specs/gateway-conformidad.md`, sección D: una línea que remite a esta spec.
- `docs/DESKTOP-EMULATION.md`: tabla 1.5, "Qué falta comprobar" y el Milestone 6. Lo actualiza la
  sesión que coordina, no el agente.
