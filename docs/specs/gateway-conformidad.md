# Conformidad de gateway para Claude Desktop (Milestone 4)

Origen: `docs/DESKTOP-EMULATION.md`, sección 1.5. Claude Desktop en modo gateway y Claude Code esperan
que el gateway cumpla un conjunto de requisitos. Esta spec cubre los que el proxy no cumple hoy.

## Medición previa (24-dic-2026)

Sale del código en `main` (`31af919`) y de los pedidos reales de Claude Code 2.1.352 guardados en
`~/.claude2kiro/logs/2026-12-24.log`.

1. `usage` informa `input_tokens = len(cwReqBody) / 4` y `output_tokens` por caracteres. No trae
   `cache_creation_input_tokens` ni `cache_read_input_tokens`. Kiro manda en cada respuesta un frame
   `{"contextUsagePercentage": N}` y el parser lo descarta (`parser/stream.go`, `parser/sse_parser.go`).
2. Claude Code ya manda el formato de tool search: 1780 herramientas con `"defer_loading":true` en el
   log del día, y resultados de `ToolSearch` cuyo contenido son bloques
   `{"type":"tool_reference","tool_name":"X"}`. El proxy:
   - ignora `defer_loading` y manda todas las herramientas a Kiro, con su esquema completo;
   - corta en `MaxToolsPerRequest` (85) contando las diferidas, así que una herramienta real puede
     quedar afuera;
   - convierte el resultado de `ToolSearch` en un texto vacío, porque `getMessageToolResults` solo lee
     bloques con `text`.
3. `POST /v1/messages/count_tokens` cae en el manejador `/` y responde 404 en texto plano.
4. El error de contexto excedido se informa como "Context too long: ...". Claude Code reconoce el
   contexto excedido por el texto `prompt is too long`.

## Cambios

### A. `usage` completo y medido

- El parser guarda el último `contextUsagePercentage` de la respuesta. `StreamTranslator` lo expone
  (valor y si llegó), y el resumen de `ParseEventsWithSummary` también.
- Tokens de entrada medidos: `porcentaje / 100 × MaxInputTokens` del modelo Kiro del pedido, tomado
  del catálogo (`modelCatalog`). Si el catálogo no tiene el límite del modelo o el frame no llegó,
  queda la estimación actual. Con recuperaciones vale el porcentaje del último intento.
- Streaming:
  - `message_start.message.usage`: `input_tokens` (estimación), `output_tokens: 0`,
    `cache_creation_input_tokens: 0`, `cache_read_input_tokens: 0`.
  - `message_delta.usage` en los tres lugares donde se emite: `output_tokens`, `input_tokens` (medido
    si hay, si no la estimación) y los dos campos de caché en 0.
- Sin streaming: el mismo objeto `usage` con los cuatro campos.
- Los campos de caché van en 0 porque Kiro no informa aciertos de caché. No inventar valores.
- La línea de log `Parser:` agrega `contextPct=` cuando llegó.

### B. `POST /v1/messages/count_tokens`

- Responde `{"input_tokens": N}` con `Content-Type: application/json`.
- N usa la misma estimación que `usage.input_tokens`: el pedido traducido a Kiro, en bytes / 4. Si
  `buildCodeWhispererRequest` tiene efectos laterales (memoria de razonamiento, registro de
  conversación, logs), no se lo llama desde acá: en ese caso N es `len(body) / 4`. Verificarlo leyendo
  el código y dejar el motivo en un comentario.
- No llama a Kiro, no gasta créditos, no toca el token.
- Errores con el sobre de Anthropic (`{"type":"error","error":{"type":...,"message":...}}`): 405 si no
  es POST, 400 si el cuerpo no parsea o falta `model` o `messages`.

### C. Tool search

- `AnthropicTool` lee `defer_loading`.
- Antes de convertir las herramientas a Kiro y antes del corte por `MaxToolsPerRequest`, se filtran:
  - quedan las que no son diferidas;
  - queda una diferida si su nombre aparece en un bloque `tool_reference` (`tool_name`) dentro del
    contenido de un `tool_result` en cualquier mensaje del pedido;
  - queda una diferida si el historial tiene un `tool_use` con su nombre. Una herramienta que ya se
    llamó tiene que seguir definida.
- El contenido de un `tool_result` con bloques `tool_reference` se traduce a texto, un renglón por
  bloque: `Tool loaded: <tool_name>`. Vale para el mensaje actual y para el historial. Revisar todos
  los lugares donde se convierte el contenido de un `tool_result`.
- Interruptor en la configuración, con el mismo patrón que `advanced.interrupted_tool_recovery`:
  `advanced.tool_search`, encendido por omisión. Apagado, el proxy manda todas las herramientas como
  hoy. Tiene que aparecer donde aparecen las demás opciones avanzadas (config, TUI de ajustes si las
  lista, documentación).
- La línea de log `Request convId=...` agrega `deferredTools=<cuántas quedaron afuera>`.

### D. Contexto excedido

- En los dos caminos (streaming y sin streaming), el mensaje del error de contexto excedido empieza
  con `prompt is too long`, seguido del texto que ya explica qué hacer. El tipo sigue siendo
  `invalid_request_error`. Actualizar los tests que comparan el texto.
- El texto exacto, con los dos números, y el estado 400 en streaming los define `gateway-errores.md`.

## Fuera de esta spec

- Cabecera `anthropic-beta` y el valor `per-turn-control-2026-07-01`: el proxy no lee la cabecera y no
  rechaza pedidos por ella. Qué campos agrega ese valor al cuerpo se ve en el Milestone 2, con un
  pedido real de Desktop 19.
- Revisión del modo Auto: Milestone 6.
- Herramienta de servidor `web_search`: Milestone 5.
- Contexto de 1M: los límites los fija el catálogo de Kiro y `/v1/models` ya los informa.

## Tests

Un test por cada punto de A, B, C y D, con los patrones que ya usa el repo (`main_e2e_test.go`,
`stream_incremental_test.go`, `parser/*_test.go`): backend simulado con frames, sin red real.

- A: streaming y sin streaming informan los cuatro campos; con frame de porcentaje y límite conocido,
  `input_tokens` es el medido; sin frame o sin límite, la estimación.
- B: respuesta correcta, 405, 400, y que el backend simulado no recibe ningún pedido.
- C: una diferida sin referencia no llega a Kiro; con `tool_reference` llega; con `tool_use` en el
  historial llega; el corte de 85 se aplica después del filtro; el resultado de `ToolSearch` llega
  como texto; con `advanced.tool_search` apagado, todas llegan.
- D: el mensaje empieza con `prompt is too long` en los dos caminos.

## Documentación

- `docs/PROTOCOL_TRANSLATION.md` y `docs/USAGE.md`: `usage`, `count_tokens`, tool search y la opción
  nueva.
- `docs/DESKTOP-EMULATION.md`, tabla de la sección 1.5: actualizar la columna "Estado en el proxy" de
  las filas que cambian.
- `README.md` si lista endpoints u opciones avanzadas.
