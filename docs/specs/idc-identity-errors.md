# Spec: errores claros cuando la identidad IdC no tiene perfil de Kiro

## Contexto (18-dic-2026)

Un usuario de DFX5 (Mac, claude2kiro 1.12.1) se logueó con Enterprise SSO en
`https://d5.awsapps.com/start` mientras el browser tenía abierta la sesión de otra
identidad del mismo portal, una cuenta de cliente sin suscripción de Kiro. El flujo
de login toma la identidad que tenga el browser.

Lo que vio:

1. `ListAvailableProfiles` devolvió `{"profiles":[]}` y el token quedó sin `profileArn`.
   El login terminó sin ningún aviso.
2. Menú, Credits: `status 400: {"message":"Invalid profileArn.", ...}`.
3. `claude2kiro doctor`: `Kiro token OK ... profile ARN absent` y
   `Model catalogue ERROR ... ListAvailableModels status 400 Invalid profileArn`.
4. Con el ARN de la org escrito a mano en el token: `403 {"message":"Invalid token"}`
   con el access token vigente.
5. Después de "Refresh Token" desde el menú, el recuadro de estado quedó con dos
   líneas "Credentials:" y tres líneas "v1.12.1": la salida de `fmt.Println`
   ("Token refreshed successfully", main.go) se escribe por encima del TUI.

Ninguno de esos mensajes dice la causa. Ninguna de las respuestas de Kiro es un bug
de Kiro: son respuestas a lo que claude2kiro manda.

Dato medido: con un access token IdC **vencido**, `ListAvailableProfiles` responde
200 con `{"profiles":[]}` en lugar de 401/403. Una lista vacía solo significa
"identidad sin perfil" si el token estaba vigente.

## Comportamiento pedido

### R1. Login IdC sin perfil

Al terminar un login IdC (y cuando la discovery corre por un token sin ARN), si
`ListAvailableProfiles` respondió 200 con lista vacía usando un access token vigente:

- El login no falla (el token se guarda igual, para que un admin pueda asignar la
  suscripción y el usuario solo refresque), pero imprime un aviso explícito, por
  ejemplo:
  `La identidad con la que entraste a <startUrl> no tiene un perfil de Kiro asignado.
  Revisá en el browser que sea tu cuenta (cerrá sesión en el portal si es otra) o
  pedile a un admin que te asigne la suscripción. Después: claude2kiro logout && claude2kiro login.`
  (el texto puede estar en inglés si el resto del CLI está en inglés; seguir el idioma
  del CLI.)
- Si hay más de un perfil y la selección es ambigua (`selectProfileArn` devuelve ""),
  decirlo también, listando los nombres de perfil, en vez de quedar en silencio.
- Si `ListAvailableProfiles` falla (no 200, error de red), el aviso dice que la
  discovery falló y por qué (status y cuerpo recortado), no "sin perfil".

`fetchProfilesFromAPI` hoy devuelve `nil` en todos los casos de error. Tiene que
distinguir: lista vacía OK, error HTTP (status + body), error de red. La lógica de
`discoverProfileArn` y `selectProfileArn` (cuándo se confía en el profile.json del IDE,
nunca persistir un perfil ajeno) no cambia.

### R2. doctor

- `Kiro token` con IdC y sin ARN: WARN (no OK) con la explicación de R1 y el arreglo.
- `Model catalogue` y la consulta de créditos: traducir estos casos, dejando el cuerpo
  crudo al final para diagnóstico:
  - IdC, sin ARN, 400 `Invalid profileArn` → "el token no tiene perfil de Kiro: la
    identidad no tiene suscripción o no se pudo descubrir" + acción.
  - IdC, con ARN, access token vigente, 403 `Invalid token` → "esta identidad no tiene
    acceso al perfil <arn>: falta la suscripción de Kiro o entraste con otra cuenta" + acción.
  - Token vencido sigue como hoy.
- Doctor puede llamar a `ListAvailableProfiles` (solo lectura) cuando falta el ARN y
  decir el resultado (vacía / N perfiles / error).

### R3. Menú TUI

- La línea Credits usa los mismos mensajes traducidos de R2 (una función compartida,
  no dos copias del texto).
- Refresh Token desde el menú no escribe por stdout/stderr mientras el TUI está
  activo: el resultado se muestra dentro del TUI (mensaje de estado). Sin líneas
  duplicadas de Credentials ni de versión después del refresh.

## Fuera de alcance

- Mostrar el nombre de usuario de la identidad: el token IdC de Kiro no tiene scope
  para consultar el portal. No inventar una llamada.
- Cambiar endpoints o regiones.

## Verificación

- Tests unitarios con servidores httptest para: lista vacía con token vigente, lista
  vacía con token vencido (no debe decir "sin perfil"), error 500, varios perfiles
  ambiguos, 400 Invalid profileArn sin ARN, 403 Invalid token con ARN.
- Test del menú (modelo bubbletea) que confirme que el refresh no escribe a stdout y
  que la vista no duplica líneas.
- `go vet ./...`, `gofmt -l .` vacío, `go test ./...` verde.
- Smoke real en Windows: `claude2kiro doctor` con el token de esta máquina sigue
  dando `Model catalogue OK`.
