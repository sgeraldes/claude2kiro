# Claude Desktop con Kiro: qué cambia el modo gateway y cómo recuperar las funciones

Fecha: 24-dic-2026. Claude Desktop 19.56994.1 (MSIX `Claude_pzs8sxrjxfjjc`), Windows 11 Pro 10.0.26300.
Milestone 1: análisis. No cambia código de Claude2Kiro ni datos de Desktop.

1p es Desktop con sesión de claude.ai. 3p es Desktop con un proveedor de inferencia propio, que acá es
el proxy de Claude2Kiro declarado como `gateway`.

Cada afirmación lleva una marca:

- [código]: leído en `app.asar` de 19.56994.1. `@` es la posición en bytes dentro de ese archivo. Los
  nombres de función (`qAs`, `xgs`) son del código minificado y cambian en cada versión.
- [máquina]: leído en archivos, logs o configuración de esta computadora.
- [doc]: documentación pública de Anthropic, `https://claude.com/docs/third-party/claude-desktop`. El
  bundle la cita como base de su ayuda (`U=`, @54915750).
- [inferido]: se deduce de lo anterior y no se probó.

El modo de arranque (registro, `configLibrary`, `deploymentMode`) está estudiado en
`G:\Code\claude-perfil\docs\DESKTOP-19-MODO.md` y no se repite acá.

## Resultado

1. El modo 3p de Desktop 19 es la misma aplicación con otro origen de datos. Desktop carga una copia
   empaquetada de la interfaz y contesta él mismo las llamadas que en 1p van a claude.ai. [código] [doc]
2. Lo que se pierde frente a 1p tiene tres causas distintas:
   - Funciones que viven en la nube de Anthropic. No se recuperan con ningún cambio local.
   - Funciones que 3p trae apagadas o vacías hasta que la configuración las enciende. `claude2kiro
     desktop` escribe cuatro claves de un esquema de 293.
   - Funciones que dependen de lo que el gateway sabe contestar. El proxy sirve `/v1/messages`,
     `/v1/messages/count_tokens`, `/v1/models` y `/health`.
3. Hacer que Desktop 1p hable con un servidor local en lugar de claude.ai está cerrado por diseño. La
   dirección de claude.ai solo se cambia con un token firmado por Anthropic. Las salidas que quedan son
   modificar el paquete firmado o interceptar el TLS de claude.ai. [código]
4. Recomendación: seguir en 3p, ampliar la entrada de configuración y completar el proxy como gateway.
   La sección 4 tiene los milestones.
5. Ningún arranque de Desktop 19 en 3p quedó registrado en esta máquina. El último log de 3p es del
   7-jul-2026 con la versión 1.15962.1. La experiencia de "queda como API" viene de esas versiones.
   [máquina] El primer milestone de implementación es medir un arranque real con la versión actual.

## 1. Qué cambia el modo 3p frente a 1p

### 1.1 La estructura

| Parte | 1p | 3p | Evidencia |
|---|---|---|---|
| Interfaz | Se carga de `https://claude.ai` | `ion-dist.asar`, servida en `app://localhost` | [código] `Mc()` @38176247, `protocol.handle("app")` @43590118. [doc] |
| Backend de la interfaz | claude.ai | Manejador de protocolo dentro de Desktop | [código] `qAs` @43581526 |
| Identidad | Cuenta de Anthropic | Identificador local, `claude-3p@localhost` | [código] `bgs` @43290904. [doc] |
| Conversaciones | Servidores de Anthropic | Disco local | [doc] |
| Banderas de funciones | GrowthBook, las decide el servidor | Tabla fija en el bundle más la configuración | [código] `Gms` @43249783 |
| Chat | Inferencia en claude.ai | Corre sobre Claude Code contra el gateway | [doc] gateway-requirements |
| Carpeta de datos | `%APPDATA%\Claude` | `%LOCALAPPDATA%\Claude-3p` | [máquina] |

El manejador de 3p arma `/api/bootstrap` con datos locales:

```js
{match:e=>e==="/api/bootstrap"||e.startsWith("/api/bootstrap/")&&e.endsWith("/app_start"), ...
return{account:wgs(e)?bgs(...):null,current_user_access:...,growthbook:{features:l.growthbookFeatures},
model_selector_config:...,system_prompts:{cowork_system_prompt:{value:{prompt:t},...}}}
```

La organización simulada declara `capabilities:["chat","claude_pro"]` y el usuario figura como
`role:"admin"`. [código] `fgs` @43289199, `ggs` @43290570

Toda ruta de API que el manejador no conoce recibe 503:

```js
{match:dYt,response:e=>(L.debug("[custom-3p] 503 for un-stubbed API path",{pathname:...}),
new Response(DAs,{status:503,headers:KY}))}
```

`dYt` reconoce como API los prefijos `/api/`, `/edge-api/`, `/v1/`, `/v2/`, `/mcp-registry/`,
`/sandbox/` y los servicios `/claudeai-rpc/anthropic.*`. [código] `lYt` @39083759

Solo tres grupos de llamadas salen hacia Anthropic desde la interfaz de 3p, y cada uno tiene su
interruptor: actualizaciones (`/api/desktop/.../update`), telemetría esencial (`/api/v2/rum`) y
telemetría no esencial (`/api/event_logging/`). [código] `vm` @39061269

### 1.2 Funciones que 3p declara a la interfaz

La interfaz pregunta qué funciones tiene el usuario en `current_user_access`. En 1p responde claude.ai.
En 3p responde `xgs` (@43291240) con esta tabla. Una función ausente se trata como no ofrecida.

| Función | Valor en 3p | Depende de |
|---|---|---|
| `chat`, `cowork` | `available` | `desktopHome`, `chatTabEnabled`, `coworkTabEnabled` |
| `claude_code`, `claude_code_desktop` | `available` | `isClaudeCodeForDesktopEnabled` |
| `skills`, `tool_approval_default_always_allow` | `available` | fijo |
| `skill_creation` | según configuración | `skillCreationEnabled` |
| `live_artifacts` | según configuración | `liveArtifactsEnabled` |
| `claude_browser_extension` | según configuración | `claudeInChromeEnabled` |
| `claude_code_workflows` | apagable | `disabledBuiltinTools` con `Workflow` |
| `claude_code_fast_mode` | `blocked_by_platform` | fijo en el código |
| `claude_code_remote_control` | `blocked_by_platform` | fijo en el código |
| `web_search`, `claude_code_web`, `claude_code_routines`, `claude_code_review`, `cowork_remote_control`, `conversation_search`, `project_knowledge_search`, `work_across_apps`, `claude_in_slack`, `public_projects`, `mcp_artifacts`, `claude_code_security`, `geolocation`, `thumbs` | ausente | fijo en el código |

```js
claude_code_fast_mode:"blocked_by_platform",claude_code_web:void 0,claude_code_review:void 0,
cowork:t(Bp(e)),work_across_apps:void 0,claude_code_remote_control:"blocked_by_platform",
claude_code_routines:void 0,
```

Que `web_search` figure ausente no quita la búsqueda web. En 3p la búsqueda es una herramienta del
proveedor o un servidor MCP incluido, y se resuelve en la sección 1.5. [doc] web-tools

### 1.3 Diferencias que no dependen de nosotros

Anthropic las publica como diferencias permanentes entre Claude Enterprise y Desktop en 3p. [doc]
feature-matrix. El código coincide donde se pudo comprobar.

| Función de 1p | En 3p | Causa |
|---|---|---|
| Acceso desde el móvil y desde claude.ai | No | Las conversaciones están en el disco de la máquina |
| Sesiones en la nube de Anthropic (Code en la web, rutinas en la nube) | No | `claude_code_web` y `claude_code_routines` ausentes [código] |
| Control remoto de sesiones de Code y de Cowork | No | `blocked_by_platform` [código] |
| Modo rápido de Claude Code | No | `blocked_by_platform` [código] |
| Compartir entre usuarios | No | [doc] |
| Modo de voz | No | [doc]. La clave `voiceModeEnabled` existe con alcance 3p y valor por omisión apagado [código], así que podría cambiar |
| Claude Security y Claude Tag | No | [doc] |
| Resumen nocturno de memoria en Chat | No | [doc] |
| Directorio de conectores de la cuenta de claude.ai | No | Las listas de marketplaces de cuenta y de organización vuelven vacías [código] @43584354 |
| Claude in Chrome | Solo en organizaciones con Enterprise Admin Console | [doc] |
| Uso del plan y facturación de Anthropic | No aplica | `/api/organizations/{org}/usage` lo arma Desktop con datos locales [código] @43586400 |

Diez claves de configuración solo existen en 1p (`scopes:["1p"]`), y marcan funciones que 3p no tiene
con ese nombre: `computerUseEnabled`, `screenRecordingEnabled`, `quickWriteEnabled`,
`hardwareBuddyEnabled`, `isArtifactAppsEnabled` y sus dos variantes, `screenThemesEnabled`,
`windowTitleNamesEnabled`, `isDesktopExtensionDirectoryEnabled` y `secureVmFeaturesEnabled`. [código]
esquema @54987818 a @55253325. Para el uso de la computadora 3p tiene sus propias claves:
`computerAccess` y `workAcrossAppsEnabled`.

### 1.4 Funciones que 3p tiene y dependen de la configuración

El esquema tiene 293 claves. La entrada que escribe `claude2kiro desktop` tiene cuatro:
`inferenceProvider`, `inferenceGatewayBaseUrl`, `inferenceCredentialKind` e `inferenceGatewayApiKey`.
[máquina] `main.go:6087`

La tabla lista las claves que deciden funciones visibles. El valor por omisión sale del campo
`default` del esquema. Cuando figura como `default:{displayOnly:X}` es el valor que muestra la ventana
de configuración, y se toma como el efectivo. [inferido] Hay que confirmarlo en el arranque medido.

| Función | Clave | Por omisión en 3p | Nota |
|---|---|---|---|
| Pestaña Claude y tareas | `desktopHome` | `standard`: chat, análisis de archivos y tareas | `simple` quita las tareas, `no-vm` quita además la máquina virtual, `off` quita todo [código] @55100604 |
| Code | `isClaudeCodeForDesktopEnabled` | encendido | |
| Proyectos | `projectsEnabled` | encendido | |
| Tareas programadas | `scheduledTasksEnabled` | encendido | La máquina tiene que estar despierta [doc] |
| Artifacts | `artifactsEnabled`, `liveArtifactsEnabled`, `artifactsClaudeEnabled`, `artifactsConnectorsEnabled` | encendidos | `artifactsClaudeWebSearchEnabled` apagado |
| Design y Slides | `artifactsDesignEnabled`, `artifactsSlidesEnabled` | sin valor | Hay que encenderlos [doc] design-and-slides |
| Navegador incorporado | `builtinBrowserEnabled` | apagado | `default:!1` [código] @55149423 |
| Extensiones de escritorio (.mcpb) | `isDesktopExtensionEnabled` | apagado | `default:!1,firstPartyDefault:!0`: en 1p viene encendido [código] @55102289 |
| MCP locales | `isLocalDevMcpEnabled` | encendido | |
| Conectores remotos | `managedMcpServers` | vacío | Incluye los de Microsoft 365 y GitHub [doc] |
| Widgets de conectores | `mcpAppWidgetsEnabled` | apagado | |
| Marketplaces de plugins | `allowedPluginMarketplaces`, `userPluginMarketplacesEnabled`, `userPluginUploadsEnabled` | lista vacía, el resto encendido | |
| Skills | `skillCreationEnabled`, `skillBundles` | creación encendida | |
| Modo Auto | `autoModeEnabled`, `autoModeClassifierModel` | a confirmar | Necesita que el gateway pase la revisión [doc] gateway-auto-mode |
| Carpetas locales en conversaciones | `threadFolderAccessEnabled` | apagado | |
| Trabajo entre aplicaciones | `workAcrossAppsEnabled`, `computerAccess` | apagado, `scheduled-tasks` | |
| Dictado | `dictationEnabled` | sin valor | |
| Simulador de iOS, SSH | `iosSimulatorEnabled`, `sshConfigs`, `sshHostAllowlist` | apagado, vacío | |
| Búsqueda de herramientas MCP | `toolSearchEnabled` | encendida desde 18.57950.1 | Manda cabeceras beta al gateway [doc] |
| Lista de modelos | `modelDiscoveryEnabled`, `inferenceModels`, `modelCatalogEnabled`, `modelPrefer1mContext`, `defaultModelEffort` | descubrimiento encendido | Lee `/v1/models` del gateway |
| Costo estimado | `inferenceModelPricingEnabled`, `inferenceModelPricing` | apagado | Sirve para mostrar créditos de Kiro |
| Línea de estado | `sessionStatusLine` | sin valor | Texto propio sobre la caja de mensaje [doc] status-line |
| Nombre y logo | `deploymentDisplayName`, `deploymentDisplaySubtitle`, `deploymentLogo` | sin valor | Sin nombre, la organización se llama como el proveedor [código] `fgs` |
| Ajustes de Claude Code | `claudeCodeSettings`, `overrideClaudeCodeSettings` | sin valor | |
| Importar datos de claude.ai | `claudeAiImport` | sin valor | Pide `url`, `oauthIssuer` y `oauthClientId` |

Un efecto que importa en esta máquina: `secureVmFeaturesEnabled` solo tiene alcance 1p. La preferencia
que hoy apaga la máquina virtual de Cowork en 1p no rige en 3p. Con `desktopHome` en `standard`, 3p
puede iniciar la máquina virtual para las tareas. Para evitarlo en 3p la clave es `desktopHome` en
`no-vm` o `simple`. [código] @55244520, @55100604. [inferido] para el efecto: falta medirlo.

### 1.5 Funciones que dependen del gateway

En 3p las sesiones de la pestaña Claude y de Code corren sobre Claude Code, que manda sus pedidos al
gateway. Anthropic publica lo que el gateway tiene que cumplir. [doc] gateway-requirements

| Requisito | Qué falla sin él | Estado en el proxy |
|---|---|---|
| API de Messages | Todo | Cumple [máquina] `buildServerMux` |
| Reenviar `cache_control` | Cada turno paga el contexto entero | Lo traduce a `cachePoint` de Kiro [máquina] `main.go`, donde arma `cachePoint` |
| Streaming sin buffer, con `ping` | La compactación se corta a los cinco minutos | Tiene keep-alive [máquina] `stream_keepalive.go`. Falta medirlo contra Desktop |
| Objeto `usage` completo, con `cache_creation_input_tokens` y `cache_read_input_tokens` | La sesión cuenta mal y no compacta a tiempo | Cumple [máquina] `usageObject` en `main.go`. `input_tokens` sale del porcentaje de contexto que informa Kiro por el límite del catálogo; sin ese dato se estima por bytes. Medido el 24-dic-2026 con un pedido real: el porcentaje es relativo a ese límite (ver Resultados). Los dos campos de caché van en 0 porque Kiro no informa el uso de caché |
| Errores del proveedor sin cambios | No se recupera de un contexto excedido ni de bloques de thinking rechazados | Cumple desde `docs/specs/gateway-errores.md` [máquina]. El de contexto excedido es exactamente `prompt is too long: N tokens > M maximum`, que es lo que compara Claude Code 2.1.358 (`contextTooLongMessage` en `main.go`). Un error que no se reintenta sale con estado 400 si el stream no empezó (`writeError` en `stream_keepalive.go`), y los mismos errores salen con 400 sin streaming (`classifyKiroError` en `kiro_errors.go`). Los de sobrecarga siguen como evento dentro del stream. El proxy rechaza con 403 los pedidos que traen un origen de navegador distinto de `app://localhost` o de `localhost`, `127.0.0.1` y `[::1]`, y los que llegan con un `Host` que no sea uno de esos tres nombres (`guardLocal` en `origin.go`). Falta confirmar con Desktop real que su interfaz usa `app://localhost`: Milestone 2 |
| Cabecera de contexto de 1M | Modelos marcados con 1M | Cumple [máquina]. El proxy lee `anthropic-beta` solo para anotarla en el log (`request_log.go`) y no decide nada con ella, así que no la rechaza, y el límite sale del catálogo de Kiro. Lo fija `gateway_beta_test.go` |
| Contenido del pedido sin cambios | Modelos con thinking preservado | Cumple por camino propio [máquina]. Kiro no habla la API de Anthropic: el proxy guarda el razonamiento en `reasoning_history.go` y, ante `THINKING_SIGNATURE_INVALID`, reenvía una vez sin razonamiento |
| Revisión del modo Auto (`safeguards` y `safeguard_results`) | El modo Auto deja de aprobar acciones | No la da: Kiro no corre la revisión. El pedido no se rechaza y Claude Code clasifica localmente. Según la documentación, la comprobación local termina el 16-feb-2027. Milestone 6 |
| Cabeceras y campos de tool search (`tool-search-tool-2025-10-19`, `tool_reference`) | Si el gateway rechaza con un estado distinto de 400 o 422, falla cada mensaje | Traduce los campos [máquina] `tool_search.go`: una herramienta con `defer_loading` llega a Kiro cuando un `tool_reference` la nombra o el modelo ya la llamó. Se apaga con `advanced.tool_search`. La cabecera se ignora y no causa rechazo |
| Valor `per-turn-control-2026-07-01` en `anthropic-beta` | Mensajes en modelos nuevos | El proxy lo acepta y lo ignora [máquina] `gateway_beta_test.go`. Qué campos agrega al pedido se ve en el Milestone 2 |
| `POST /v1/messages/count_tokens` | A medir | Contesta una estimación por bytes, sin las herramientas diferidas y sin llamar a Kiro [máquina] `count_tokens.go`. Acepta `OPTIONS` de los orígenes permitidos, igual que `/v1/models`. Desktop lo nombra una vez [código] |
| `GET /v1/models` con metadatos | Selector de modelos y ventana de contexto | Cumple, con `max_input_tokens` [máquina] `models.go:734` |
| Herramienta de servidor `web_search` | Búsqueda web | No existe. Alternativa sin tocar el proxy: servidor `websearch` incluido en Desktop, vía `managedMcpServers`, con Brave, Tavily, Exa o un servidor propio [doc] web-tools |

"No aparece" significa que una búsqueda de ese texto en `main.go` e `internal/models/models.go` no
devolvió líneas. No prueba que el comportamiento falte en otro archivo. El milestone 4 empieza por
medirlo con pedidos reales.

### 1.6 Pestaña Code y Cowork

- En 3p, Desktop inicia Claude Code con el gateway como proveedor administrado por el anfitrión
  (`CLAUDE_CODE_USE_GATEWAY`, `CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST`). En 1p lo inicia con un token
  OAuth de la cuenta (`CLAUDE_CODE_OAUTH_TOKEN`). [código] lista de variables @38853503
- En despliegues con gateway, Desktop apaga las funciones beta experimentales de Claude Code, salvo
  tool search, el control por turno y la revisión del modo Auto. [doc]
- Los títulos de sesión se generan con el modelo del gateway (`/dust/generate_session_title` lo
  atiende Desktop). El estado de ramas de GitHub vuelve vacío (`/v1/code/github/`). [código] @43584669,
  @43586268
- Las tareas de Cowork usan la misma máquina virtual local que en 1p. [doc]
- Los plugins de Code se listan desde el disco (`/plugins/list-plugins`). Los marketplaces por
  omisión, de cuenta y de organización vuelven vacíos, así que los marketplaces entran por
  `allowedPluginMarketplaces` o los agrega el usuario. [código] @43584136

## 2. Qué necesita Desktop de la red en 1p

### 2.1 Dónde apunta

La dirección de claude.ai está fija en el build empaquetado:

```js
function Mc(){let e=cr(),t="https://claude.ai";return e.buildType==="dev"?process.env.CLAUDE_AI_URL||
jc().claudeAiUrl||t:globalThis.isDeveloperApprovedDevUrlOverrideEnabled&&process.env.CLAUDE_AI_URL?
process.env.CLAUDE_AI_URL:t}
```

La excepción se enciende al arrancar solo si `CLAUDE_AI_URL` apunta a `localhost` o a `*.ant.dev` y
además `et()` da verdadero. `et()` valida `CLAUDE_CDP_AUTH`: un token de tres partes con fecha, la ruta
de `CLAUDE_USER_DATA_DIR` y una firma que se verifica contra claves públicas incluidas en el bundle
(secp521r1 o ML-DSA-65). [código] @54381192, @53796366

```js
function et(){let e=process.env.CLAUDE_CDP_AUTH,t=process.env.CLAUDE_USER_DATA_DIR;if(!e||!t)return!1;
... return l<0||l>Xe?n(`token expired ...`):Ze(s,o)?!0:n("invalid signature")}
```

Sin la clave privada de Anthropic ese token no se puede fabricar.

El proceso principal también comprueba el origen de la página antes de aceptar sus llamadas internas.
Acepta `https://claude.ai`, `https://preview.claude.ai`, `https://preview.claude.com` y
`app://localhost`. `localhost` por HTTP solo vale con la excepción de desarrollo. [código] @38308676

### 2.2 Inicio de sesión

- La sesión de la interfaz es una cookie de claude.ai que se obtiene en la propia ventana. Desktop
  revisa si existe al arrancar. [código] `Ads`, citado en `DESKTOP-19-MODO.md`
- Rutas de sesión que nombra el proceso principal: `/api/auth/verify_magic_link`,
  `/api/auth/exchange_nonce_for_code`, `/api/auth/accounts`, `/api/auth/sessions/list-active`,
  `/api/auth/logout`, `/api/auth/logout/session`, `/api/auth/logout/all-sessions`. [código]
- Para la inferencia de Code, Desktop usa OAuth con estos datos de producción: [código] @39273513

```js
production:{apiHost:Ev,clientId:"89355bc3-cbfd-4382-905b-976645cad410",
redirectUri:"https://claude.ai/desktop/callback",scope:"user:inference",domain:vln}
```

- Rutas de OAuth: `/v1/oauth/authorize` (en `https://auth.claude.com`), `/v1/oauth/token`,
  `/v1/oauth/token/revoke`, `/v1/oauth/device_authorization`, `/api/oauth/profile`,
  `/api/oauth/account`. [código] @44027828. `Ev` es el host de la API de Anthropic. [inferido]

### 2.3 Rutas al arrancar y durante una sesión

Las formas de respuesta salen del sustituto local de 3p, que tiene que producir lo que la interfaz
espera de claude.ai. [código] `Ogs` @43294722, `bgs` @43290904, `fgs` @43289199, `Cgs` @43293596

| Ruta | Para qué | Forma de la respuesta |
|---|---|---|
| `GET /api/bootstrap`, `/api/bootstrap/{org}/app_start` | Cuenta, banderas y selector de modelos | `account`, `current_user_access`, `featureFlagsOrgUuid`, `locale`, `growthbook.features`, `model_selector_config`, `model_selector_state`, `bootstrap_push_revision`, `install_id`, `intercom_account_hash`, `system_prompts`, `gated_messages`, `gated_imports` |
| `account` | Usuario | `tagged_id`, `uuid`, `email_address`, `full_name`, `display_name`, `created_at`, `updated_at`, `accepted_clickwrap_versions`, `is_verified`, `age_is_verified`, `memberships[]`, `workspace_memberships`, `invites`, `settings` |
| `memberships[].organization` | Organización | `uuid`, `id`, `name`, `settings`, `parent_organization_uuid`, `capabilities[]`, `billing_type`, `free_credits_status`, `api_disabled_reason`, `api_disabled_until`, `rate_limit_tier`, `data_retention`, `raven_type` |
| `GET /api/bootstrap/{org}/current_user_access` | Funciones del usuario | `features[]` con `feature` y `status` (`available`, `blocked_by_org_admin`, `blocked_by_platform`, `blocked_by_entitlement`) |
| `/api/account`, `/api/account/settings`, `/api/account_profile` | Ajustes de cuenta | Objeto de ajustes |
| `GET /api/organizations/{org}/usage` | Uso del plan | Objeto de uso |
| `/api/organizations/{org}/...` | Proyectos, archivos, miembros, conversaciones | 66 usos en el proceso principal. No relevadas una por una |
| `/api/desktop/features`, `/api/desktop/.../update` | Funciones de la app y actualizaciones | |
| `/api/claude_code/settings`, `/api/claude_code/policy_limits` | Ajustes y límites de Claude Code | |
| `/v1/code/sessions`, `/v1/code/sessions/watch`, `/v1/code/triggers`, `/v1/code/channels`, `/v1/code/devices/` | Sesiones en la nube, rutinas, canales, dispositivos | |
| `/v1/messages`, `/v1/messages/count_tokens`, `/v1/models`, `/v1/files` | Inferencia de Code con el token OAuth | API de Messages |
| `/claudeai-rpc/anthropic.*` | Servicios RPC: compartir chats, recientes, contenido, consola | |
| `/mcp-registry/`, `https://mcp-proxy.anthropic.com` | Conectores | |
| `/api/event_logging/`, `/api/v2/rum` | Telemetría | |

En 1p la interfaz se descarga de claude.ai, así que las rutas que usa el Chat no están en `app.asar`.
El Chat de 1p hace la inferencia en los servidores de Anthropic. [inferido]

Otros hosts del proceso principal: `downloads.claude.ai` (catálogo de modelos y paquete de la máquina
virtual), `assets.claude.ai`, `microsoft365.mcp.claude.com`, `assets-proxy.anthropic.com`. [código]

## 3. Caminos para dar a Kiro las funciones de 1p

### (a) Quedarse en 3p y encender funciones por configuración

Ampliar la entrada que escribe `claude2kiro desktop` con las claves de la sección 1.4.

- Requiere: elegir qué claves van, escribirlas con Desktop cerrado y medir un arranque. Varias son
  decisiones de seguridad de Sebastián: navegador incorporado, modo Auto, acceso a la computadora,
  extensiones sin firma, si arranca la máquina virtual.
- Riesgo: bajo. Es configuración que Desktop documenta y valida. Una clave mal escrita hace que
  Desktop rechace la entrada completa, como pasó con `inferenceCredentialKind`.
- Límite: no cambia nada de la sección 1.3.
- Suplantación de servicios de Anthropic: ninguna. Es configuración.

### (b) Completar el proxy función por función

Hacer que el proxy cumpla lo que Desktop espera de un gateway (sección 1.5).

- Requiere: medir cada requisito con pedidos reales de Desktop y agregar lo que falte. Algunos puntos
  dependen de lo que Kiro permita, como el caché de prompts y el thinking preservado.
- Riesgo: medio. Toca el camino de `/v1/messages`, que también usan `claude2kiro run` y las sesiones
  delegadas. Cada cambio lleva test y medición de créditos.
- Para la búsqueda web hay dos formas: el servidor `websearch` incluido en Desktop, que es
  configuración y necesita una clave de Brave, Tavily o Exa, o implementar la herramienta `web_search`
  en el proxy.
- Suplantación de servicios de Anthropic: ninguna. El proxy se declara como gateway y habla el
  protocolo que Anthropic publica para gateways.

### (c) Emular localmente el backend de 1p

Hacer que Desktop en modo 1p crea que habla con claude.ai y con la API de Anthropic.

- Requiere, todo junto:
  1. Que Desktop acepte otro host. La excepción de desarrollo pide una firma de Anthropic (sección
     2.1). Quedan dos salidas: modificar `app.asar` dentro de un paquete MSIX firmado, o redirigir
     claude.ai y los hosts de la API a la máquina con un certificado raíz propio instalado en Windows.
  2. Servir la interfaz. En 1p viene de claude.ai. La única copia local es `ion-dist.asar`, que es
     la que 3p ya usa.
  3. Fabricar cuenta, organización, cookie de sesión, tokens OAuth, banderas y cada ruta de la
     sección 2.3.
- Suplantación de servicios de Anthropic: total. Cambia cómo Desktop autentica, presenta un servidor
  propio como claude.ai y le entrega una identidad inventada. Necesita la decisión explícita de
  Sebastián antes de escribir una línea.
- Riesgos:
  - Un certificado raíz propio que firma `claude.ai` deja a cualquier proceso con acceso a su clave
    en condiciones de interceptar ese tráfico, incluido el de las cuentas reales.
  - Con claude.ai redirigido, las cuentas reales de 1p dejan de funcionar en esa máquina mientras
    dure la redirección.
  - Desktop publica builds seguido y las rutas no tienen contrato. Cada actualización puede romper
    la emulación.
  - Modificar el paquete rompe la firma, y Desktop comprueba la integridad de sus archivos. [código]
    `integrity-failure` @43590000
  - Puede incumplir los términos de uso de Anthropic. [inferido] No se revisaron los términos.
- Ganancia: casi nula frente a (a) más (b). Lo que 1p tiene de más vive en la nube de Anthropic
  (sección 1.3) y un servidor local no lo puede dar. Lo demás ya lo hace el sustituto local de 3p,
  mantenido por Anthropic.

### (d) Variante: Desktop en 1p y solo Code por Kiro

No estaba en el pedido y aparece en el código. En 1p, si los ajustes de Claude Code traen
`ANTHROPIC_BASE_URL` con un host que no es de Anthropic, Desktop inicia las sesiones de Code con
`CLAUDE_CODE_HOST_GATEWAY=1` y conserva esa dirección. [código] `wwi` @40725334

```js
return{ANTHROPIC_BASE_URL:c,ANTHROPIC_CUSTOM_HEADERS:f.join(`\n`),...,CLAUDE_CODE_HOST_GATEWAY:"1",
_CLAUDE_CODE_ASSUME_FIRST_PARTY_BASE_URL:"1",CLAUDE_CODE_BLANK_LAUNCH_ENV:"1"}
```

- Daría todas las funciones de 1p en la aplicación, con la inferencia de Code en Kiro.
- Chat y Cowork seguirían consumiendo la suscripción de Anthropic de la cuenta con sesión iniciada.
- Depende de tres banderas que decide el servidor (`2099870824`, `4186957959`, `3798010707`) y de
  Claude Code 2.1.349 o posterior. [código] @37270824. En la cuenta activa el 24-dic-2026 la
  primera está apagada y las otras dos no existen (ver Resultados). [máquina]
- Suplantación de servicios de Anthropic: ninguna. Es configuración de Claude Code.

## 4. Recomendación y plan

Recomendación: (a) y (b), en ese orden, con una medición antes. (c) no se recomienda. (d) queda como
evaluación opcional porque depende de banderas ajenas.

Motivo: la mayor parte de lo que hoy falta en Desktop con Kiro es configuración que no se escribe y
protocolo de gateway que el proxy no implementa. Las dos cosas se arreglan dentro de lo que Anthropic
documenta, sin tocar la autenticación de Desktop ni las cuentas reales.

| Milestone | Qué entrega | Depende de |
|---|---|---|
| Milestone 2 | Línea de base medida: un arranque de Desktop 19 en 3p contra el proxy con la entrada actual de cuatro claves. Lista de lo que funciona y lo que no en Chat, tareas, Code, modelos, conectores y ajustes, con las líneas `[custom-3p]` del log y los pedidos que recibió el proxy. Preparada en `docs/specs/medicion-desktop.md`: la guía `scripts/medir-desktop-gateway.ps1` y el proxy anota las cabeceras de cada pedido | OK de Sebastián para cerrar Desktop y cambiar a un perfil Kiro con claude-perfil |
| Milestone 3 | `claude2kiro desktop` escribe una entrada ampliada: nombre del despliegue, modelos y esfuerzo, costo en créditos, línea de estado, `desktopHome`, y las claves de la sección 1.4 que Sebastián elija. Tests sobre la entrada generada | Milestone 2. Decisión de Sebastián sobre las claves de seguridad y sobre la máquina virtual |
| Milestone 4 | Conformidad de gateway en el proxy: `usage` con campos de caché, reenvío de errores, `count_tokens`, cabeceras beta de tool search y de control por turno con rechazo 400 cuando no se soportan, cabecera de 1M. Un test por requisito | Milestone 2 para ordenar por impacto. Independiente del Milestone 3 |
| Milestone 5 | Búsqueda web: servidor `websearch` incluido por `managedMcpServers`, o herramienta `web_search` en el proxy | Milestone 3. Si se usa un proveedor de búsqueda, Sebastián elige cuál y carga la clave |
| Milestone 6 | Modo Auto: revisión del lado del gateway y `autoModeClassifierModel`. Hoy funciona por la comprobación local de Claude Code, que según la documentación termina el 16-feb-2027 | Milestone 2, para capturar un pedido con `safeguards`. Decisión de Sebastián sobre quién corre la revisión |
| Milestone 7 | Paridad de Code: marketplaces de plugins propios en `allowedPluginMarketplaces`, servidores MCP en `managedMcpServers`, ajustes de Claude Code por `claudeCodeSettings` | Milestone 3 |
| Milestone 8 | Evaluación de (d): medir si Desktop en 1p respeta un `ANTHROPIC_BASE_URL` local en las sesiones de Code | Decisión de Sebastián. Independiente del resto |
| Milestone 9 | `doctor` revisa la entrada ampliada, `docs\USAGE.md` actualizado, release | Milestones 3 a 7 |

## Decisión de Sebastián (24-dic-2026)

- Camino: (a) y (b), más la evaluación de (d). El Milestone 8 pasa de opcional a parte del plan.
- (c) queda descartado.
- Medición del Milestone 2: se prepara todo lo que no necesita cerrar Desktop y se le avisa a
  Sebastián antes de cerrarlo.

Orden de trabajo que sale de esa decisión: el Milestone 4 empieza primero porque no depende de
Desktop. El Milestone 8 necesita leer las banderas de la sesión de 1p. Están en
`%APPDATA%\Claude\fcache` y el resultado está en la sección Resultados.

## Resultados (24-dic-2026)

### Milestone 4, medido con Kiro real

El binario de `main` (`b9bf417`) quedó instalado y el primer pedido real dio esta comparación en
`~/.claude2kiro/logs/2026-12-24.log` [máquina]:

| Dato | Valor |
|---|---|
| Pedido a Kiro | 110.944 bytes, modelo `auto`, 14 herramientas, 1 diferida afuera |
| Estimación anterior (`approxInputTokens`) | 27.736 |
| `contextPct` de Kiro | 4,314 (en el log, `4.314000129699707`) |
| Límite de `auto` en el catálogo | 1.000.000 |
| `input_tokens` informado | 43.140 |

El porcentaje es relativo al límite del catálogo. Con un límite de 200.000 el mismo porcentaje daría
8.628 tokens para 110 KB de pedido, que no es posible. [inferido] Es una sola muestra. La estimación por bytes contaba un
36 % de menos, así que Claude Code compactaba más tarde de lo debido.

### Milestone 8, el híbrido no está disponible en esta cuenta

Desktop guarda las banderas del servidor en `%APPDATA%\Claude\fcache`: 8 bytes de cabecera y un JSON
comprimido con gzip. [código] `LLt="fcache"` @39001549, `u3t` @39152986. Leído sin modificarlo
[máquina]:

| Bandera | Estado en la cuenta activa |
|---|---|
| `2099870824` | apagada, `source: defaultValue` |
| `4186957959` | ausente |
| `3798010707` | ausente |

La función que arma el entorno del gateway del anfitrión sale sin hacer nada cuando `2099870824`
está apagada. [código] @37270824. Además, sin ese camino Desktop quita `ANTHROPIC_BASE_URL`,
`ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY` y `ANTHROPIC_CUSTOM_HEADERS` del entorno que viene de los
ajustes del usuario. [código] @37270300. `CLAUDE_DEV_FORCE_GATES` no sirve en el build empaquetado:
la función que lo lee devuelve un conjunto vacío. [código] @39164343

El camino (d) queda cerrado mientras Anthropic no encienda esa bandera. Las banderas las decide el
servidor por organización, y `fcache` solo guarda las de la organización activa. Para saber si otra
de las cuentas la tiene encendida hay que leer `fcache` con esa cuenta activa:

```powershell
node scripts\fcache-flags.cjs "$env:APPDATA\Claude\fcache" 2099870824 4186957959 3798010707
```

El script solo lee: quita los 8 bytes, descomprime y busca cada identificador en `features`.

Para Code con Kiro el camino que funciona hoy es el que ya existe: `claude2kiro run` en una terminal,
o Desktop en modo gateway.

## Qué falta comprobar

- Todo el comportamiento de 3p en la versión 19 sale del código y de la documentación. No hubo un
  arranque. Lo cubre el Milestone 2.
- El significado exacto de `default:{displayOnly:X}` en el esquema.
- El formato de `safeguards` y de `safeguard_results`. No está documentado y en los logs del proxy no
  hay ningún pedido que lo traiga. Sale de un pedido real de Desktop en modo Auto, en el Milestone 2.
- Cómo se comporta Claude Code si los errores de sobrecarga salen con estado 529 en vez de un evento
  dentro del stream. Se mide con Kiro saturado.
- Si las banderas de (d) están encendidas en las otras cuentas de Sebastián. La cuenta activa el
  24-dic-2026 no las tiene.
- Las rutas de `/api/organizations/{org}/...` no se relevaron una por una. Solo harían falta para (c).

## Cómo se obtuvo

- `app.asar` se leyó en su lugar, sin extraerlo, con un script de Node que busca una expresión regular
  y muestra un recorte con su posición:

```js
const fs = require('fs');
const [file, pattern, before = '150', after = '400', max = '8'] = process.argv.slice(2);
const text = fs.readFileSync(file).toString('latin1');
const re = new RegExp(pattern, 'g');
let m, n = 0;
while ((m = re.exec(text)) !== null && n < Number(max)) {
  const start = Math.max(0, m.index - Number(before));
  console.log('@' + m.index + ' ' + text.slice(start, m.index + m[0].length + Number(after)) + '\n');
  n++;
  if (m[0].length === 0) re.lastIndex++;
}
```

- El esquema de configuración se listó buscando cada `flatKey:"..."` y leyendo, hasta la clave
  siguiente, `scopes`, `default`, `failClosedValue` y `title`.
- No se abrió ni cerró Desktop. No se cambió ningún archivo suyo ni el registro.
- La documentación pública se leyó el 24-dic-2026: `overview`, `feature-matrix`,
  `gateway-requirements`, `web-tools` y `chat`.
